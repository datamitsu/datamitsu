# cspell:ignore newurl
import argparse
import base64
import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile
import threading
import time
from concurrent.futures import ThreadPoolExecutor, as_completed
from http.client import IncompleteRead
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.parse import quote, unquote, urlsplit
from urllib.request import HTTPRedirectHandler, build_opener

REGISTRY = "https://registry.npmjs.org"
WRAPPER_ARCHIVE = "datamitsu.tgz"
PACKAGE_WAIT = 60 * 60
JOB_BUDGET = 5 * 60 * 60
PROVENANCE_VERIFY_LOCK = threading.Lock()
NPM_OUTPUT_LOCK = threading.Lock()
NUMBER = r"(?:0|[1-9][0-9]*)"
TAGGED_VERSION = re.compile(rf"{NUMBER}\.{NUMBER}\.{NUMBER}(?:-rc\.({NUMBER}))?")
MANUAL_VERSION = re.compile(
    r"0\.0\.0-(?:(unstable)\.(?:[1-9][0-9]{11}\.)?|(preview)\.[1-9][0-9]{11}\.)"
    r"[1-9][0-9]*\.[1-9][0-9]*"
)


def channel_for_version(version):
    if tagged := TAGGED_VERSION.fullmatch(version):
        return "next" if tagged[1] is not None else "latest"
    if manual := MANUAL_VERSION.fullmatch(version):
        return "unstable" if manual[1] else "preview"
    raise ValueError("invalid approved npm version")


def read_dist_tags(package, fetch=None):
    if fetch is None:
        fetch = build_opener(RejectRedirect()).open
    if not isinstance(package, str) or not package.startswith("@datamitsu/"):
        raise ValueError("npm package must be fully scoped under @datamitsu")
    url = f"{REGISTRY}/-/package/{quote(package, safe='')}/dist-tags"
    with fetch(url, timeout=30) as response:
        tags = json.load(response)
    if not isinstance(tags, dict) or not all(
        isinstance(k, str) and isinstance(v, str) for k, v in tags.items()
    ):
        raise ValueError(f"invalid npm dist-tags for {package}")
    return tags


class RejectRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise ValueError("unexpected redirect from npm registry")


def archive_names():
    return [
        f"datamitsu-{platform}-{arch}.tgz"
        for platform in ("darwin", "freebsd", "linux", "win32")
        for arch in ("arm64", "x64")
    ] + [WRAPPER_ARCHIVE]


def archive_inventory(directory):
    names = archive_names()
    if {path.name for path in directory.glob("*.tgz")} != set(names):
        raise ValueError("unexpected npm archive inventory")
    archives = {}
    for name in names:
        with (directory / name).open("rb") as file:
            digest = hashlib.file_digest(file, "sha512").digest()
        archives[name] = "sha512-" + base64.b64encode(digest).decode("ascii")
    return archives


def package_for(filename):
    return f"@datamitsu/{Path(filename).stem}"


def exact_dist(filename, version, integrity, fetch):
    package = package_for(filename)
    try:
        response = fetch(
            f"{REGISTRY}/{quote(package, safe='')}/{quote(version, safe='')}",
            timeout=30,
        )
    except HTTPError as error:
        if error.code == 404:
            error.close()
            return None
        raise
    with response:
        metadata = json.load(response)
    if metadata.get("name") != package or metadata.get("version") != version:
        raise ValueError(
            f"registry did not return exact coordinate {package}@{version}"
        )
    dist = metadata.get("dist", {})
    if dist.get("integrity") != integrity:
        raise ValueError(f"published {package}@{version} differs from prepared bytes")
    return dist


def reconcile_inventory(archives, version, fetch):
    result = {"present": [], "missing": []}
    for name, digest in archives.items():
        result[
            "present"
            if exact_dist(name, version, digest, fetch) is not None
            else "missing"
        ].append(name)
    return result


def reconcile(directory, version, fetch=None):
    return reconcile_inventory(
        archive_inventory(Path(directory)),
        version,
        fetch or build_opener(RejectRedirect()).open,
    )


