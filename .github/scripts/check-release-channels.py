#!/usr/bin/env python3
"""Check npm channel order before publishing. This script never changes a tag."""

import json
import os
import re
import runpy
import subprocess
import sys
import tempfile
from datetime import datetime
from pathlib import Path
from urllib.parse import quote
from urllib.request import Request

NPM = runpy.run_path(str(Path(__file__).with_name("check-npm-release.py")))
CUTOVER = "0.0.0-unstable.20261123.1b818be"


def _stable_version(value):
    match = re.fullmatch(
        r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-rc\.(0|[1-9][0-9]*))?",
        value or "",
    )
    if not match:
        return None
    return (
        tuple(map(int, match.groups()[:3])),
        match.group(4) is not None,
        int(match.group(4) or 0),
    )


def preparation_identity(version):
    match = re.fullmatch(
        r"0\.0\.0-(?:unstable|preview)\.(?:[1-9][0-9]{11}\.)?([1-9][0-9]*)\.([1-9][0-9]*)",
        version or "",
    )
    return tuple(map(int, match.groups())) if match else None


def _positive_env(name):
    value = os.environ.get(name, "")
    if not re.fullmatch(r"[1-9][0-9]*", value):
        raise ValueError(f"{name} must be a positive integer")
    return int(value)


def _canonical_repo(value):
    if not isinstance(value, str):
        return None
    return value.lower()


PREPARATION_WORKFLOW_PATH = ".github/workflows/release.yml"


def verify_incumbent_archives(version, run, build, fetch, github_get, filenames):
    # A partial publish proves nothing about sibling packages. Compare only the
    # coordinates observed at this version with their archives in its original build.
    records = github_get(
        f"actions/runs/{run['id']}/artifacts?name=release-bundle-1&per_page=100"
    )
    artifacts = records.get("artifacts", [])
    if records.get("total_count") != 1 or len(artifacts) != 1:
        raise ValueError("missing or ambiguous original npm recovery bundle")
    artifact = artifacts[0]
    # Listing by run alone also returns artifacts replaced by a later attempt.
    created = datetime.fromisoformat(artifact["created_at"])
    if (
        not datetime.fromisoformat(build["started_at"])
        <= created
        <= datetime.fromisoformat(build["completed_at"])
    ):
        raise ValueError(
            "npm recovery bundle was not created during the original build"
        )
    with tempfile.TemporaryDirectory() as temp:
        subprocess.run(
            [
                sys.executable,
                "-I",
                str(Path(__file__).with_name("stage-release-payloads.py").resolve()),
                str(artifact["id"]),
                artifact["digest"],
                version,
            ],
            check=True,
            env={
                **os.environ,
                "RUNNER_TEMP": temp,
                "GITHUB_RUN_ID": str(run["id"]),
                "GITHUB_RUN_ATTEMPT": "1",
                "GITHUB_SHA": run["head_sha"],
            },
        )
        inventory = NPM["archive_inventory"](Path(temp) / "release-payload/dist/npm")
        result = NPM["reconcile_inventory"](
            {name: inventory[name] for name in filenames}, version, fetch
        )
        if result["missing"]:
            raise ValueError(f"incomplete npm recovery: {result['missing']}")


def resolve_run_order(version, fetch=None, *, reconciled=False, partial_archives=()):
    identity = preparation_identity(version)
    if identity is None:
        raise ValueError(f"cannot resolve legacy run identity from {version!r}")
    run_id, attempt = identity
    repository = os.environ.get("GITHUB_REPOSITORY", "")
    token = os.environ.get("GH_TOKEN") or os.environ.get("GITHUB_TOKEN", "")
    if repository.lower() != "datamitsu/datamitsu" or not token:
        raise ValueError("legacy run resolution requires GitHub repository and token")
    if fetch is None:
        fetch = NPM["build_opener"](NPM["RejectRedirect"]()).open
    base = f"https://api.github.com/repos/{quote(repository, safe='/')}"
    attempt_path = f"actions/runs/{run_id}/attempts/{attempt}"

    def get(path):
        request = Request(
            f"{base}/{path}",
            headers={
                "Authorization": f"Bearer {token}",
                "Accept": "application/vnd.github+json",
            },
        )
        with fetch(request, timeout=30) as response:
            return json.load(response)

    # These two endpoints already select an attempt. Only the original attempt
    # may omit its number; explicit conflicting metadata must never be accepted.
    def matches_attempt(record):
        if "run_attempt" not in record:
            return attempt == 1
        return type(record["run_attempt"]) is int and record["run_attempt"] == attempt

    data = get(attempt_path)
    if not isinstance(data, dict):
        raise TypeError("invalid workflow attempt response")
    sha = data.get("head_sha", "")
    if (
        data.get("id") != run_id
        or not matches_attempt(data)
        or data.get("path") != PREPARATION_WORKFLOW_PATH
        or data.get("event") != "workflow_dispatch"
        or data.get("head_branch") != "main"
        or any(
            _canonical_repo((data.get(key) or {}).get("full_name"))
            != _canonical_repo(repository)
            for key in ("repository", "head_repository")
        )
        or not re.fullmatch("[0-9a-f]{40}", sha)
        or data.get("status") != "completed"
        or type(data.get("workflow_id")) is not int
        or data["workflow_id"] < 1
        or type(data.get("run_number")) is not int
        or data["run_number"] < 1
    ):
        raise ValueError(
            f"workflow attempt {run_id}/{attempt} is untrusted or ambiguous"
        )
    page = get(attempt_path + "/jobs?per_page=100")
    jobs = page["jobs"]
    if not isinstance(jobs, list) or len(jobs) != page["total_count"]:
        raise ValueError("incomplete release job inventory")
    # Old workflows moved tags after delivery. Direct publishes move them in the npm job.
    legacy = any(job.get("name") == "promote-npm" for job in jobs)
    npm_jobs = [job for job in jobs if job.get("name") == "npm"]
    repaired = (
        not legacy
        and (reconciled or bool(partial_archives))
        and attempt == 1
        and len(npm_jobs) == 1
        and npm_jobs[0].get("conclusion") in {"failure", "cancelled"}
    )
    required_jobs = ["npm", "delivered", "promote-npm"] if legacy else ["npm"]
    if repaired or partial_archives:
        if attempt != 1:
            raise ValueError("npm archive proof requires the original build attempt")
        required_jobs.extend(["build", "admit"])
    for name in required_jobs:
        matches = [job for job in jobs if job["name"] == name]
        if len(matches) != 1:
            raise ValueError(f"missing or ambiguous {name} job")
        job = matches[0]
        # A failed or cancelled tag move can be completed manually. Accept it only
        # after all nine registry pointers agree and immutable delivery is confirmed.
        allowed = (
            {"success", "failure", "cancelled"}
            if (name == "promote-npm" and reconciled) or (name == "npm" and repaired)
            else {"success"}
        )
        if (
            job.get("run_id") != run_id
            or not matches_attempt(job)
            or job.get("head_sha") != sha
            or job.get("status") != "completed"
            or job.get("conclusion") not in allowed
        ):
            raise ValueError(f"unconfirmed {name} for {run_id}/{attempt}")
    if repaired or partial_archives:
        build = next(job for job in jobs if job["name"] == "build")
        verify_incumbent_archives(
            version, data, build, fetch, get, partial_archives or NPM["archive_names"]()
        )
    return data["workflow_id"], data["run_number"], attempt


