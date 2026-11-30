import argparse
import base64
import importlib.util
import json
import re
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path
from types import SimpleNamespace

# cspell:ignore DSSE dsse

SCRIPT_DIR = Path(__file__).resolve().parent
CHECK_SCRIPT = SCRIPT_DIR / "check-npm-release.py"
SPEC = importlib.util.spec_from_file_location("check_npm_release", CHECK_SCRIPT)
if SPEC is None or SPEC.loader is None:
    raise ImportError(f"cannot load {CHECK_SCRIPT.name}")
CHECK = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(CHECK)
FETCH_SCRIPT = SCRIPT_DIR / "fetch-npm-provenance.py"
FETCH_SPEC = importlib.util.spec_from_file_location(
    "fetch_npm_provenance", FETCH_SCRIPT
)
if FETCH_SPEC is None or FETCH_SPEC.loader is None:
    raise ImportError(f"cannot load {FETCH_SCRIPT.name}")
FETCH = importlib.util.module_from_spec(FETCH_SPEC)
FETCH_SPEC.loader.exec_module(FETCH)
REPOSITORY = "datamitsu/datamitsu"
PREDICATE = "https://slsa.dev/provenance/v1"


def _pages(raw, field):
    pages = json.loads(raw)
    if not isinstance(pages, list) or not pages:
        raise ValueError(f"cannot confirm complete {field} inventory")
    entries = []
    totals = set()
    for page in pages:
        if not isinstance(page, dict) or not isinstance(page.get(field), list):
            raise TypeError(f"invalid {field} inventory response")
        total = page.get("total_count")
        if type(total) is not int or total < 0:
            raise ValueError(f"incomplete {field} inventory response")
        totals.add(total)
        entries.extend(page[field])
    if len(totals) != 1 or next(iter(totals)) != len(entries):
        raise ValueError(f"incomplete {field} inventory response")
    return entries


def _attempt_from_bundle(path, run_id):
    bundle = json.loads(path.read_text())
    envelope = bundle.get("dsseEnvelope")
    if (
        not isinstance(envelope, dict)
        or envelope.get("payloadType") != "application/vnd.in-toto+json"
    ):
        raise ValueError("invalid downloaded DSSE bundle")
    try:
        statement = json.loads(base64.b64decode(envelope["payload"], validate=True))
    except (KeyError, ValueError, TypeError) as error:
        raise ValueError("invalid downloaded DSSE payload") from error
    invocation = (
        statement.get("predicate", {})
        .get("runDetails", {})
        .get("metadata", {})
        .get("invocationId", "")
    )
    prefix = f"https://github.com/{REPOSITORY}/actions/runs/{run_id}/attempts/"
    if not isinstance(invocation, str) or not invocation.startswith(prefix):
        raise ValueError(
            "downloaded provenance does not identify the original signing run"
        )
    attempt = invocation.removeprefix(prefix)
    if not re.fullmatch(r"[1-9][0-9]*", attempt):
        raise ValueError("invalid downloaded provenance signing attempt")
    return attempt


def _verify_one(directory, output, package, version, options, attempt, *, run):
    (output / "signing-attempts.json").write_text(
        json.dumps({package: attempt}, sort_keys=True)
    )
    options.provenance_dir = output
    return CHECK.verify_provenance(
        directory, version, options, run=run, packages=[package]
    )


