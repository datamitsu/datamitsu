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
CUTOVER = "0.0.0-unstable.20261123.1b818be"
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


def resolve_run_order(version, fetch=None, *, reconciled=False):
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
    base = f"https://api.github.com/repos/{quote(repository, safe='/')}/actions/runs/{run_id}/attempts/{attempt}"

    def get(suffix):
        request = Request(
            base + suffix,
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

    data = get("")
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
    page = get("/jobs?per_page=100")
    jobs = page["jobs"]
    if not isinstance(jobs, list) or len(jobs) != page["total_count"]:
        raise ValueError("incomplete release job inventory")
    for name in ("npm", "delivered", "promote-npm"):
        matches = [job for job in jobs if job["name"] == name]
        if len(matches) != 1:
            raise ValueError(f"missing or ambiguous {name} job")
        job = matches[0]
        # A failed or cancelled tag move can be completed manually. Accept it only
        # after all nine registry pointers agree and immutable delivery is confirmed.
        allowed = (
            {"success", "failure", "cancelled"}
            if name == "promote-npm" and reconciled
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
    return data["workflow_id"], data["run_number"], attempt


def candidate_order():
    workflow = _positive_env("PREPARATION_WORKFLOW_ID")
    run_number = _positive_env("PREPARATION_RUN_NUMBER")
    attempt = _positive_env("PREPARATION_ATTEMPT")
    return workflow, run_number, attempt


def retained_rc(pointers):
    values = set(pointers.values())
    if not any(parsed and parsed[1] for parsed in map(_stable_version, values)):
        return None
    if len(values) != 1:
        raise ValueError(
            "split next pointers: a manual preview cannot replace a partial RC"
        )
    return next(iter(values))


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
        if is_rc and (
            not (parsed_latest := _stable_version(latest)) or parsed_latest[1]
        ):
            raise ValueError(f"unknown stable latest for {name}: {latest!r}")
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
    if baseline is None and version.startswith("0.0.0-unstable."):
        baseline = {
            f"@datamitsu/{Path(name).stem}": CUTOVER for name in CHECK.archive_names()
        }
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
    pointers = {name: unstable_tag(name, fetch, channel) for name in names}
    uniform = len(set(pointers.values())) == 1
    if preview and (rc := retained_rc(pointers)):
        if any(unstable_tag(name, fetch, channel) != rc for name in names):
            raise ValueError("next changed during RC retention")
        return {"version": version, "channel": channel, "promoted": [], "retained": rc}
    orders = {}
    for name, current in pointers.items():
        if current is None:
            if preview and (baseline is None or baseline[name] is not None):
                raise ValueError(
                    f"unknown next pointer for {name}; explicit null baseline required"
                )
            if baseline is not None and baseline[name] is not None:
                raise ValueError(f"pinned unstable tag disappeared for {name}")
            states[name] = None
            continue
        if preview and preview_order(current) is None:
            raise ValueError(f"unrecognized next pointer for {name}: {current!r}")
        if LEGACY.fullmatch(current):
            if baseline is None or baseline[name] != current:
                raise ValueError(
                    f"legacy unstable tag does not match a pinned cutover baseline for {name}"
                )
            states[name] = current
            continue
        if current not in orders:
            orders[current] = resolve_run_order(current, fetch, reconciled=uniform)
        existing_order = orders[current]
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
