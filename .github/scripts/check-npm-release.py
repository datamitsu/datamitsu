# cspell:ignore newurl
import argparse
import base64
import hashlib
import json
import re
import subprocess
import sys
import tempfile
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import quote
from urllib.request import HTTPRedirectHandler, build_opener

REGISTRY = "https://registry.npmjs.org"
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
    ] + ["datamitsu.tgz"]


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


def is_present(filename, version, integrity, fetch):
    package = package_for(filename)
    try:
        response = fetch(
            f"{REGISTRY}/{quote(package, safe='')}/{quote(version, safe='')}",
            timeout=30,
        )
    except HTTPError as error:
        if error.code == 404:
            return False
        raise
    with response:
        metadata = json.load(response)
    if metadata.get("name") != package or metadata.get("version") != version:
        raise ValueError(
            f"registry did not return exact coordinate {package}@{version}"
        )
    if metadata.get("dist", {}).get("integrity") != integrity:
        raise ValueError(f"published {package}@{version} differs from prepared bytes")
    return True


def reconcile_inventory(archives, version, fetch):
    result = {"present": [], "missing": []}
    for name, digest in archives.items():
        result[
            "present" if is_present(name, version, digest, fetch) else "missing"
        ].append(name)
    return result


def reconcile(directory, version, fetch=None):
    return reconcile_inventory(
        archive_inventory(Path(directory)),
        version,
        fetch or build_opener(RejectRedirect()).open,
    )


def confirm_channel(filename, version, channel, fetch):
    package = package_for(filename)
    if read_dist_tags(package, fetch).get(channel) != version:
        raise ValueError(f"npm {channel} tag for {package} does not point to {version}")


def upload_missing(
    directory, version, fetch=None, run=subprocess.run, *, provenance=False
):
    channel = channel_for_version(version)
    directory = Path(directory)
    fetch = fetch or build_opener(RejectRedirect()).open
    archives = archive_inventory(directory)
    before = reconcile_inventory(archives, version, fetch)
    for filename in before["present"]:
        confirm_channel(filename, version, channel, fetch)
    with tempfile.TemporaryDirectory() as cwd:
        for filename in before["missing"]:
            command = [
                "npm",
                "publish",
                str((directory / filename).resolve()),
                "--registry",
                REGISTRY,
                "--tag",
                channel,
                "--access",
                "public",
                "--ignore-scripts",
            ]
            command.append(
                "--provenance"
                if provenance and channel in {"latest", "next"}
                else "--provenance=false"
            )
            try:
                run(command, cwd=cwd, check=True)
            except subprocess.CalledProcessError:
                # The registry can accept a publish before the client loses its response.
                if not is_present(filename, version, archives[filename], fetch):
                    raise
            else:
                if not is_present(filename, version, archives[filename], fetch):
                    raise ValueError(
                        f"npm has not confirmed published archive {filename}"
                    )
            confirm_channel(filename, version, channel, fetch)
    for filename in archives:
        confirm_channel(filename, version, channel, fetch)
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
