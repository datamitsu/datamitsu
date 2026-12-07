#!/usr/bin/env python3
"""Publish an exact staged stable VSIX to Open VSX or VS Code Marketplace.

The staged archive is inspected but never installed or executed. Recovery
requires downloading the exact registry VSIX and matching its SHA-256.
"""

# cspell:ignore eclipsecontent extensionquery gallerycdn newurl openvsx readback vsassets vsextensions vspackage

import argparse
import gzip
import hashlib
import http.client
import io
import json
import os
import re
import shutil
import ssl
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import zipfile
import zlib
from pathlib import Path

STABLE = re.compile(r"(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\Z")
PUBLISHER = "datamitsu"
EXTENSION = "datamitsu-toolkit"
OPEN_VSX_API = "https://open-vsx.org/api"
OPEN_VSX_ORIGIN = "https://open-vsx.org"
MARKETPLACE = "https://marketplace.visualstudio.com/_apis/public/gallery"
MAX_RESPONSE_BYTES = 32 << 20
READBACK_SECONDS = 15 * 60
TRANSIENT_HTTP = frozenset({408, 425, 429, 500, 502, 503, 504})


class Transient(ValueError):
    """A read-only registry condition that may clear while a publication propagates."""


def require(ok, message):
    if not ok:
        raise ValueError(message)


def run(args, env):
    return subprocess.run(args, check=True, capture_output=True, text=True, env=env)


def allowed_url(source, destination, artifact):
    origin = urllib.parse.urlsplit(source)
    target = urllib.parse.urlsplit(destination)
    if (
        origin.scheme != "https"
        or target.scheme != "https"
        or target.username is not None
        or target.password is not None
        or target.port not in (443, None)
    ):
        return False
    if origin.hostname == "open-vsx.org":
        return target.hostname == origin.hostname or (
            artifact and target.hostname == "openvsx.eclipsecontent.org"
        )
    if origin.hostname == "marketplace.visualstudio.com":
        return target.hostname == origin.hostname or (
            artifact and (target.hostname or "").endswith(".gallerycdn.vsassets.io")
        )
    return False


def response_bytes(response):
    encoding = (
        ",".join(response.headers.get_all("Content-Encoding", [])).strip().lower()
    )
    require(
        encoding in ("", "identity", "gzip"), "unsupported registry content encoding"
    )
    wire = response.read(MAX_RESPONSE_BYTES + 1)
    require(len(wire) <= MAX_RESPONSE_BYTES, "registry response exceeds wire limit")
    if encoding != "gzip":
        return wire
    require(wire, "empty gzip response")
    try:
        with gzip.GzipFile(fileobj=io.BytesIO(wire)) as stream:
            content = stream.read(MAX_RESPONSE_BYTES + 1)
    except (OSError, EOFError, zlib.error) as error:
        raise ValueError("invalid gzip response") from error
    require(
        len(content) <= MAX_RESPONSE_BYTES,
        "decoded registry response exceeds verification limit",
    )
    return content


def fetch(url, *, headers=None, data=None, missing_ok=False, expected=None):
    artifact = expected is not None
    require(allowed_url(url, url, artifact), "unapproved registry URL")

    class RegistryRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, req, fp, code, msg, headers, newurl):
            require(
                allowed_url(url, newurl, artifact),
                "registry download redirected outside its approved origin",
            )
            return super().redirect_request(req, fp, code, msg, headers, newurl)

    request = urllib.request.Request(url, headers=headers or {}, data=data)
    opener = urllib.request.build_opener(RegistryRedirect())
    try:
        with opener.open(request, timeout=30) as response:
            require(
                allowed_url(url, response.geturl(), artifact),
                "unapproved registry response URL",
            )
            content = response_bytes(response)
            if expected is not None:
                require(
                    hashlib.sha256(content).hexdigest() == expected,
                    "registry VSIX does not match the prepared SHA-256",
                )
            return content
    except urllib.error.HTTPError as error:
        error.close()  # drop the error body; it is never retained or reported
        if missing_ok and error.code == 404:
            return None
        failure = Transient if error.code in TRANSIENT_HTTP else ValueError
        raise failure(f"registry request returned HTTP {error.code}") from None
    except urllib.error.URLError as error:
        reason = error.reason
        if isinstance(reason, OSError) and not isinstance(reason, ssl.SSLError):
            raise Transient(
                f"registry request failed: {type(reason).__name__}"
            ) from None
        raise ValueError(f"registry request failed: {type(reason).__name__}") from None
    except ssl.SSLError as error:
        raise ValueError(f"registry TLS failure: {type(error).__name__}") from None
    except (TimeoutError, ConnectionError, http.client.HTTPException) as error:
        raise Transient(f"registry read failed: {type(error).__name__}") from None


