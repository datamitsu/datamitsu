#!/usr/bin/env python3
"""Create and verify exact archive subjects bound to a release preparation.

Every tagged preparation is subject to this proof requirement, regardless of
index age or optional index fields. Legacy proof-less indexes fail explicitly.
"""

import argparse
import hashlib
import importlib.util
import json
import re
import subprocess
import sys
from pathlib import Path

SCRIPT_DIR = Path(__file__).resolve().parent
PUBLISHER = SCRIPT_DIR / "publish-prerelease.py"
SPEC = importlib.util.spec_from_file_location("publish_prerelease", PUBLISHER)
if SPEC is None or SPEC.loader is None:
    raise ImportError(f"cannot load {PUBLISHER.name}")
PUBLISH = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(PUBLISH)
PREDICATE_TYPE = "https://slsa.dev/provenance/v1"


def expected_subjects(directory, version):
    root = Path(directory).resolve(strict=True)
    assets = PUBLISH.asset_plan(root, version, unsigned=True)
    binary = re.compile(
        rf"datamitsu_{re.escape(version)}_(?:linux|darwin|freebsd|windows)_(?:amd64|arm64)(?:\.exe)?$"
    )
    suffixes = (".tar.gz", ".zip", ".sbom", ".deb", ".rpm", ".apk", ".wasm")
    names = [
        name for name in assets if name.endswith(suffixes) or binary.fullmatch(name)
    ]
    if not names:
        raise ValueError("release preparation has no expected archive subjects")
    paths = {}
    for name in sorted(names):
        asset_path = Path(assets[name][0])
        if not asset_path.is_absolute():
            asset_path = root / asset_path
        try:
            relative = asset_path.relative_to(root)
        except ValueError as error:
            raise ValueError(
                f"publisher asset path escapes the release payload: {name}"
            ) from error
        current = root
        for part in relative.parts:
            current = current / part
            if current.is_symlink():
                raise ValueError(f"unsafe symlink in release asset path: {name}")
        paths[name] = asset_path
    return paths


