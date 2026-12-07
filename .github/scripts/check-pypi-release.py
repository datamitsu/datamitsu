import hashlib
import json
import re
import sys
import time
from http.client import IncompleteRead
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.request import HTTPRedirectHandler, build_opener

# cspell:ignore newurl


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise ValueError("unexpected PyPI redirect")


def reconcile(directory, version, fetch):
    wheels = {}
    for path in directory.glob("*.whl"):
        with path.open("rb") as file:
            wheels[path.name] = hashlib.file_digest(file, "sha256").hexdigest()
    if len(wheels) != 6:
        raise ValueError("expected six validated wheels")
    try:
        response = fetch(f"https://pypi.org/pypi/datamitsu/{version}/json", timeout=20)
    except HTTPError as error:
        if error.code == 404:
            return sorted(wheels)
        raise
    with response:
        record = json.load(response)
    if record["info"]["name"] != "datamitsu" or record["info"]["version"] != version:
        raise ValueError("PyPI returned a different release")
    if not isinstance(record.get("urls"), list):
        raise TypeError("invalid PyPI artifact inventory")
    seen = set()
    for asset in record["urls"]:
        name = asset["filename"]
        if (
            name in seen
            or name not in wheels
            or asset.get("yanked") is not False
            or asset["digests"]["sha256"] != wheels[name]
        ):
            raise ValueError(f"conflicting PyPI artifact: {name!r}")
        seen.add(name)
    return sorted(wheels.keys() - seen)


class DeadlineExceeded(TimeoutError):
    pass


def transient(error):
    if isinstance(error, HTTPError):
        return error.code == 429 or 500 <= error.code <= 599
    if isinstance(error, URLError):
        error = error.reason
    return isinstance(
        error,
        (
            TimeoutError,
            ConnectionResetError,
            IncompleteRead,
            json.JSONDecodeError,
            UnicodeDecodeError,
        ),
    )


def describe(error):
    if isinstance(error, HTTPError):
        return f"HTTP {error.code}"
    if isinstance(error, URLError) and isinstance(error.reason, BaseException):
        error = error.reason
    return type(error).__name__


def wait_for_complete(directory, version, fetch, *, timeout=3600, interval=30):
    deadline = time.monotonic() + timeout
    while True:
        try:
            missing = reconcile(directory, version, fetch)
        except Exception as error:
            if not transient(error):
                raise
            failure = f"PyPI read-back still failing at deadline: {describe(error)}"
        else:
            if not missing:
                return
            failure = "PyPI has not confirmed the complete approved wheel set"
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise DeadlineExceeded(failure)
        time.sleep(min(interval, remaining))


if __name__ == "__main__":
    directory, version = Path(sys.argv[1]), sys.argv[2].replace("-rc.", "rc", 1)
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:rc[0-9]+)?", version):
        sys.exit("invalid tagged PyPI version")
    fetch = build_opener(NoRedirect()).open
    if sys.argv[3:] == ["--require-complete"]:
        try:
            wait_for_complete(directory, version, fetch)
        except DeadlineExceeded as error:
            sys.exit(str(error))
    elif not sys.argv[3:]:
        for name in reconcile(directory, version, fetch):
            print(name)
    else:
        sys.exit("expected no option or --require-complete")