def get_json(url, *, headers=None, data=None, missing_ok=False):
    content = fetch(url, headers=headers, data=data, missing_ok=missing_ok)
    if content is None:
        return None
    try:
        return json.loads(content)
    except json.JSONDecodeError as error:
        raise ValueError(f"registry returned invalid JSON: {error}") from error


def digest_file(path):
    with Path(path).open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()


def inspect(path, version, max_bytes=None):
    path = Path(path)
    require(
        path.is_file() and path.stat().st_size > 0, f"missing or empty VSIX: {path}"
    )
    require(
        max_bytes is None or path.stat().st_size <= max_bytes,
        f"VSIX exceeds the {max_bytes}-byte registry readback limit",
    )
    try:
        with zipfile.ZipFile(path) as archive:
            require(archive.testzip() is None, "VSIX contains a corrupt ZIP member")
            require(
                archive.namelist().count("extension/package.json") == 1,
                "VSIX must contain exactly one extension/package.json",
            )
            package = json.loads(archive.read("extension/package.json"))
    except (OSError, zipfile.BadZipFile, json.JSONDecodeError) as error:
        raise ValueError(f"cannot inspect staged VSIX: {error}") from error
    require(
        package.get("publisher") == PUBLISHER and package.get("name") == EXTENSION,
        "VSIX identity does not match editors/vscode/package.json",
    )
    require(
        package.get("version") == version,
        f"VSIX manifest version {package.get('version')!r} does not match approved stable version {version}",
    )
    return digest_file(path)


def open_vsx_bytes(version, expected):
    record = get_json(
        f"{OPEN_VSX_API}/{PUBLISHER}/{EXTENSION}/{version}", missing_ok=True
    )
    if record is None:
        return None
    require(
        isinstance(record, dict) and isinstance(record.get("files"), dict),
        "Open VSX returned invalid version metadata",
    )
    url = record["files"].get("download")
    require(
        isinstance(url, str) and url.startswith(OPEN_VSX_ORIGIN + "/"),
        "Open VSX did not provide a fixed-origin exact VSIX URL",
    )
    content = fetch(url, missing_ok=True, expected=expected)
    if content is None:
        raise Transient(
            "Open VSX version exists but its exact VSIX download returned 404"
        )
    return content


def marketplace_bytes(version, expected):
    payload = json.dumps(
        {
            "filters": [
                {
                    "criteria": [
                        {"filterType": 7, "value": f"{PUBLISHER}.{EXTENSION}"}
                    ],
                    "pageNumber": 1,
                    "pageSize": 1,
                    "sortBy": 0,
                    "sortOrder": 0,
                }
            ],
            "assetTypes": [],
            "flags": 1,
        }
    ).encode()
    body = get_json(
        f"{MARKETPLACE}/extensionquery",
        headers={
            "Content-Type": "application/json",
            "Accept": "application/json;api-version=7.2-preview.1",
        },
        data=payload,
    )
    require(
        isinstance(body, dict)
        and isinstance(body.get("results"), list)
        and body["results"],
        "Marketplace returned an invalid query response",
    )
    entries = body["results"][0].get("extensions")
    require(isinstance(entries, list), "Marketplace returned no extension inventory")
    matches = [
        item
        for item in entries
        if item.get("publisher", {}).get("publisherName", "").lower() == PUBLISHER
        and item.get("extensionName", "").lower() == EXTENSION
    ]
    require(len(matches) <= 1, "Marketplace returned ambiguous extension records")
    if not matches:
        return None
    inventory = matches[0].get("versions")
    require(
        isinstance(inventory, list) and inventory,
        "Marketplace returned incomplete version metadata",
    )
    versions = [item for item in inventory if item.get("version") == version]
    require(len(versions) <= 1, "Marketplace returned duplicate versions")
    if not versions:
        return None
    content = fetch(
        f"{MARKETPLACE}/publishers/{PUBLISHER}/vsextensions/{EXTENSION}/{version}/vspackage",
        headers={"Accept": "application/octet-stream"},
        missing_ok=True,
        expected=expected,
    )
    if content is None:
        raise Transient(
            "Marketplace version exists but its exact VSIX download returned 404"
        )
    return content


