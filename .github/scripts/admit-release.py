#!/usr/bin/env python3
"""Fail-closed, read-only admission checks for release publication."""

import json
import os
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

API = "https://api.github.com"
REPO = "datamitsu/datamitsu"
SHA_RE = re.compile(r"[0-9a-f]{40}\Z")
STABLE_TAG_RE = re.compile(
    r"v(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\Z"
)
RC_TAG_RE = re.compile(
    r"v(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)-rc\.(?:0|[1-9][0-9]*)\Z"
)


def require(condition, message):
    if not condition:
        raise ValueError(message)


class GitHub:
    def __init__(self, token, repository=REPO):
        require(bool(token), "GH_TOKEN is required")
        self.repository = repository
        self.headers = {
            "Accept": "application/vnd.github+json",
            "Authorization": f"Bearer {token}",
            "X-GitHub-Api-Version": "2022-11-28",
        }

    def get(self, path):
        url = f"{API}/repos/{self.repository}" + (
            "/" + path.lstrip("/") if path else ""
        )
        request = urllib.request.Request(url, headers=self.headers)
        try:
            with urllib.request.urlopen(request, timeout=20) as response:
                return json.load(response)
        except (urllib.error.URLError, TimeoutError, json.JSONDecodeError) as error:
            raise ValueError(f"GitHub API read failed for {path}: {error}") from error

    def pages(self, path):
        result = []
        for page in range(1, 21):
            data = self.get(
                f"{path}{'&' if '?' in path else '?'}per_page=100&page={page}"
            )
            if isinstance(data, dict) and isinstance(data.get("workflow_runs"), list):
                entries = data["workflow_runs"]
            elif isinstance(data, dict) and isinstance(data.get("environments"), list):
                entries = data["environments"]
            elif isinstance(data, dict) and isinstance(data.get("jobs"), list):
                entries = data["jobs"]
            elif isinstance(data, dict) and isinstance(data.get("rulesets"), list):
                entries = data["rulesets"]
            elif isinstance(data, list):
                entries = data
            else:
                raise TypeError(f"Unexpected GitHub API response for {path}")
            result.extend(entries)
            if len(entries) < 100:
                return result
        raise ValueError(f"GitHub API pagination limit exceeded for {path}")


def _environment(api, name):
    encoded = urllib.parse.quote(name, safe="")
    value = api.get(f"environments/{encoded}")
    require(value.get("name") == name, f"environment {name} is missing or malformed")
    policy = value.get("deployment_branch_policy")
    require(isinstance(policy, dict), f"environment {name} has no deployment policy")
    custom = policy.get("custom_branch_policies") is True
    protected = policy.get("protected_branches") is True
    require(
        custom and not protected,
        f"environment {name} must use explicit custom deployment policies",
    )
    rules = api.get(f"environments/{encoded}/deployment-branch-policies")
    policies = rules.get("branch_policies") if isinstance(rules, dict) else None
    if not isinstance(policies, list) or rules.get("total_count") != len(policies):
        raise ValueError(f"environment {name} has unreadable deployment policies")
    normalized = {
        (entry.get("type"), entry.get("name"))
        for entry in policies
        if isinstance(entry, dict)
    }
    require(
        len(normalized) == len(policies),
        f"environment {name} has malformed deployment policies",
    )
    return normalized


def protection(api):
    details = []
    for brief in api.pages("rulesets?includes_parents=true"):
        if brief["enforcement"] == "active" and brief["target"] == "tag":
            details.append(api.get(f"rulesets/{brief['id']}"))
    return details


def covered(rulesets, pattern, required):
    patterns = {pattern}
    if pattern == "refs/tags/v*.*.*":
        patterns.add("refs/tags/v*")
    applied = set()
    for detail in rulesets:
        refs = detail["conditions"]["ref_name"]
        if not refs.get("exclude") and patterns.intersection(refs["include"]):
            applied.update(rule["type"] for rule in detail["rules"])
    return required <= applied


def check_environments(api, mode, rulesets):
    tag_only = {
        "stable": (
            "dockerhub",
            "pypi",
            "rubygems",
            "open-vsx",
            "vscode-marketplace",
            "setup-action",
            "homebrew",
            "scoop",
            "winget",
        ),
        "rc": ("pypi", "rubygems", "dockerhub"),
        "unstable": (),
        "prerelease": (),
    }
    for name in ("release", "npm", *tag_only[mode]):
        rules = _environment(api, name)
        if name in {"release", "npm"}:
            require(
                rules == {("branch", "main"), ("tag", "v*.*.*")},
                f"{name} must admit exactly Branch main and Tag v*.*.*",
            )
        else:
            require(
                rules in ({("tag", "v*")}, {("tag", "v*.*.*")}),
                f"{name} must allow only protected version tags",
            )
        for kind, pattern in rules:
            if kind == "tag":
                require(
                    covered(
                        rulesets,
                        f"refs/tags/{pattern}",
                        {"creation", "deletion", "update", "non_fast_forward"},
                    ),
                    f"unprotected deployment tags in {name}",
                )