def wait_read(label, probe, fetch, deadline):
    delay = 5
    while time.monotonic() < deadline:
        pause = delay
        try:

            def bounded_fetch(url, timeout):
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise TimeoutError("confirmation deadline reached")
                return fetch(url, timeout=min(timeout, remaining))

            result = probe(bounded_fetch)
            if result and time.monotonic() < deadline:
                return result
            reason = "not yet visible"
        except HTTPError as error:
            if error.code not in {404, 408, 429, 500, 502, 503, 504}:
                error.close()
                raise
            reason = f"HTTP {error.code}"
            retry_after = error.headers.get("Retry-After", "")
            if retry_after.isascii() and retry_after.isdecimal():
                pause = max(pause, int(retry_after))
            error.close()
        except (ConnectionError, TimeoutError, IncompleteRead) as error:
            reason = type(error).__name__
        except URLError as error:
            if not isinstance(error.reason, (ConnectionError, TimeoutError)):
                raise
            reason = type(error.reason).__name__
        pause = min(pause, max(0, deadline - time.monotonic()))
        print(
            f"Waiting for {label}: {reason}; next read in {pause:.0f}s",
            file=sys.stderr,
            flush=True,
        )
        time.sleep(pause)
        delay = min(delay * 2, 60)
    raise TimeoutError(
        f"Timed out confirming {label}; publication is unconfirmed. Preserve the bundle; do not republish."
    )


def wait_visible(archive, version, channel, integrity, fetch, deadline):
    package = package_for(archive.name)
    coordinate = f"{package}@{version}"
    dist = wait_read(
        coordinate,
        lambda get: exact_dist(archive.name, version, integrity, get),
        fetch,
        deadline,
    )
    url = f"{REGISTRY}/{package}/-/{archive.stem}-{version}.tgz"
    if dist.get("tarball") != url:
        raise ValueError(f"unexpected npm tarball URL for {coordinate}")
    with archive.open("rb") as file:
        expected = hashlib.file_digest(file, "sha256").digest()
    size = archive.stat().st_size

    def download(get):
        digest = hashlib.sha256()
        count = 0
        with get(url, timeout=30) as response:
            while block := response.read(min(1024 * 1024, size - count + 1)):
                count += len(block)
                if count > size:
                    raise ValueError(
                        f"CDN tarball exceeds prepared size for {coordinate}"
                    )
                if time.monotonic() >= deadline:
                    raise TimeoutError("tarball confirmation deadline reached")
                digest.update(block)
        if count != size or digest.digest() != expected:
            raise ValueError(
                f"CDN tarball differs from prepared bytes for {coordinate}"
            )
        return True

    wait_read(f"CDN tarball {coordinate}", download, fetch, deadline)
    wait_read(
        f"{coordinate} on {channel}",
        lambda get: read_dist_tags(package, get).get(channel) == version,
        fetch,
        deadline,
    )


def _npm_provenance_call(command, npm_cli_root, payload, output_dir=None):
    if not npm_cli_root:
        raise ValueError("npm provenance requires the pinned npm distribution root")
    payload.setdefault("tufCachePath", str(Path(npm_cli_root).parent / "sigstore-tuf"))
    argv = [
        "node",
        str(Path(__file__).with_name("npm-provenance.mjs")),
        command,
        str(npm_cli_root),
    ]
    if output_dir is not None:
        argv.append(str(output_dir))
    try:
        result = subprocess.run(
            argv,
            input=json.dumps(payload),
            capture_output=True,
            text=True,
            check=False,
            timeout=600 if command in {"sign", "verify-files"} else 60,
        )
    except subprocess.TimeoutExpired as error:
        raise TimeoutError(f"npm provenance {command} timed out") from error
    if result.returncode:
        raise ValueError(f"npm provenance {command} failed: {result.stderr.strip()}")
    try:
        return json.loads(result.stdout)
    except json.JSONDecodeError as error:
        raise ValueError("npm provenance helper returned invalid JSON") from error