def current_bytes(registry, version, expected):
    if not re.fullmatch(r"[0-9a-f]{64}", expected):
        raise ValueError("missing approved VSIX SHA-256")
    return (
        open_vsx_bytes(version, expected)
        if registry == "open-vsx"
        else marketplace_bytes(version, expected)
    )


def assert_equal(registry, content, expected):
    if content is None:
        raise Transient(f"{registry} version is not visible")
    actual = hashlib.sha256(content).hexdigest()
    require(
        actual == expected,
        f"{registry} VSIX bytes differ: staged sha256:{expected}, downloaded sha256:{actual}",
    )


def readback(registry, version, expected):
    """Read-only wait for exact bytes; only absence and transient reads retry."""
    deadline = time.monotonic() + READBACK_SECONDS
    delay = 1
    while True:
        try:
            assert_equal(registry, current_bytes(registry, version, expected), expected)
            return
        except Transient as error:
            last_error = str(error)
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise ValueError(
                f"{registry} readback failed after {READBACK_SECONDS}s bounded wait: {last_error}"
            )
        time.sleep(min(delay, remaining))
        delay = min(delay * 2, 30)


def publish(registry, path, version, run=run):
    require(
        bool(STABLE.fullmatch(version)),
        "approved store version must be stable x.y.z SemVer",
    )
    require(registry in ("open-vsx", "marketplace"), "unsupported registry")
    expected = inspect(path, version, MAX_RESPONSE_BYTES)
    current = current_bytes(registry, version, expected)
    if current is not None:
        assert_equal(registry, current, expected)
        return f"{registry} {PUBLISHER}.{EXTENSION}@{version}: existing VSIX matches sha256:{expected}"

    env = os.environ.copy()
    if registry == "open-vsx":
        executable = shutil.which("ovsx")
        require(
            executable,
            "ovsx must be installed by trusted lockfile-backed setup and available on PATH",
        )
        # ovsx gives an ambient PAT precedence even when trusted publishing is required.
        env = {key: value for key, value in env.items() if not key.startswith("OVSX_")}
        require(
            env.get("ACTIONS_ID_TOKEN_REQUEST_URL")
            and env.get("ACTIONS_ID_TOKEN_REQUEST_TOKEN"),
            "Open VSX publication requires GitHub Actions OIDC (id-token: write)",
        )
        command = [
            executable,
            "--registryUrl",
            OPEN_VSX_ORIGIN,
            "publish",
            "--trusted-publishing",
            str(Path(path).resolve()),
        ]
    else:
        executable = shutil.which("vsce")
        require(
            executable,
            "vsce must be installed by trusted lockfile-backed setup and available on PATH",
        )
        # The caller must establish the Azure CLI OIDC session consumed by vsce.
        command = [
            executable,
            "publish",
            "--packagePath",
            str(Path(path).resolve()),
            "--azure-credential",
        ]
    try:
        run(command, env)  # submitted exactly once; never retried
    except subprocess.CalledProcessError as error:
        # Ambiguous outcome: the upload may have landed. Reconcile read-only, never
        # resubmit, and omit captured CLI output, which may echo credentials.
        print(
            f"{registry} publisher exited with status {error.returncode}; "
            "checking the stored VSIX without resubmitting",
            file=sys.stderr,
        )
        try:
            readback(registry, version, expected)
        except ValueError as failure:
            raise ValueError(
                f"{registry} upload exited with status {error.returncode}; reconciliation failed: {failure}"
            ) from None
        return f"{registry} {PUBLISHER}.{EXTENSION}@{version}: upload exited with status {error.returncode}, but downloaded VSIX equals sha256:{expected}"
    readback(registry, version, expected)
    return f"{registry} {PUBLISHER}.{EXTENSION}@{version}: published and downloaded equal sha256:{expected}"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("operation", choices=("check", "open-vsx", "marketplace"))
    parser.add_argument("path", type=Path, help="exact staged VSIX; no repackaging")
    parser.add_argument("version", help="approved release version without leading v")
    args = parser.parse_args()
    if args.operation == "check":
        version, sep, rc = args.version.partition("-rc.")
        require(
            STABLE.fullmatch(version)
            and (not sep or re.fullmatch(r"0|[1-9][0-9]*", rc)),
            "invalid stable or RC version",
        )
        print(inspect(args.path, version, None if sep else MAX_RESPONSE_BYTES))
    else:
        print(publish(args.operation, args.path, args.version))


if __name__ == "__main__":
    try:
        main()
    except (ValueError, subprocess.CalledProcessError, OSError) as error:
        print(f"VSIX publication failed: {error}", file=sys.stderr)
        sys.exit(1)
