import hashlib
import importlib.util
import io
import json
import ssl
import tempfile
import unittest
from email.message import Message
from http.client import IncompleteRead
from pathlib import Path
from unittest.mock import patch
from urllib.error import HTTPError, URLError

SCRIPT = Path(__file__).with_name("check-pypi-release.py")
spec = importlib.util.spec_from_file_location("check_pypi_release", SCRIPT)
if spec is None or spec.loader is None:
    raise ImportError(f"cannot load {SCRIPT}")
check = importlib.util.module_from_spec(spec)
spec.loader.exec_module(check)


class PyPIVisibilityTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.directory = Path(self.temp.name)
        self.wheels = {}
        for index in range(6):
            name = f"datamitsu-0.7.0-{index}.whl"
            content = f"wheel {index}".encode()
            (self.directory / name).write_bytes(content)
            self.wheels[name] = hashlib.sha256(content).hexdigest()

    def tearDown(self):
        self.temp.cleanup()

    def record(self, names=None, *, digest_overrides=None):
        names = self.wheels if names is None else names
        digest_overrides = digest_overrides or {}
        return {
            "info": {"name": "datamitsu", "version": "0.7.0"},
            "urls": [
                {
                    "filename": name,
                    "yanked": False,
                    "digests": {
                        "sha256": digest_overrides.get(name, self.wheels[name])
                    },
                }
                for name in names
            ],
        }

    def fetch_records(self, *records):
        calls = []

        def fetch(url, *, timeout):
            calls.append((url, timeout))
            return io.BytesIO(
                json.dumps(records[min(len(calls) - 1, len(records) - 1)]).encode()
            )

        return fetch, calls

    def test_waits_for_eventually_visible_wheels(self):
        first = self.record(list(self.wheels)[:-1])
        complete = self.record()
        fetch, calls = self.fetch_records(first, complete)
        with patch.object(check.time, "sleep") as sleep:
            check.wait_for_complete(self.directory, "0.7.0", fetch)
        self.assertEqual(len(calls), 2)
        sleep.assert_called_once_with(30)

    def test_complete_inventory_returns_without_waiting(self):
        fetch, calls = self.fetch_records(self.record())
        with patch.object(check.time, "sleep") as sleep:
            check.wait_for_complete(self.directory, "0.7.0", fetch)
        self.assertEqual(len(calls), 1)
        sleep.assert_not_called()

    def test_timeout_keeps_waiting_but_never_skips_the_digest_check(self):
        missing = self.record(list(self.wheels)[:-1])
        fetch, calls = self.fetch_records(missing)

        class Clock:
            now = 0

            def monotonic(self):
                return self.now

            def sleep(self, seconds):
                self.now += seconds

        clock = Clock()
        with (
            patch.object(check.time, "monotonic", side_effect=clock.monotonic),
            patch.object(check.time, "sleep", side_effect=clock.sleep),
            self.assertRaisesRegex(
                TimeoutError, "PyPI has not confirmed the complete approved wheel set"
            ),
        ):
            check.wait_for_complete(self.directory, "0.7.0", fetch, timeout=60)
        self.assertEqual(len(calls), 3)

    def test_conflicting_digest_fails_immediately(self):
        name = next(iter(self.wheels))
        record = self.record(digest_overrides={name: "0" * 64})
        fetch, calls = self.fetch_records(record)
        with (
            patch.object(check.time, "sleep") as sleep,
            self.assertRaisesRegex(ValueError, "conflicting PyPI artifact"),
        ):
            check.wait_for_complete(self.directory, "0.7.0", fetch)
        self.assertEqual(len(calls), 1)
        sleep.assert_not_called()

    def test_unexpected_release_fails_immediately(self):
        record = self.record()
        record["info"]["version"] = "0.7.1"
        fetch, calls = self.fetch_records(record)
        with self.assertRaisesRegex(ValueError, "different release"):
            check.wait_for_complete(self.directory, "0.7.0", fetch)
        self.assertEqual(len(calls), 1)

    def fetch_sequence(self, *outcomes):
        calls = []

        def fetch(url, *, timeout):
            calls.append(url)
            outcome = outcomes[min(len(calls), len(outcomes)) - 1]
            if isinstance(outcome, BaseException):
                raise outcome
            if isinstance(outcome, io.IOBase):
                return outcome
            if isinstance(outcome, bytes):
                return io.BytesIO(outcome)
            return io.BytesIO(json.dumps(outcome).encode())

        return fetch, calls

    def test_post_upload_retries_transient_read_back_errors(self):
        class Truncated(io.BytesIO):
            def read(self, *args):
                raise IncompleteRead(b"{", 100)

        fetch, calls = self.fetch_sequence(
            HTTPError("u", 429, "Too Many Requests", Message(), None),
            HTTPError("u", 503, "Service Unavailable", Message(), None),
            URLError(TimeoutError("timed out")),
            ConnectionResetError("reset"),
            Truncated(),
            b"{not json",
            self.record(),
        )
        with patch.object(check.time, "sleep") as sleep:
            check.wait_for_complete(self.directory, "0.7.0", fetch)
        self.assertEqual(len(calls), 7)
        self.assertEqual(sleep.call_count, 6)

    def test_post_upload_does_not_retry_permanent_errors(self):
        yanked = self.record()
        yanked["urls"][0]["yanked"] = True
        inventory = self.record()
        inventory["urls"] = {}
        for outcome in (
            HTTPError("u", 403, "Forbidden", Message(), None),
            URLError(ssl.SSLCertVerificationError("certificate verify failed")),
            ValueError("unexpected PyPI redirect"),
            inventory,
            yanked,
        ):
            with self.subTest(outcome=outcome):
                fetch, calls = self.fetch_sequence(outcome, self.record())
                with (
                    patch.object(check.time, "sleep") as sleep,
                    self.assertRaises((URLError, ValueError, TypeError)),
                ):
                    check.wait_for_complete(self.directory, "0.7.0", fetch)
                self.assertEqual(len(calls), 1)
                sleep.assert_not_called()

    def test_post_upload_reports_deadline_after_persistent_transient_errors(self):
        fetch, calls = self.fetch_sequence(
            HTTPError("u", 502, "Bad Gateway", Message(), None)
        )
        now = [0]
        with (
            patch.object(check.time, "monotonic", side_effect=lambda: now[-1]),
            patch.object(
                check.time, "sleep", side_effect=lambda s: now.append(now[-1] + s)
            ),
            self.assertRaisesRegex(
                check.DeadlineExceeded, "still failing at deadline: HTTP 502$"
            ),
        ):
            check.wait_for_complete(self.directory, "0.7.0", fetch, timeout=60)
        self.assertEqual(len(calls), 3)

    def test_pre_upload_reconcile_still_fails_closed_on_transient_errors(self):
        fetch, calls = self.fetch_sequence(
            HTTPError("u", 503, "Service Unavailable", Message(), None), self.record()
        )
        with self.assertRaises(HTTPError):
            check.reconcile(self.directory, "0.7.0", fetch)
        self.assertEqual(len(calls), 1)


if __name__ == "__main__":
    unittest.main()