def _recover_from_attestations(
    directory,
    package,
    output,
    version,
    options,
    *,
    run=subprocess.run,
):
    archive = Path(directory) / package
    command = [
        "gh",
        "attestation",
        "verify",
        str(archive),
        "--repo",
        REPOSITORY,
        "--digest-alg",
        "sha512",
        "--signer-workflow",
        "datamitsu/datamitsu/.github/workflows/release.yml",
        "--signer-digest",
        options.source_sha,
        "--source-ref",
        options.source_ref,
        "--source-digest",
        options.source_sha,
        "--predicate-type",
        PREDICATE,
        "--limit",
        "100",
        "--format",
        "json",
    ]
    try:
        result = run(command, check=True, capture_output=True, text=True)
        verified = json.loads(result.stdout)
    except (subprocess.CalledProcessError, ValueError, json.JSONDecodeError) as error:
        raise ValueError(
            "GitHub could not authoritatively verify an original npm bundle; "
            "signing outcome is unknown and must not be retried"
        ) from error
    if not isinstance(verified, list) or not verified or len(verified) >= 100:
        raise ValueError(
            "GitHub attestation results are empty, malformed, or possibly truncated; "
            "signing outcome is unknown and must not be retried"
        )
    valid = []
    with tempfile.TemporaryDirectory(prefix="npm-verified-recovery-") as temp_dir:
        temp = Path(temp_dir).resolve()
        for index, result in enumerate(verified):
            if not isinstance(result, dict):
                raise TypeError("invalid structured GitHub attestation result")
            attestation = result.get("attestation")
            verification = result.get("verificationResult")
            statement = (
                verification.get("statement")
                if isinstance(verification, dict)
                else None
            )
            bundle = (
                attestation.get("bundle") if isinstance(attestation, dict) else None
            )
            if not isinstance(statement, dict) or not isinstance(bundle, dict):
                raise TypeError(
                    "GitHub verification result omitted its verified bundle or statement"
                )
            candidate_output = temp / f"candidate-{index}"
            candidate_output.mkdir(mode=0o700)
            bundle_name = f"{Path(package).stem}.sigstore.json"
            bundle_path = candidate_output / bundle_name
            bundle_path.write_text(json.dumps(bundle))
            envelope = bundle.get("dsseEnvelope")
            if not isinstance(envelope, dict) or not isinstance(
                envelope.get("payload"), str
            ):
                raise TypeError("verified GitHub bundle has no DSSE payload")
            try:
                payload_statement = json.loads(
                    base64.b64decode(envelope["payload"], validate=True)
                )
            except (ValueError, TypeError, json.JSONDecodeError) as error:
                raise ValueError("invalid verified DSSE bundle payload") from error
            if payload_statement != statement:
                raise ValueError(
                    "verified statement does not match the returned DSSE bundle"
                )
            try:
                attempt = _attempt_from_bundle(bundle_path, options.source_run)
                _verify_one(
                    directory,
                    candidate_output,
                    package,
                    version,
                    options,
                    attempt,
                    run=lambda *_args, **_kwargs: None,
                )
            except ValueError:
                continue
            valid.append((json.dumps(bundle).encode(), attempt))
    if len(valid) != 1:
        raise ValueError(
            "no unique verified original npm provenance bundle is available; "
            "signing outcome is unknown and must not be retried"
        )
    raw_bundle, attempt = valid[0]
    output = Path(output)
    output.mkdir(mode=0o700, exist_ok=True)
    (output / f"{Path(package).stem}.sigstore.json").write_bytes(raw_bundle)
    _verify_one(
        directory,
        output,
        package,
        version,
        options,
        attempt,
        run=lambda *_args, **_kwargs: None,
    )
    return attempt


