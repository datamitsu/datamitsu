"""Resolve one immutable product commit and one version for the whole run."""

import os
import re
import subprocess
from datetime import UTC, datetime
from pathlib import Path
from urllib.parse import quote


def command(*args):
    return subprocess.check_output(args, text=True).strip()


def plan(env):
    if env["GITHUB_RUN_ATTEMPT"] != "1":
        raise ValueError(
            "Release does not support reruns. Start a new dispatch for verify or a new manual version. For a tagged release, inspect the original run; do not recreate the tag."
        )
    repo = env["GITHUB_REPOSITORY"]
    sha = env["GITHUB_SHA"]
    ref = env["GITHUB_REF"]
    product = env.get("PRODUCT_REF", "")
    source_ref = ref
    if (
        repo != "datamitsu/datamitsu"
        or env["DEFAULT_BRANCH"] != "main"
        or env["GITHUB_REF_PROTECTED"] != "true"
        or env["GITHUB_WORKFLOW_SHA"] != sha
        or not re.fullmatch("[0-9a-f]{40}", sha)
        or command("git", "rev-parse", "HEAD") != sha
    ):
        raise ValueError("Release requires the protected workflow at the event commit")
    if env["GITHUB_EVENT_NAME"] == "workflow_dispatch":
        mode = env["RELEASE_MODE"]
        if ref != "refs/heads/main" or mode not in {"verify", "unstable", "prerelease"}:
            raise ValueError("Select main as the workflow and a supported manual mode")
        if product:
            if mode == "prerelease":
                raise ValueError("prerelease cannot override the product commit")
            branch = "refs/heads/" + product
            command("git", "check-ref-format", branch)
            sha = command(
                "gh",
                "api",
                f"repos/{repo}/commits/{quote(branch, safe='')}",
                "--jq",
                ".sha",
            )
            if not re.fullmatch("[0-9a-f]{40}", sha):
                raise ValueError("Cannot resolve product branch")
            source_ref = branch
        kind = "unstable" if mode == "unstable" else "preview"
        stamp = datetime.now(UTC).strftime("%Y%m%d%H%M")
        run = env["GITHUB_RUN_ID"]
        attempt = env["GITHUB_RUN_ATTEMPT"]
        if not all(re.fullmatch("[1-9][0-9]*", n) for n in (run, attempt)):
            raise ValueError("Invalid run identity")
        version = f"0.0.0-{kind}.{stamp}.{run}.{attempt}"
        tag = f"{kind}-{stamp}-{run}-{attempt}"
        source_tag = (
            f"auto-prerelease/datamitsu/{version}" if mode == "prerelease" else ""
        )
    elif env["GITHUB_EVENT_NAME"] == "push":
        number = r"(?:0|[1-9][0-9]*)"
        match = re.fullmatch(
            rf"refs/tags/v({number})\.({number})\.({number})(?:-rc\.({number}))?", ref
        )
        if not match or product:
            raise ValueError("Expected an exact stable or RC release tag")
        tag = source_tag = ref.removeprefix("refs/tags/")
        version = tag[1:]
        mode = "rc" if match[4] else "stable"
        if command("git", "rev-parse", f"{ref}^{{commit}}") != sha:
            raise ValueError("Tag target differs from the event commit")
        command("git", "merge-base", "--is-ancestor", sha, "refs/remotes/origin/main")
        module = re.search(r"(?m)^module\s+(\S+)", Path("go.mod").read_text())
        major = re.search(r"/v([2-9]|[1-9][0-9]+)$", module[1]) if module else None
        if not module or (
            match[1] != major[1] if major else match[1] not in {"0", "1"}
        ):
            raise ValueError("Tag major does not match the Go module")
    else:
        raise ValueError("Unsupported release event")
    workflow_id = command(
        "gh", "api", f"repos/{repo}/actions/workflows/release.yml", "--jq", ".id"
    )
    if not re.fullmatch("[1-9][0-9]*", workflow_id):
        raise ValueError("Invalid Release workflow ID")
    return {
        "mode": mode,
        "sha": sha,
        "source_ref": source_ref,
        "version": version,
        "tag": tag,
        "source_tag": source_tag,
        "workflow_id": workflow_id,
    }


if __name__ == "__main__":
    outputs = plan(os.environ)
    with open(os.environ["GITHUB_OUTPUT"], "a") as output:
        for name, value in outputs.items():
            print(f"{name}={value}", file=output)
