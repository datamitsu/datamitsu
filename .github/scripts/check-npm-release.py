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
TAGGED_VERSION = re.compile(
    r"(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-rc\.(?:0|[1-9][0-9]*))?"
)


class RejectRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise ValueError("unexpected redirect from npm registry")


def archive_names():
    return [
        f"datamitsu-{platform}-{arch}.tgz"
        for platform in ("darwin", "freebsd", "linux", "win32")
        for arch in ("arm64", "x64")
    ] + ["datamitsu.tgz"]


def reconcile(directory, version, fetch=None):
    fetch = fetch or build_opener(RejectRedirect()).open
    directory = Path(directory)
    names = archive_names()
    if {path.name for path in directory.glob("*.tgz")} != set(names):
        raise ValueError("unexpected npm archive inventory")
    result = {"present": [], "missing": []}
    for archive in (directory / name for name in names):
        package = f"@datamitsu/{archive.stem}"
        with archive.open("rb") as file:
            integrity = "sha512-" + base64.b64encode(
                hashlib.file_digest(file, "sha512").digest()
            ).decode("ascii")
        try:
            response = fetch(
                f"{REGISTRY}/{quote(package, safe='')}/{quote(version, safe='')}",
                timeout=30,
            )
        except HTTPError as error:
            if error.code != 404:
                raise
            result["missing"].append(archive.name)
            continue
        with response:
            metadata = json.load(response)
        if metadata.get("name") != package or metadata.get("version") != version:
            raise ValueError(
                f"registry did not return exact coordinate {package}@{version}"
            )
        if metadata.get("dist", {}).get("integrity") != integrity:
            raise ValueError(
                f"published {package}@{version} differs from prepared bytes"
            )
        result["present"].append(archive.name)
    return result


def upload_missing(
    directory, version, fetch=None, run=subprocess.run, *, provenance=False
):
    unstable = re.fullmatch(
        r"0\.0\.0-(?:unstable\.(?:([1-9][0-9]{11})\.)?|preview\.([1-9][0-9]{11})\.)"
        r"([1-9][0-9]*)\.([1-9][0-9]*)",
        version,
    )
    tagged = TAGGED_VERSION.fullmatch(version)
    if unstable is None and tagged is None:
        raise ValueError("invalid approved npm version")
    before = reconcile(directory, version, fetch)
    tag = "staged-" + re.sub(r"[^A-Za-z0-9._-]", "-", version)
    with tempfile.TemporaryDirectory() as cwd:
        for filename in before["missing"]:
            command = [
                "npm",
                "publish",
                str((Path(directory) / filename).resolve()),
                "--registry",
                REGISTRY,
                "--tag",
                tag,
                "--access",
                "public",
                "--ignore-scripts",
            ]
            command.append(
                "--provenance" if provenance and tagged else "--provenance=false"
            )
            try:
                run(command, cwd=cwd, check=True)
            except subprocess.CalledProcessError:
                observed = reconcile(directory, version, fetch)
                if filename not in observed["present"]:
                    raise
    after = reconcile(directory, version, fetch)
    if after["missing"]:
        raise ValueError(
            f"npm has not confirmed all prepared archives: {', '.join(after['missing'])}"
        )
    return {
        "reused": before["present"],
        "uploaded": before["missing"],
        "verified": after["present"],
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