def _hash(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def recompute_subjects(directory, version):
    directory = Path(directory).resolve(strict=True)
    asset_paths = expected_subjects(directory, version)
    names = list(asset_paths)
    checksums = directory / "checksums.txt"
    rows = checksums.read_text().splitlines()
    parsed = {}
    for row in rows:
        match = re.fullmatch(r"([0-9a-f]{64})  ([^/\\\s]+)", row)
        if match is None or match.group(2) in parsed:
            raise ValueError("invalid or duplicate producer checksum entry")
        parsed[match.group(2)] = match.group(1)
    expected = {}
    for name, path in asset_paths.items():
        if not path.is_file() or path.stat().st_size == 0:
            raise ValueError(f"missing or unsafe prepared archive: {name}")
        digest = _hash(path)
        if parsed.get(name) != digest:
            raise ValueError(
                f"producer checksum does not match delivered bytes: {name}"
            )
        expected[name] = digest
    if set(parsed) != set(names):
        raise ValueError("producer checksum subject set differs from expected archives")
    return expected


def build_predicate(metadata, signing_attempt):
    if not re.fullmatch(r"[1-9][0-9]*", signing_attempt):
        raise ValueError("invalid signing attempt")
    repo_url = f"https://github.com/{metadata['repository']}"
    source_ref = f"refs/tags/{metadata['source_tag']}"
    return {
        "buildDefinition": {
            "buildType": "https://slsa-framework.github.io/github-actions-buildtypes/workflow/v1",
            "externalParameters": {
                "workflow": {
                    "repository": repo_url,
                    "ref": source_ref,
                    "path": ".github/workflows/release.yml",
                },
                "preparation": {
                    "run_id": metadata["run_id"],
                    "producing_attempt": metadata["producing_attempt"],
                    "index_id": metadata["index_id"],
                    "index_archive_digest": metadata["index_archive_digest"],
                },
            },
            "resolvedDependencies": [
                {
                    "uri": f"git+{repo_url}@{source_ref}",
                    "digest": {"gitCommit": metadata["source_sha"]},
                }
            ],
        },
        "runDetails": {
            "builder": {"id": "https://github.com/actions/runner/github-hosted"},
            "metadata": {
                "invocationId": f"{repo_url}/actions/runs/{metadata['run_id']}/attempts/{signing_attempt}"
            },
        },
    }


def prepare(
    directory, version, metadata, *, signing_attempt, output_checksums, output_predicate
):
    subjects = recompute_subjects(directory, version)
    rows = "".join(f"{digest}  {name}\n" for name, digest in subjects.items())
    Path(output_checksums).write_text(rows)
    predicate = build_predicate(metadata, signing_attempt)
    Path(output_predicate).write_text(json.dumps(predicate, sort_keys=True) + "\n")
    return subjects


def _statements_from_output(stdout):
    value = json.loads(stdout)
    records = value if isinstance(value, list) else [value]
    statements = []
    for item in records:
        if not isinstance(item, dict):
            continue
        result = item.get("verificationResult", item)
        statement = result.get("statement") if isinstance(result, dict) else None
        if isinstance(statement, dict):
            statements.append(statement)
    if not statements:
        raise ValueError("archive attestation returned no statement")
    return statements


def _subject_digests(statement):
    subjects = statement.get("subject")
    if not isinstance(subjects, list):
        return None
    result = {}
    for item in subjects:
        if not isinstance(item, dict) or set(item) != {"name", "digest"}:
            return None
        name, digest = item["name"], item["digest"]
        if (
            not isinstance(name, str)
            or not isinstance(digest, dict)
            or set(digest) != {"sha256"}
            or not isinstance(digest["sha256"], str)
            or name in result
        ):
            return None
        result[name] = digest["sha256"]
    return result


def _without_signing_attempt(statement):
    normalized = json.loads(json.dumps(statement))
    metadata = normalized["predicate"]["runDetails"]["metadata"]
    metadata["invocationId"] = re.sub(
        r"/attempts/[1-9][0-9]*$",
        "/attempts/{signing_attempt}",
        metadata["invocationId"],
    )
    return normalized


def _select_statement(statements, subjects, metadata):
    matching = [
        statement
        for statement in statements
        if statement.get("_type") == "https://in-toto.io/Statement/v1"
        and statement.get("predicateType") == PREDICATE_TYPE
        and _subject_digests(statement) == subjects
        and _predicate_matches(statement.get("predicate"), metadata)
    ]
    if not matching:
        raise ValueError(
            "verified archive attestation does not match exact preparation"
        )
    expected = _without_signing_attempt(matching[0])
    if any(
        _without_signing_attempt(statement) != expected for statement in matching[1:]
    ):
        raise ValueError(
            "matching archive attestations conflict beyond signing attempt"
        )
    return matching[0]


def _predicate_matches(predicate, metadata):
    repo_url = f"https://github.com/{metadata['repository']}"
    source_ref = f"refs/tags/{metadata['source_tag']}"
    build = predicate.get("buildDefinition") if isinstance(predicate, dict) else None
    details = predicate.get("runDetails") if isinstance(predicate, dict) else None
    if not isinstance(build, dict) or not isinstance(details, dict):
        return False
    invocation_metadata = details.get("metadata")
    if not isinstance(invocation_metadata, dict):
        return False
    expected_external = {
        "workflow": {
            "repository": repo_url,
            "ref": source_ref,
            "path": ".github/workflows/release.yml",
        },
        "preparation": {
            "run_id": metadata["run_id"],
            "producing_attempt": metadata["producing_attempt"],
            "index_id": metadata["index_id"],
            "index_archive_digest": metadata["index_archive_digest"],
        },
    }
    expected_dependency = {
        "uri": f"git+{repo_url}@{source_ref}",
        "digest": {"gitCommit": metadata["source_sha"]},
    }
    invocation = invocation_metadata.get("invocationId", "")
    if not isinstance(invocation, str):
        return False
    match = re.fullmatch(
        re.escape(f"{repo_url}/actions/runs/{metadata['run_id']}/attempts/")
        + r"([1-9][0-9]*)",
        invocation,
    )
    return (
        build.get("buildType")
        == "https://slsa-framework.github.io/github-actions-buildtypes/workflow/v1"
        and build.get("externalParameters") == expected_external
        and build.get("resolvedDependencies") == [expected_dependency]
        and details.get("builder")
        == {"id": "https://github.com/actions/runner/github-hosted"}
        and match is not None
        and int(match.group(1)) >= int(metadata["producing_attempt"])
    )


def verify(directory, version, metadata, *, run=subprocess.run):
    subjects = recompute_subjects(directory, version)
    asset_paths = expected_subjects(directory, version)
    target = next(
        (path for name, path in asset_paths.items() if path.name == name),
        None,
    )
    if target is None:
        raise ValueError("no archive path matches its attested subject name")
    source_tag = metadata["source_tag"]
    command = [
        "gh",
        "attestation",
        "verify",
        str(target),
        "--repo",
        metadata["repository"],
        "--signer-workflow",
        "datamitsu/datamitsu/.github/workflows/release.yml",
        "--signer-digest",
        metadata["source_sha"],
        "--source-ref",
        f"refs/tags/{source_tag}",
        "--source-digest",
        metadata["source_sha"],
        "--predicate-type",
        PREDICATE_TYPE,
        "--format",
        "json",
    ]
    try:
        result = run(command, check=True, capture_output=True, text=True)
        statements = _statements_from_output(result.stdout)
    except (subprocess.CalledProcessError, ValueError, TypeError) as error:
        raise ValueError(
            "tagged archive attestation is missing or invalid; all tagged indexes, "
            "including recovery indexes, require the archive-attestation policy "
            "introduced with this verifier. Legacy indexes need an explicitly "
            "approved legacy recovery path; they are not silently accepted."
        ) from error
    _select_statement(statements, subjects, metadata)
    return list(subjects)


def _metadata(args):
    values = {
        "repository": args.repository,
        "source_tag": args.source_tag,
        "source_sha": args.source_sha,
        "run_id": args.run_id,
        "producing_attempt": args.producing_attempt,
        "index_id": args.index_id,
        "index_archive_digest": args.index_archive_digest,
    }
    if values["repository"] != "datamitsu/datamitsu":
        raise ValueError("unapproved archive-attestation repository")
    for field in ("source_sha",):
        if not re.fullmatch(r"[0-9a-f]{40}", values[field]):
            raise ValueError(f"invalid {field}")
    for field in ("run_id", "producing_attempt", "index_id"):
        if not re.fullmatch(r"[1-9][0-9]*", values[field]):
            raise ValueError(f"invalid {field}")
    if not re.fullmatch(r"sha256:[0-9a-f]{64}", values["index_archive_digest"]):
        raise ValueError("invalid index archive digest")
    if not re.fullmatch(
        r"v(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-rc\.(?:0|[1-9][0-9]*))?",
        values["source_tag"],
    ):
        raise ValueError("invalid tagged release source")
    return values


def _parser():
    parser = argparse.ArgumentParser()
    parser.add_argument("mode", choices=("prepare", "verify"))
    parser.add_argument("directory", type=Path)
    parser.add_argument("version")
    parser.add_argument("--repository", required=True)
    parser.add_argument("--source-tag", required=True)
    parser.add_argument("--source-sha", required=True)
    parser.add_argument("--run-id", required=True)
    parser.add_argument("--producing-attempt", required=True)
    parser.add_argument("--index-id", required=True)
    parser.add_argument("--index-archive-digest", required=True)
    parser.add_argument("--signing-attempt")
    parser.add_argument("--output-checksums")
    parser.add_argument("--output-predicate")
    return parser


if __name__ == "__main__":
    args = _parser().parse_args()
    try:
        metadata = _metadata(args)
        if args.mode == "prepare":
            if (
                not args.output_checksums
                or not args.output_predicate
                or not args.signing_attempt
            ):
                raise ValueError(
                    "prepare requires signing attempt and checksum/predicate output paths"
                )
            if args.version != metadata["source_tag"][1:]:
                raise ValueError("version does not match the tagged source")
            print(
                json.dumps(
                    {
                        "subjects": prepare(
                            args.directory,
                            args.version,
                            metadata,
                            signing_attempt=args.signing_attempt,
                            output_checksums=args.output_checksums,
                            output_predicate=args.output_predicate,
                        )
                    }
                )
            )
        else:
            if args.version != metadata["source_tag"][1:]:
                raise ValueError("version does not match the tagged source")
            print(
                json.dumps({"verified": verify(args.directory, args.version, metadata)})
            )
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
