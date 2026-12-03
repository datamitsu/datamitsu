# cspell:ignore newurl
import argparse
import base64
import hashlib
import json
import re
import subprocess
import sys
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor, as_completed
from http.client import IncompleteRead
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.parse import quote
from urllib.request import HTTPRedirectHandler, build_opener

REGISTRY = "https://registry.npmjs.org"
WRAPPER_ARCHIVE = "datamitsu.tgz"
PACKAGE_WAIT = 60 * 60
JOB_BUDGET = 5 * 60 * 60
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


def upload_missing(
    directory, version, fetch=None, run=subprocess.run, *, provenance=False
):
    channel = channel_for_version(version)
    directory = Path(directory)
    supplied_fetch = fetch
    fetch = fetch or build_opener(RejectRedirect()).open
    archives = archive_inventory(directory)
    job_deadline = time.monotonic() + JOB_BUDGET
    before = reconcile_inventory(archives, version, fetch)
    platform_archives = {
        name: digest for name, digest in archives.items() if name != WRAPPER_ARCHIVE
    }

    def confirm(filename, package_fetch):
        wait_visible(
            directory / filename,
            version,
            channel,
            archives[filename],
            package_fetch,
            min(job_deadline, time.monotonic() + PACKAGE_WAIT),
        )

    for filename in before["present"]:
        confirm(filename, fetch)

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
            "--provenance"
            if provenance and channel in {"latest", "next"}
            else "--provenance=false",
        ]
        print(
            f"Submitting {package_for(filename)}@{version} once",
            file=sys.stderr,
            flush=True,
        )
        with tempfile.TemporaryDirectory() as cwd:
            try:
                run(command, cwd=cwd, check=True)
            except subprocess.CalledProcessError as error:
                # The registry can accept a publish before the client loses its response.
                print(
                    f"npm publish exited {error.returncode}; checking the registry without resubmitting",
                    file=sys.stderr,
                    flush=True,
                )
        confirm(filename, package_fetch)

    failures = []
    platform_missing = [name for name in before["missing"] if name in platform_archives]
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
            lambda get, pkg=package: read_dist_tags(pkg, get).get(channel) == version,
            fetch,
            min(job_deadline, time.monotonic() + PACKAGE_WAIT),
        )
    return {
        "channel": channel,
        "reused": before["present"],
        "uploaded": before["missing"],
        "verified": list(archives),
    }


def _parser():
    parser = argparse.ArgumentParser()
    parser.add_argument("directory", type=Path)
    parser.add_argument("version")
    parser.add_argument("--upload-missing", action="store_true")
    parser.add_argument("--trusted-tag-workflow", action="store_true")
    return parser


if __name__ == "__main__":
    args = _parser().parse_args()
    try:
        result = (
            upload_missing(
                args.directory, args.version, provenance=args.trusted_tag_workflow
            )
            if args.upload_missing
            else reconcile(args.directory, args.version)
        )
        print(json.dumps(result))
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