def _provenance_packages(archives, filenames, version):
    packages = []
    for filename in filenames:
        integrity = archives[filename]
        if not integrity.startswith("sha512-"):
            raise ValueError(f"invalid prepared SHA-512 for {filename}")
        try:
            sha512 = base64.b64decode(integrity[7:], validate=True).hex()
        except ValueError as error:
            raise ValueError(f"invalid prepared SHA-512 for {filename}") from error
        if len(sha512) != 128:
            raise ValueError(f"invalid prepared SHA-512 for {filename}")
        packages.append(
            {
                "filename": filename,
                "packageName": package_for(filename),
                "version": version,
                "sha512": sha512,
            }
        )
    return packages


def _verify_public_provenance(
    filename, packages, version, context, npm_cli_root, fetch, deadline
):
    package = next(item for item in packages if item["filename"] == filename)
    try:
        sha512 = bytes.fromhex(package["sha512"])
    except ValueError as error:
        raise ValueError(
            f"invalid expected npm provenance digest for {filename}"
        ) from error
    integrity = "sha512-" + base64.b64encode(sha512).decode("ascii")

    def bounded_fetch(url, timeout):
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError("npm provenance read-back deadline reached")
        return fetch(url, timeout=min(timeout, remaining))

    dist = exact_dist(filename, version, integrity, bounded_fetch)
    if dist is None:
        return False
    attestation_metadata = dist.get("attestations")
    if not isinstance(attestation_metadata, dict):
        return False
    attestation_url = attestation_metadata.get("url")
    if not isinstance(attestation_url, str):
        return False
    parsed = urlsplit(attestation_url)
    registry = urlsplit(REGISTRY)
    if (
        parsed.scheme != "https"
        or parsed.netloc != registry.netloc
        or not parsed.path.startswith("/-/npm/v1/attestations/")
        or parsed.query
        or parsed.fragment
        or parsed.username
        or parsed.password
    ):
        raise ValueError(
            f"unexpected npm attestation URL for {package['packageName']}@{version}"
        )
    with bounded_fetch(attestation_url, 30) as response:
        record = json.load(response)
    entries = record.get("attestations")
    if not isinstance(entries, list):
        raise TypeError(
            f"invalid npm attestation response for {package['packageName']}@{version}"
        )
    slsa = [
        entry
        for entry in entries
        if entry.get("predicateType") == "https://slsa.dev/provenance/v1"
    ]
    if not slsa:
        return False
    if len(slsa) != 1 or not isinstance(slsa[0].get("bundle"), dict):
        raise ValueError(
            f"ambiguous npm SLSA provenance for {package['packageName']}@{version}"
        )

    lock_timeout = min(30, max(0, deadline - time.monotonic()))
    if not PROVENANCE_VERIFY_LOCK.acquire(timeout=lock_timeout):
        return False
    try:
        result = _npm_provenance_call(
            "verify-bundle",
            npm_cli_root,
            {
                "context": context,
                "package": package,
                "bundle": slsa[0]["bundle"],
            },
        )
    finally:
        PROVENANCE_VERIFY_LOCK.release()
    if result.get("verified") == filename:
        return True
    raise ValueError(f"unexpected npm provenance verification response for {filename}")