def check_preview(api, rulesets, tag):
    pattern = "refs/tags/auto-prerelease/datamitsu/*"
    rules = [
        {r["type"] for r in detail["rules"]}
        for detail in rulesets
        if detail["conditions"]["ref_name"] == {"include": [pattern], "exclude": []}
    ]
    require(
        {"creation"} in rules and {"deletion", "update", "non_fast_forward"} in rules,
        "preview needs separate creation and mutation protections; verify bypass roles in Settings",
    )
    require(
        not any(
            ref["ref"] == f"refs/tags/{tag}"
            for ref in api.pages(f"git/matching-refs/tags/{tag}")
        ),
        "preview tag already exists; inspect the original run",
    )


def check_ci(api, sha, *, wait_seconds=1200):
    deadline = time.monotonic() + wait_seconds
    identity = None
    while True:
        runs = [
            r
            for r in api.pages(
                f"actions/workflows/pr-checks.yml/runs?event=push&branch=main&head_sha={sha}"
            )
            if r["path"] == ".github/workflows/pr-checks.yml"
            and r["head_branch"] == "main"
            and r["head_sha"] == sha
            and r["event"] == "push"
            and r["head_repository"]["full_name"] == REPO
        ]
        require(len(runs) == 1, "missing or ambiguous main push CI for release SHA")
        run = runs[0]
        current = (run["id"], run["run_attempt"])
        require(
            identity is None or identity == current,
            "main push CI run or attempt changed during admission",
        )
        identity = current
        if run["status"] == "completed":
            require(
                run["conclusion"] == "success",
                f"main push CI {current[0]} concluded {run['conclusion']}",
            )
            break
        require(
            run["status"]
            in {"queued", "in_progress", "waiting", "pending", "requested"}
            and run["conclusion"] is None,
            "unrecognized main push CI state",
        )
        remaining = deadline - time.monotonic()
        require(
            remaining > 0,
            f"timed out waiting for main push CI {current[0]} at {sha}; no publication admitted",
        )
        print(
            f"Waiting for main push CI {current[0]}, attempt {current[1]} ({run['status']})",
            flush=True,
        )
        time.sleep(min(30, remaining))
    jobs = api.pages(f"actions/runs/{run['id']}/attempts/{run['run_attempt']}/jobs")
    for name in ("Lint", "Test", "Build Verification"):
        matches = [j for j in jobs if j["name"] == name]
        require(
            len(matches) == 1
            and matches[0]["head_sha"] == sha
            and matches[0]["conclusion"] == "success",
            f"required CI job {name} did not pass on {sha}",
        )


def admit(mode, sha, tag, api):
    require(
        mode in {"stable", "rc", "prerelease", "unstable"} and SHA_RE.fullmatch(sha),
        "invalid publication plan",
    )
    require(
        api.repository == REPO and os.environ["GITHUB_RUN_ATTEMPT"] == "1",
        "only an original canonical run can publish",
    )
    main = api.get("branches/main")
    require(main["protected"] is True, "main must be protected")
    rulesets = protection(api)
    check_environments(api, mode, rulesets)
    if mode == "unstable":
        require(not tag, "unstable cannot create a Git tag")
        return
    if mode == "prerelease":
        require(
            re.fullmatch(
                r"auto-prerelease/datamitsu/0\.0\.0-preview\.[0-9]{12}\."
                + re.escape(os.environ["GITHUB_RUN_ID"])
                + r"\.1",
                tag,
            )
            and sha == os.environ["GITHUB_SHA"],
            "invalid preview identity",
        )
        check_preview(api, rulesets, tag)
    else:
        require(
            (RC_TAG_RE if mode == "rc" else STABLE_TAG_RE).fullmatch(tag),
            "invalid source tag",
        )
        ref = urllib.parse.quote("refs/tags/" + tag, safe="")
        require(
            api.get(f"commits/{ref}")["sha"] == sha,
            "tag no longer points at prepared SHA",
        )
    require(
        api.get(f"compare/{sha}...{main['commit']['sha']}")["status"]
        in {"ahead", "identical"},
        "release source is not in main history",
    )
    check_ci(api, sha)


if __name__ == "__main__":
    admit(
        *sys.argv[1:], GitHub(os.environ["GH_TOKEN"], os.environ["GITHUB_REPOSITORY"])
    )