def recover(
    directory,
    output,
    run_id,
    current_attempt,
    producing_attempt,
    index_id,
    package,
    version,
    options,
    *,
    check_output=subprocess.check_output,
    popen=subprocess.Popen,
    run=subprocess.run,
):
    if any(
        not re.fullmatch(r"[1-9][0-9]*", value)
        for value in (run_id, current_attempt, producing_attempt, index_id)
    ):
        raise ValueError("invalid npm provenance recovery identity")
    if package not in CHECK.archive_names():
        raise ValueError("unapproved npm package for provenance recovery")
    if options.repository != REPOSITORY or options.source_run != run_id:
        raise ValueError("npm recovery is not bound to the approved source run")
    if int(current_attempt) <= 1:
        return {"action": "sign", "claim_exists": False}

    api = f"repos/{REPOSITORY}/actions"
    artifacts = _pages(
        check_output(
            [
                "gh",
                "api",
                "--paginate",
                "--slurp",
                f"{api}/runs/{run_id}/artifacts?per_page=100",
            ]
        ),
        "artifacts",
    )
    bundle_pattern = re.compile(
        rf"npm-provenance-{index_id}-([1-9][0-9]*)-{re.escape(Path(package).stem)}"
    )
    bundles = [
        (artifact, match[1])
        for artifact in artifacts
        if (match := bundle_pattern.fullmatch(artifact.get("name", "")))
    ]
    if len(bundles) > 1:
        raise ValueError(
            "multiple original npm bundles exist; refusing ambiguous recovery"
        )
    if bundles:
        artifact, attempt = bundles[0]
        if int(attempt) < int(producing_attempt):
            raise ValueError("saved npm bundle predates the original index")
        output = Path(output)
        try:
            with tempfile.TemporaryDirectory(prefix="npm-saved-bundle-") as temp:
                candidate = Path(temp).resolve()
                candidate.chmod(0o700)
                FETCH.download_bundle(artifact, package, candidate, popen=popen)
                _verify_one(
                    directory, candidate, package, version, options, attempt, run=run
                )
                bundle_name = f"{Path(package).stem}.sigstore.json"
                raw_bundle = (candidate / bundle_name).read_bytes()
        except (
            OSError,
            ValueError,
            TypeError,
            RuntimeError,
            subprocess.CalledProcessError,
            zipfile.BadZipFile,
        ):
            recovered_attempt = _recover_from_attestations(
                directory, package, output, version, options, run=run
            )
            return {
                "action": "reuse",
                "signing_attempt": recovered_attempt,
                "upload_bundle": True,
            }
        output.mkdir(mode=0o700)
        (output / bundle_name).write_bytes(raw_bundle)
        (output / "signing-attempts.json").write_text(
            json.dumps({package: attempt}, sort_keys=True)
        )
        return {"action": "reuse", "signing_attempt": attempt, "upload_bundle": False}

    claim_name = f"npm-provenance-claim-{index_id}-{Path(package).stem}"
    claims = [artifact for artifact in artifacts if artifact.get("name") == claim_name]
    if len(claims) > 1:
        raise ValueError("multiple npm signing claims exist; refusing retry")
    prior_attempts = range(int(producing_attempt), int(current_attempt))
    if not prior_attempts:
        if claims:
            raise ValueError(
                "a claim exists for a newly produced index; refusing signing retry"
            )
        return {"action": "sign", "claim_exists": False}
    all_pre_sign_failures = True
    for attempt in prior_attempts:
        jobs = _pages(
            check_output(
                [
                    "gh",
                    "api",
                    "--paginate",
                    "--slurp",
                    f"{api}/runs/{run_id}/attempts/{attempt}/jobs?per_page=100",
                ]
            ),
            "jobs",
        )
        package_stem = Path(package).stem
        expected_names = {
            f"Attest tagged npm package ({package_stem})",
            f"attest-tagged-npm ({package_stem})",
        }
        matches = [
            job
            for job in jobs
            if job.get("name") in expected_names
            and job.get("run_attempt") == attempt
            and job.get("status") == "completed"
        ]
        if len(matches) != 1:
            all_pre_sign_failures = False
            continue
        if matches[0].get("conclusion") == "skipped":
            continue
        steps = matches[0].get("steps")
        if not isinstance(steps, list):
            all_pre_sign_failures = False
            continue
        attest_steps = [
            step
            for step in steps
            if step.get("name")
            in {
                "Create npm provenance attestation",
                "Generate Generic Attestations",
            }
        ]
        if (
            len(attest_steps) != 1
            or attest_steps[0].get("status") != "completed"
            or attest_steps[0].get("conclusion") != "skipped"
        ):
            all_pre_sign_failures = False

    if all_pre_sign_failures:
        return {"action": "sign", "claim_exists": bool(claims)}

    output = Path(output)
    output.mkdir(mode=0o700)
    attempt = _recover_from_attestations(
        directory, package, output, version, options, run=run
    )
    return {"action": "reuse", "signing_attempt": attempt, "upload_bundle": True}


def _options(args, output):
    return SimpleNamespace(
        repository=args.repository,
        source_sha=args.source_sha,
        source_ref=args.source_ref,
        source_run=args.run_id,
        producing_attempt=args.producing_attempt,
        index_id=args.index_id,
        index_archive_digest=args.index_archive_digest,
        provenance_dir=Path(output),
    )


def _parser():
    parser = argparse.ArgumentParser()
    parser.add_argument("directory", type=Path)
    parser.add_argument("package")
    parser.add_argument("output", type=Path)
    parser.add_argument("run_id")
    parser.add_argument("current_attempt")
    parser.add_argument("producing_attempt")
    parser.add_argument("index_id")
    parser.add_argument("version")
    parser.add_argument("--repository", required=True)
    parser.add_argument("--source-sha", required=True)
    parser.add_argument("--source-ref", required=True)
    parser.add_argument("--index-archive-digest", required=True)
    return parser


if __name__ == "__main__":
    args = _parser().parse_args()
    try:
        options = _options(args, args.output)
        result = recover(
            args.directory,
            args.output,
            args.run_id,
            args.current_attempt,
            args.producing_attempt,
            args.index_id,
            args.package,
            args.version,
            options,
        )
        print(json.dumps(result))
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