def _validate_provenance_request(mode, context, npm_cli_root):
    if mode not in {"automatic", "split"}:
        raise ValueError("npm publication requires automatic or split provenance")
    if not isinstance(context, dict):
        raise TypeError("npm publication requires verified provenance context")
    for key in ("productSha", "workflowSha"):
        if not re.fullmatch(r"[0-9a-f]{40}", context.get(key, "")):
            raise ValueError(f"invalid provenance {key}")
    for key in ("productRef", "controlRef"):
        if not isinstance(context.get(key), str) or not re.fullmatch(
            r"refs/(?:heads|tags)/[A-Za-z0-9._/-]+", context[key]
        ):
            raise ValueError(f"invalid provenance {key}")
    if context.get("repository") != "datamitsu/datamitsu":
        raise ValueError("invalid provenance repository")
    if context.get("serverUrl") != "https://github.com":
        raise ValueError("invalid provenance server URL")
    if context.get("workflowPath") != ".github/workflows/release.yml":
        raise ValueError("invalid trusted workflow path")
    if context.get("workflowRef") != (
        f"{context['repository']}/{context['workflowPath']}@{context['controlRef']}"
    ):
        raise ValueError("workflow ref does not match the trusted control ref")
    if context.get("runnerEnvironment") != "github-hosted":
        raise ValueError("npm provenance requires a GitHub-hosted runner")
    if context.get("eventName") not in {"workflow_dispatch", "push"}:
        raise ValueError("unsupported npm provenance event")
    for key in ("runId", "runAttempt"):
        if not re.fullmatch(r"[1-9][0-9]*", context.get(key, "")):
            raise ValueError(f"invalid provenance {key}")
    if mode == "automatic" and context["productSha"] != context["workflowSha"]:
        raise ValueError("automatic npm provenance cannot describe a split product SHA")
    if mode == "split" and (
        context["productSha"] == context["workflowSha"]
        or context.get("eventName") != "workflow_dispatch"
    ):
        raise ValueError(
            "split npm provenance requires workflow_dispatch with a distinct product SHA"
        )
    if mode == "split":
        for key in ("repositoryId", "repositoryOwnerId"):
            if not re.fullmatch(r"[1-9][0-9]*", context.get(key, "")):
                raise ValueError(f"invalid provenance {key}")
        inputs = context.get("workflowInputs")
        if not isinstance(inputs, dict) or set(inputs) != {"mode", "product_ref"}:
            raise ValueError(
                "split provenance requires only mode and product_ref workflow inputs"
            )
        if not all(isinstance(inputs[key], str) for key in ("mode", "product_ref")):
            raise TypeError("workflow_dispatch inputs must be strings")
        if (
            inputs["mode"] != "unstable"
            or context["productRef"] != f"refs/heads/{inputs['product_ref']}"
        ):
            raise ValueError(
                "raw workflow_dispatch inputs do not match the resolved product ref"
            )
    if not npm_cli_root:
        raise ValueError("npm publication requires the pinned npm distribution root")


def _npm_output_text(value):
    if isinstance(value, bytes):
        return value.decode("utf-8", errors="replace")
    return value if isinstance(value, str) else ""


def _definitive_npm_rejection(stdout, package, registry):
    try:
        payload = json.loads(_npm_output_text(stdout))
    except (json.JSONDecodeError, TypeError):
        return None
    error = payload.get("error") if isinstance(payload, dict) else None
    if (
        not isinstance(error, dict)
        or error.get("code") != "E422"
        or not isinstance(error.get("summary"), str)
    ):
        return None
    summary = error["summary"].splitlines()
    if not summary:
        return None
    summary = summary[0]
    match = re.fullmatch(
        r"422 Unprocessable Entity - PUT (\S+)(?: - [^\r\n]*)?",
        summary,
    )
    if match is None:
        return None
    try:
        target = urlsplit(match.group(1))
        expected = urlsplit(registry)
    except ValueError:
        return None
    if (
        target.scheme != expected.scheme
        or target.netloc.lower() != expected.netloc.lower()
        or target.query
        or target.fragment
        or unquote(target.path) != f"/{package}"
    ):
        return None
    return summary