def candidate_order():
    workflow = _positive_env("PREPARATION_WORKFLOW_ID")
    run_number = _positive_env("PREPARATION_RUN_NUMBER")
    attempt = _positive_env("PREPARATION_ATTEMPT")
    return workflow, run_number, attempt


def check(mode, version, fetch=None):
    channel = NPM["channel_for_version"](version)
    expected_mode = {
        "latest": "stable",
        "next": "rc",
        "preview": "prerelease",
        "unstable": "unstable",
    }[channel]
    if mode != expected_mode:
        raise ValueError(f"npm version {version} does not match mode {mode}")
    fetch = fetch or NPM["build_opener"](NPM["RejectRedirect"]()).open
    pointers = {}
    for filename in NPM["archive_names"]():
        name = f"@datamitsu/{Path(filename).stem}"
        tags = NPM["read_dist_tags"](name, fetch)
        current = tags.get(channel)
        if mode in {"stable", "rc"}:
            stable = _stable_version(tags.get("latest"))
            target = _stable_version(version)
            if not stable or stable[1] or (mode == "stable" and stable > target):
                raise ValueError(
                    f"unknown or newer latest for {name}: {tags.get('latest')}"
                )
            if mode == "rc":
                prior = _stable_version(current)
                # During cutover, next may still point to a legacy manual preview.
                if (
                    current
                    and current.startswith("0.0.0-preview.")
                    and preparation_identity(current)
                ):
                    continue
                if not prior or not prior[1] or prior > target:
                    raise ValueError(f"unknown or newer RC for {name}: {current}")
        else:
            pointers[name] = current
    if not pointers:
        return
    values = set(pointers.values())
    if channel == "unstable":
        groups = {}
        for filename in NPM["archive_names"]():
            package = NPM["package_for"](filename)
            incumbent = pointers[package]
            if incumbent == CUTOVER:
                continue
            if (
                not incumbent
                or not incumbent.startswith("0.0.0-unstable.")
                or not preparation_identity(incumbent)
            ):
                raise ValueError(f"unknown unstable pointer for {package}: {incumbent}")
            groups.setdefault(incumbent, []).append(filename)
        if not groups:
            return CUTOVER
        candidate = candidate_order()
        uniform = len(values) == 1
        for incumbent, filenames in groups.items():
            prior = resolve_run_order(
                incumbent,
                fetch,
                reconciled=uniform,
                partial_archives=() if uniform else filenames,
            )
            if prior[0] != candidate[0] or prior[1] >= candidate[1]:
                raise ValueError(
                    f"cannot advance unstable from {incumbent} to {version}"
                )
        return next(iter(values)) if uniform else pointers
    if channel == "preview" and values == {None}:
        return  # First preview: all nine existing packages have no preview tag yet.
    if len(values) != 1:
        raise ValueError(
            f"split {channel} pointers; see CONTRIBUTING.md: Recover a partial npm publication"
        )
    (current,) = values
    if (
        not current
        or not current.startswith(f"0.0.0-{channel}.")
        or not preparation_identity(current)
    ):
        raise ValueError(f"unknown {channel} pointer: {current}")
    order = candidate_order()
    prior = resolve_run_order(current, fetch, reconciled=True)
    if prior[0] != order[0] or prior > order or (prior == order and current != version):
        raise ValueError(f"cannot advance {channel} from {current} to {version}")
    return current


if __name__ == "__main__":
    mode, version = sys.argv[1:]
    previous = check(mode, version)
    if mode in {"prerelease", "unstable"}:
        print(
            json.dumps(
                {
                    "channel": NPM["channel_for_version"](version),
                    "previous": previous,
                    "target": version,
                }
            )
        )
