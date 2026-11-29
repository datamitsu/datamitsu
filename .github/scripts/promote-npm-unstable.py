import importlib.util
import json
import os
import re
import subprocess
import sys
from pathlib import Path
from urllib.parse import quote
from urllib.request import Request

REGISTRY = "https://registry.npmjs.org"
LEGACY = re.compile(r"0\.0\.0-unstable\.[0-9]{8}\.[0-9a-f]{7,40}")
SCRIPT_DIR = Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location(
    "check_npm_release", SCRIPT_DIR / "check-npm-release.py"
)
if SPEC is None or SPEC.loader is None:
    raise ImportError("cannot load check-npm-release.py")
CHECK = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(CHECK)


def stable_tag(name, fetch):
    url = f"{REGISTRY}/-/package/{quote(name, safe='')}/dist-tags"
    with fetch(url, timeout=30) as response:
        tags = json.load(response)
    if not isinstance(tags, dict) or any(
        not isinstance(value, str) for value in tags.values()
    ):
        raise ValueError(f"invalid dist-tags response for {name}")
    return tags.get("latest"), tags.get("next")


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


def preview_order(version):
    if not isinstance(version, str) or not version.startswith("0.0.0-preview."):
        return None
    return preparation_identity(version)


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


def resolve_run_order(version, fetch=None):
    identity = preparation_identity(version)
    if identity is None:
        raise ValueError(f"cannot resolve legacy run identity from {version!r}")
    run_id, attempt = identity
    repository = os.environ.get("GITHUB_REPOSITORY", "")
    token = os.environ.get("GH_TOKEN") or os.environ.get("GITHUB_TOKEN", "")
    if not repository or not token:
        raise ValueError("legacy run resolution requires GitHub repository and token")
    if fetch is None:
        fetch = CHECK.build_opener(CHECK.RejectRedirect()).open
    url = f"https://api.github.com/repos/{quote(repository, safe='/')}/actions/runs/{run_id}"
    request = Request(
        url,
        headers={
            "Authorization": f"Bearer {token}",
            "Accept": "application/vnd.github+json",
        },
    )
    try:
        with fetch(request, timeout=30) as response:
            data = json.load(response)
    except Exception as exc:
        raise ValueError(f"cannot resolve legacy workflow run {run_id}") from exc
    if not isinstance(data, dict):
        raise TypeError("invalid legacy workflow run response")
    head_repo, repo_data = data.get("head_repository"), data.get("repository")
    if (
        not isinstance(data, dict)
        or type(data.get("id")) is not int
        or data["id"] != run_id
        or data.get("path") != PREPARATION_WORKFLOW_PATH
        or not isinstance(repo_data, dict)
        or _canonical_repo(repo_data.get("full_name")) != _canonical_repo(repository)
        or not isinstance(head_repo, dict)
        or _canonical_repo(head_repo.get("full_name")) != _canonical_repo(repository)
        or data.get("status") != "completed"
        or data.get("conclusion") != "success"
        or type(data.get("workflow_id")) is not int
        or data["workflow_id"] < 1
        or type(data.get("run_number")) is not int
        or data["run_number"] < 1
    ):
        raise ValueError(f"legacy workflow run {run_id} is untrusted or ambiguous")
    return data["workflow_id"], data["run_number"], attempt


def candidate_order():
    workflow = _positive_env("PREPARATION_WORKFLOW_ID")
    run_number = _positive_env("PREPARATION_RUN_NUMBER")
    attempt = _positive_env("PREPARATION_ATTEMPT")
    return workflow, run_number, attempt


def promote_tagged(
    directory, version, fetch=None, run=subprocess.run, *, baseline=None
):
    parsed = _stable_version(version)
    if parsed is None:
        raise ValueError("invalid approved tagged npm version")
    is_rc = parsed[1]
    channel = "next" if is_rc else "latest"
    if fetch is None:
        fetch = CHECK.build_opener(CHECK.RejectRedirect()).open
    directory = Path(directory)
    reconciled = CHECK.reconcile(directory, version, fetch)
    if reconciled["missing"]:
        raise ValueError(
            f"all target npm bytes must be present before promotion: {', '.join(reconciled['missing'])}"
        )
    names = [
        f"@datamitsu/{archive.stem}" for archive in sorted(directory.glob("*.tgz"))
    ]
    if baseline is not None and (
        not isinstance(baseline, dict) or set(baseline) != set(names)
    ):
        raise ValueError("tagged promotion baseline must pin every package")
    if baseline is not None and any(
        value is not None
        and (not isinstance(value, str) or _stable_version(value) is None)
        for value in baseline.values()
    ):
        raise ValueError(
            "tagged promotion baseline values must be numeric SemVer or null"
        )
    states = {}
    for name in names:
        latest, next_version = stable_tag(name, fetch)
        current = next_version if is_rc else latest
        other = latest if is_rc else next_version
        if other is not None and not (not is_rc and preview_order(other) is not None):
            other_parsed = _stable_version(other)
            if other_parsed is None or other_parsed[1] == is_rc:
                raise ValueError(
                    f"unrecognized npm channel pointer for {name}: {other!r}"
                )
        if current is None:
            if baseline is None or baseline.get(name) is not None:
                raise ValueError(
                    f"unknown {channel} pointer for {name}; explicit null baseline required"
                )
            states[name] = None
            continue
        if is_rc and preview_order(current) is not None:
            states[name] = current
            continue
        current_parsed = _stable_version(current)
        if current_parsed is None or current_parsed[1] != is_rc:
            raise ValueError(f"unrecognized {channel} pointer for {name}: {current!r}")
        if (
            baseline is not None
            and baseline.get(name) is not None
            and baseline[name] != current
            and current != version
        ):
            pinned = _stable_version(baseline[name])
            if (
                pinned is None
                or pinned[1] != is_rc
                or (current_parsed[0], current_parsed[2]) < (pinned[0], pinned[2])
            ):
                raise ValueError(
                    f"{channel} pointer predates the approved cutover baseline for {name}"
                )
        if current_parsed[0] > parsed[0] or (
            is_rc and current_parsed[0] == parsed[0] and current_parsed[2] > parsed[2]
        ):
            raise ValueError(f"refusing to regress {name} {channel} from {current}")
        states[name] = current
    for name, current in states.items():
        if current != version:
            run(
                [
                    "npm",
                    "dist-tag",
                    "add",
                    f"{name}@{version}",
                    channel,
                    "--registry",
                    REGISTRY,
                ],
                check=True,
            )
    for name in names:
        observed = stable_tag(name, fetch)[1 if is_rc else 0]
        if observed != version:
            raise ValueError(
                f"npm {channel} tag verification failed for {name}: {observed!r}"
            )
    return {"version": version, "channel": channel, "promoted": names}