def upload_missing(
    directory,
    version,
    fetch=None,
    run=subprocess.run,
    *,
    provenance_mode=None,
    provenance_context=None,
    npm_cli_root=None,
    provenance_checker=_verify_public_provenance,
    provenance_runner=_npm_provenance_call,
):
    channel = channel_for_version(version)
    directory = Path(directory)
    if not isinstance(provenance_context, dict):
        raise TypeError("npm publication requires verified provenance context")
    provenance_context = {**provenance_context, "mode": provenance_mode}
    _validate_provenance_request(provenance_mode, provenance_context, npm_cli_root)
    supplied_fetch = fetch
    fetch = fetch or build_opener(RejectRedirect()).open
    archives = archive_inventory(directory)
    job_deadline = time.monotonic() + JOB_BUDGET
    before = reconcile_inventory(archives, version, fetch)
    platform_archives = {
        name: digest for name, digest in archives.items() if name != WRAPPER_ARCHIVE
    }
    packages = _provenance_packages(archives, archives, version)

    def confirm(filename, package_fetch):
        deadline = min(job_deadline, time.monotonic() + PACKAGE_WAIT)
        wait_visible(
            directory / filename,
            version,
            channel,
            archives[filename],
            package_fetch,
            deadline,
        )
        wait_read(
            f"{package_for(filename)}@{version} SLSA v1 provenance",
            lambda _get: provenance_checker(
                filename,
                packages,
                version,
                provenance_context,
                npm_cli_root,
                package_fetch,
                deadline,
            ),
            package_fetch,
            deadline,
        )

    for filename in before["present"]:
        confirm(filename, fetch)

    def publish_missing(bundles):
        def publish(filename, package_fetch):
            if time.monotonic() >= job_deadline:
                raise TimeoutError(
                    f"npm publication budget exhausted before submitting {filename}"
                )
            command = [
                "npm",
                "publish",
                str((directory / filename).resolve()),
                "--fetch-retries=0",
                "--registry",
                REGISTRY,
                "--tag",
                channel,
                "--access",
                "public",
                "--ignore-scripts",
                "--json",
            ]
            if provenance_mode == "automatic":
                command.append("--provenance")
            else:
                command.extend(["--provenance-file", str(bundles[filename])])
            print(
                f"Submitting {package_for(filename)}@{version} once",
                file=sys.stderr,
                flush=True,
            )
            with tempfile.TemporaryDirectory() as cwd:
                publish_env = os.environ.copy()
                publish_env.update(
                    {
                        "HOME": cwd,
                        "XDG_DATA_HOME": str(Path(cwd) / ".local" / "share"),
                        "NPM_CONFIG_CACHE": str(Path(cwd) / ".npm-cache"),
                    }
                )
                try:
                    run(
                        command,
                        cwd=cwd,
                        check=True,
                        env=publish_env,
                        stdout=subprocess.PIPE,
                        text=True,
                        encoding="utf-8",
                        errors="replace",
                    )
                except subprocess.CalledProcessError as error:
                    stdout = _npm_output_text(error.stdout)
                    summary = _definitive_npm_rejection(
                        stdout, package_for(filename), REGISTRY
                    )
                    if summary is not None:
                        message = (
                            f"npm publish rejected {package_for(filename)}@{version} "
                            f"with E422: {summary}"
                        )
                        with NPM_OUTPUT_LOCK:
                            print(message, file=sys.stderr, flush=True)
                        raise ValueError(message) from error
                    print(
                        f"npm publish exited {error.returncode} for "
                        f"{package_for(filename)}@{version}; checking the registry "
                        "without resubmitting",
                        file=sys.stderr,
                        flush=True,
                    )
            confirm(filename, package_fetch)

        failures = []
        platform_missing = [
            name for name in before["missing"] if name in platform_archives
        ]
        with ThreadPoolExecutor(max_workers=len(platform_archives)) as executor:
            futures = {
                executor.submit(
                    publish,
                    filename,
                    supplied_fetch or build_opener(RejectRedirect()).open,
                ): filename
                for filename in platform_missing
            }
            for future in as_completed(futures):
                filename = futures[future]
                try:
                    future.result()
                except (
                    OSError,
                    ValueError,
                    TypeError,
                    AttributeError,
                    subprocess.SubprocessError,
                ) as error:
                    error.add_note(f"npm package archive: {filename}")
                    failures.append((filename, error))
        if failures:
            if len(failures) == 1:
                filename, error = failures[0]
                raise ValueError(f"npm package {filename} failed: {error}") from error
            raise ValueError(
                "platform npm publication failed: "
                + "; ".join(f"{name}: {error}" for name, error in sorted(failures))
            ) from failures[0][1]

        wrapper = WRAPPER_ARCHIVE
        if wrapper in before["missing"]:
            publish(
                wrapper,
                supplied_fetch or build_opener(RejectRedirect()).open,
            )
        for filename in archives:
            package = package_for(filename)
            wait_read(
                f"final {package}@{version} on {channel}",
                lambda get, pkg=package: (
                    read_dist_tags(pkg, get).get(channel) == version
                ),
                fetch,
                min(job_deadline, time.monotonic() + PACKAGE_WAIT),
            )
        return {
            "channel": channel,
            "reused": before["present"],
            "uploaded": before["missing"],
            "verified": list(archives),
        }

    if provenance_mode == "automatic" or not before["missing"]:
        return publish_missing({})

    with tempfile.TemporaryDirectory(prefix="npm-provenance-") as temporary:
        bundles = {
            filename: Path(temporary) / f"{Path(filename).stem}.sigstore.json"
            for filename in before["missing"]
        }
        payload = {
            "context": {**provenance_context, "mode": "split"},
            "packages": _provenance_packages(archives, before["missing"], version),
        }
        provenance_runner("sign", npm_cli_root, payload, temporary)
        files = set(Path(temporary).iterdir())
        if files != set(bundles.values()):
            raise ValueError(
                "generated npm provenance inventory does not match pending archives"
            )
        provenance_runner(
            "verify-files",
            npm_cli_root,
            {
                "context": {**provenance_context, "mode": "split"},
                "directory": temporary,
                "packages": payload["packages"],
            },
        )
        return publish_missing(bundles)


def _parser():
    parser = argparse.ArgumentParser()
    parser.add_argument("directory", type=Path)
    parser.add_argument("version")
    parser.add_argument("--upload-missing", action="store_true")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--automatic-provenance", action="store_true")
    mode.add_argument("--split-provenance", action="store_true")
    parser.add_argument("--product-ref")
    parser.add_argument("--product-sha")
    parser.add_argument("--control-ref")
    parser.add_argument("--workflow-ref")
    parser.add_argument("--workflow-sha")
    parser.add_argument("--workflow-path", default=".github/workflows/release.yml")
    parser.add_argument("--event-name")
    parser.add_argument("--workflow-input-mode")
    parser.add_argument("--workflow-input-product-ref")
    parser.add_argument("--run-id")
    parser.add_argument("--run-attempt")
    parser.add_argument("--runner-environment")
    parser.add_argument("--server-url", default="https://github.com")
    parser.add_argument("--repository-id")
    parser.add_argument("--repository-owner-id")
    parser.add_argument("--npm-cli-root", type=Path)
    return parser


if __name__ == "__main__":
    args = _parser().parse_args()
    try:
        if args.upload_missing:
            provenance_mode = (
                "automatic"
                if args.automatic_provenance
                else "split"
                if args.split_provenance
                else None
            )
            context = {
                "repository": "datamitsu/datamitsu",
                "repositoryId": args.repository_id,
                "repositoryOwnerId": args.repository_owner_id,
                "serverUrl": args.server_url,
                "productRef": args.product_ref,
                "productSha": args.product_sha,
                "controlRef": args.control_ref,
                "workflowRef": args.workflow_ref,
                "workflowSha": args.workflow_sha,
                "workflowPath": args.workflow_path,
                "eventName": args.event_name,
                "workflowInputs": (
                    {
                        "mode": args.workflow_input_mode,
                        "product_ref": args.workflow_input_product_ref,
                    }
                    if args.event_name == "workflow_dispatch"
                    else None
                ),
                "runId": args.run_id,
                "runAttempt": args.run_attempt,
                "runnerEnvironment": args.runner_environment,
            }
            result = upload_missing(
                args.directory,
                args.version,
                provenance_mode=provenance_mode,
                provenance_context=context,
                npm_cli_root=args.npm_cli_root,
            )
        else:
            result = reconcile(args.directory, args.version)
        print(json.dumps(result))
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(str(error))