def unstable_tag(name, fetch, channel="unstable"):
    url = f"{REGISTRY}/-/package/{quote(name, safe='')}/dist-tags"
    with fetch(url, timeout=30) as response:
        tags = json.load(response)
    if not isinstance(tags, dict) or any(
        not isinstance(value, str) for value in tags.values()
    ):
        raise ValueError(f"invalid dist-tags response for {name}")
    return tags.get(channel)


def promote(directory, version, fetch=None, run=subprocess.run, *, baseline=None):
    if LEGACY.fullmatch(version) or not re.fullmatch(
        r"0\.0\.0-(?:unstable\.(?:[1-9][0-9]{11}\.)?|preview\.[1-9][0-9]{11}\.)[1-9][0-9]*\.[1-9][0-9]*",
        version,
    ):
        raise ValueError("invalid approved npm prerelease version")
    preview = preview_order(version) is not None
    channel = "next" if preview else "unstable"
    if fetch is None:
        fetch = CHECK.build_opener(CHECK.RejectRedirect()).open
    directory = Path(directory)
    # Prove every target version is present and byte-identical before querying or writing tags.
    reconciled = CHECK.reconcile(directory, version, fetch)
    if reconciled["missing"]:
        raise ValueError(
            f"npm has not confirmed all prepared archives: {', '.join(reconciled['missing'])}"
        )
    names = [
        f"@datamitsu/{archive.stem}" for archive in sorted(directory.glob("*.tgz"))
    ]
    if baseline is not None and (
        not isinstance(baseline, dict)
        or set(baseline) != set(names)
        or any(
            value is not None
            and (
                not isinstance(value, str)
                or not (_stable_version(value) if preview else LEGACY.fullmatch(value))
            )
            for value in baseline.values()
        )
    ):
        raise ValueError(
            "cutover baseline must pin every package to a legacy version or null"
        )
    target_order = candidate_order()
    states = {}
    retained = False
    for name in names:
        current = unstable_tag(name, fetch, channel)
        if current is None:
            if preview and (baseline is None or baseline[name] is not None):
                raise ValueError(
                    f"unknown next pointer for {name}; explicit null baseline required"
                )
            if baseline is not None and baseline[name] is not None:
                raise ValueError(f"pinned unstable tag disappeared for {name}")
            states[name] = None
            continue
        if preview:
            tagged = _stable_version(current)
            if tagged and tagged[1]:
                retained = True
                continue
            if preview_order(current) is None:
                raise ValueError(f"unrecognized next pointer for {name}: {current!r}")
        if LEGACY.fullmatch(current):
            if baseline is None or baseline[name] != current:
                raise ValueError(
                    f"legacy unstable tag does not match a pinned cutover baseline for {name}"
                )
            states[name] = current
            continue
        existing_order = resolve_run_order(current, fetch)
        if existing_order[0] != target_order[0]:
            raise ValueError(
                f"refusing to compare unstable runs from different workflows for {name}"
            )
        if existing_order > target_order:
            raise ValueError(
                f"refusing to move {name} unstable tag backward from {current}"
            )
        if existing_order == target_order and current != version:
            raise ValueError(f"conflicting unstable version for {name}: {current}")
        states[name] = current
    if retained:
        return {
            "version": version,
            "channel": channel,
            "promoted": [],
            "retained": "rc",
        }
    # The complete scan precedes all writes. Equal target is retry-safe for split promotions.
    for name, current in states.items():
        if current != version:
            run(
                [
                    "npm",
                    "dist-tag",
                    "add",
                    f"{name}@{version}",
                    channel,
                    "--registry",
                    REGISTRY,
                ],
                check=True,
            )
    for name in names:
        observed = unstable_tag(name, fetch, channel)
        if observed != version:
            raise ValueError(
                f"npm {channel} tag verification failed for {name}: {observed!r}"
            )
    return {"version": version, "promoted": names}


if __name__ == "__main__":
    if len(sys.argv) not in (3, 4):
        sys.exit(
            "usage: promote-npm-unstable.py STAGED_NPM_DIRECTORY VERSION [BASELINE_JSON]"
        )
    baseline = json.loads(Path(sys.argv[3]).read_text()) if len(sys.argv) == 4 else None
    if len(sys.argv) == 4 and not isinstance(baseline, dict):
        sys.exit("promotion baseline must be a JSON object")
    target = Path(sys.argv[1])
    version = sys.argv[2]
    if _stable_version(version) is not None:
        print(json.dumps(promote_tagged(target, version, baseline=baseline)))
    else:
        print(json.dumps(promote(target, version, baseline=baseline)))
