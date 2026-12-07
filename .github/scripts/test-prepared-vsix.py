import gzip
import hashlib
import http.client
import io
import json
import os
import runpy
import ssl
import subprocess
import sys
import tempfile
import unittest
import urllib.error
from email.message import Message
from pathlib import Path
from unittest.mock import Mock, patch
from zipfile import ZipFile

# cspell:ignore readback

SCRIPT = Path(__file__).with_name("publish-prepared-vsix.py")
VSIX = runpy.run_path(str(SCRIPT))
Transient = VSIX["Transient"]
RAW = b"fixture"
DIGEST = hashlib.sha256(RAW).hexdigest()


class Clock:
    def __init__(self):
        self.now = 0.0
        self.sleeps = []

    def sleep(self, seconds):
        self.sleeps.append(seconds)
        self.now += seconds


class Download(io.BytesIO):
    def __init__(self, content, encoding=None):
        super().__init__(content)
        self.headers = Message()
        if encoding:
            self.headers["Content-Encoding"] = encoding

    def geturl(self):
        return "https://openvsx.eclipsecontent.org/extension.vsix"


class ExtensionTests(unittest.TestCase):
    def test_open_vsx_content_host_only_for_verified_downloads(self):
        url = "https://open-vsx.org/api/extension/file/tool.vsix"
        raw = b"extension fixture"
        digest = hashlib.sha256(raw).hexdigest()
        for source, expected, accepted in (
            (url, digest, True),
            (url, None, False),
            (url, "0" * 64, False),
            ("https://marketplace.visualstudio.com/asset", digest, False),
        ):
            with (
                self.subTest(source=source, expected=expected),
                patch("urllib.request.build_opener") as opener,
            ):
                opener.return_value.open.return_value = Download(raw)
                if accepted:
                    self.assertEqual(VSIX["fetch"](source, expected=expected), raw)
                else:
                    with self.assertRaises(ValueError):
                        VSIX["fetch"](source, expected=expected)

    def test_digest_covers_decoded_vsix_and_both_limits_apply(self):
        content = b"V" * 128
        encoded = gzip.compress(content)
        for wire, coding, digest, valid in (
            (encoded, "gzip", hashlib.sha256(content).hexdigest(), True),
            (encoded, "gzip", hashlib.sha256(encoded).hexdigest(), False),
            (gzip.compress(content + b"!"), "gzip", None, False),
            (content + b"!", "identity", None, False),
            (encoded[:-1], "gzip", None, False),
            (encoded, "br", None, False),
        ):
            with (
                self.subTest(coding=coding, length=len(wire), valid=valid),
                patch.dict(VSIX["fetch"].__globals__, MAX_RESPONSE_BYTES=128),
                patch("urllib.request.build_opener") as opener,
            ):
                response = Download(wire, coding)
                url = "https://marketplace.visualstudio.com/asset"
                opener.return_value.open.return_value = response
                with patch.object(response, "geturl", return_value=url):
                    if valid:
                        self.assertEqual(VSIX["fetch"](url, expected=digest), content)
                    else:
                        with self.assertRaises(ValueError):
                            VSIX["fetch"](url, expected=digest)

    def test_open_vsx_upload_requires_github_oidc_without_pat_fallback(self):
        publish = VSIX["publish"]
        path = Path("datamitsu-1.2.3.vsix").resolve()
        context = {
            "OVSX_PAT": "unused-fixture",
            "OVSX_REGISTRY_URL": "https://example.invalid",
            "ACTIONS_ID_TOKEN_REQUEST_URL": "https://example.invalid/fixture",
        }
        upload = Mock()
        digest = hashlib.sha256(b"fixture").hexdigest()
        current = Mock(side_effect=[None, None, b"fixture"])
        with (
            patch.dict(os.environ, context, clear=True),
            patch.dict(
                publish.__globals__,
                inspect=lambda *_: digest,
                current_bytes=current,
            ),
            patch("shutil.which", return_value="ovsx"),
        ):
            with self.assertRaisesRegex(ValueError, "requires GitHub Actions OIDC"):
                publish("open-vsx", path, "1.2.3", run=upload)
            upload.assert_not_called()
            os.environ["ACTIONS_ID_TOKEN_REQUEST_TOKEN"] = "runtime-fixture"
            publish("open-vsx", path, "1.2.3", run=upload)
        args, env = upload.call_args.args
        self.assertEqual(
            args,
            [
                "ovsx",
                "--registryUrl",
                "https://open-vsx.org",
                "publish",
                "--trusted-publishing",
                str(path),
            ],
        )
        self.assertNotIn("OVSX_PAT", env)
        self.assertNotIn("OVSX_REGISTRY_URL", env)
        self.assertEqual(env["ACTIONS_ID_TOKEN_REQUEST_TOKEN"], "runtime-fixture")
        current.assert_called_with("open-vsx", "1.2.3", digest)

    def test_stable_admission_rejects_an_oversized_valid_vsix(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "large.vsix"
            with ZipFile(path, "w") as archive:
                archive.writestr(
                    "extension/package.json",
                    json.dumps(
                        {
                            "publisher": "datamitsu",
                            "name": "datamitsu-toolkit",
                            "version": "1.2.3",
                        }
                    ),
                )
                archive.writestr("extension/payload", b"x" * VSIX["MAX_RESPONSE_BYTES"])
            result = subprocess.run(
                [sys.executable, "-I", str(SCRIPT), "check", str(path), "1.2.3"],
                capture_output=True,
                check=False,
            )
            self.assertNotEqual(result.returncode, 0)
            self.assertIn(b"registry readback limit", result.stderr)

    def test_check_tagged_extension_before_publication(self):
        with tempfile.TemporaryDirectory() as directory:
            for version, package_version, name, accepted in (
                ("1.2.3", "1.2.3", "datamitsu-toolkit", True),
                ("1.2.3-rc.2", "1.2.3", "datamitsu-toolkit", True),
                ("1.2.3-rc.2", "1.2.2", "datamitsu-toolkit", False),
                ("1.2.3", "1.2.3", "other", False),
            ):
                with self.subTest(
                    version=version, package_version=package_version, name=name
                ):
                    path = Path(directory) / f"datamitsu-{version}.vsix"
                    with ZipFile(path, "w") as archive:
                        archive.writestr(
                            "extension/package.json",
                            json.dumps(
                                {
                                    "publisher": "datamitsu",
                                    "name": name,
                                    "version": package_version,
                                }
                            ),
                        )
                    result = subprocess.run(
                        [
                            sys.executable,
                            "-I",
                            str(SCRIPT),
                            "check",
                            str(path),
                            version,
                        ],
                        capture_output=True,
                        check=False,
                    )
                    self.assertEqual(result.returncode == 0, accepted, result.stderr)
                    if accepted:
                        self.assertEqual(
                            result.stdout.decode().strip(),
                            hashlib.sha256(path.read_bytes()).hexdigest(),
                        )

    def registry(self, outcomes, upload=None):
        clock, current = Clock(), Mock(side_effect=outcomes)
        with (
            patch.dict(
                VSIX["publish"].__globals__,
                current_bytes=current,
                inspect=lambda *_: DIGEST,
            ),
            patch("time.monotonic", lambda: clock.now),
            patch("time.sleep", clock.sleep),
            patch("shutil.which", return_value="vsce"),
        ):
            try:
                result = (
                    VSIX["readback"]("marketplace", "1.2.3", DIGEST)
                    if upload is None
                    else VSIX["publish"](
                        "marketplace", Path("t.vsix"), "1.2.3", run=upload
                    )
                )
            except ValueError as error:
                result = error
        return result, current, clock

    def test_readback_waits_monotonically_for_absence_and_transient_reads(self):
        result, current, clock = self.registry(
            [None, Transient("HTTP 503"), Transient("listed download 404"), RAW]
        )
        self.assertIsNone(result)
        self.assertEqual((current.call_count, clock.sleeps), (4, [1, 2, 4]))
        result, current, clock = self.registry(lambda *_: None)
        self.assertRegex(str(result), "not visible")
        self.assertEqual(sum(clock.sleeps), VSIX["READBACK_SECONDS"])
        self.assertLessEqual(max(clock.sleeps), 30)

    def test_readback_fails_closed_without_retrying_conflicts(self):
        for failure in (
            ValueError("registry VSIX does not match the prepared SHA-256"),
            ValueError("registry request returned HTTP 403"),
            ValueError("registry download redirected outside its approved origin"),
        ):
            result, current, clock = self.registry([failure, RAW])
            self.assertIs(result, failure)
            self.assertEqual((current.call_count, clock.sleeps), (1, []))

    def test_fetch_classifies_failures_without_error_body(self):
        url = "https://open-vsx.org/api/datamitsu/datamitsu-toolkit/1.2.3"
        body = io.BytesIO(b"secret-token-body")
        for failure, transient in (
            (urllib.error.HTTPError(url, 503, "busy", Message(), None), True),
            (urllib.error.URLError(ConnectionResetError()), True),
            (TimeoutError(), True),
            (http.client.BadStatusLine("private body"), True),
            (ssl.SSLError("private TLS diagnostic"), False),
            (urllib.error.HTTPError(url, 403, "denied", Message(), body), False),
            (urllib.error.HTTPError(url, 404, "missing", Message(), None), False),
            (urllib.error.URLError(ssl.SSLCertVerificationError("bad")), False),
        ):
            with (
                self.subTest(failure=failure),
                patch("urllib.request.build_opener") as opener,
            ):
                opener.return_value.open.side_effect = failure
                with self.assertRaises(ValueError) as caught:
                    VSIX["fetch"](url)
                self.assertEqual(isinstance(caught.exception, Transient), transient)
                self.assertIsNone(caught.exception.__cause__)
                self.assertNotIn("secret", str(caught.exception))
        self.assertTrue(body.closed)

    def test_listed_download_404_is_retryable_but_mismatch_is_not(self):
        listed = {
            "open-vsx": {
                "files": {
                    "download": "https://open-vsx.org/api/datamitsu/datamitsu-toolkit/1.2.3/file/t.vsix"
                }
            },
            "marketplace": {
                "results": [
                    {
                        "extensions": [
                            {
                                "publisher": {"publisherName": "datamitsu"},
                                "extensionName": "datamitsu-toolkit",
                                "versions": [{"version": "1.2.3"}],
                            }
                        ]
                    }
                ]
            },
        }
        for store, record in listed.items():
            mismatch = Download(b"other bytes")
            if store == "marketplace":
                mismatch.geturl = lambda: "https://x.gallerycdn.vsassets.io/t.vsix"
            missing = urllib.error.HTTPError(
                "https://open-vsx.org/x", 404, "missing", Message(), None
            )
            for response, transient in ((missing, True), (mismatch, False)):
                with (
                    self.subTest(store=store, transient=transient),
                    patch.dict(
                        VSIX["current_bytes"].__globals__,
                        get_json=Mock(return_value=record),
                    ),
                    patch("urllib.request.build_opener") as opener,
                ):
                    if transient:
                        opener.return_value.open.side_effect = response
                    else:
                        opener.return_value.open.return_value = response
                    with self.assertRaisesRegex(
                        ValueError, "returned 404" if transient else "does not match"
                    ) as caught:
                        VSIX["current_bytes"](store, "1.2.3", DIGEST)
                    self.assertEqual(isinstance(caught.exception, Transient), transient)

    def test_failed_upload_reconciles_read_only_and_never_resubmits(self):
        for outcomes, landed in (([None, None, RAW], True), (lambda *_: None, False)):
            with self.subTest(landed=landed):
                upload = Mock(
                    side_effect=subprocess.CalledProcessError(
                        1, ["vsce"], stderr="token-fixture"
                    )
                )
                result, current, _ = self.registry(outcomes, upload)
                upload.assert_called_once()
                if landed:
                    self.assertRegex(result, "status 1, but downloaded VSIX equals")
                    self.assertEqual(current.call_count, 3)
                else:
                    self.assertIsInstance(result, ValueError)
                    self.assertRegex(
                        str(result), "status 1; reconciliation failed: .*not visible"
                    )
                    self.assertNotIn("token-fixture", str(result))
                    self.assertIsNone(result.__cause__)
        with self.assertRaises(OSError):
            self.registry([None], Mock(side_effect=OSError("exec failed")))

    def test_vsix_size_checked_against_read_limit_before_any_submission(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "datamitsu-1.2.3.vsix"
            with ZipFile(path, "w") as archive:
                archive.writestr(
                    "extension/package.json",
                    json.dumps(
                        {
                            "publisher": "datamitsu",
                            "name": "datamitsu-toolkit",
                            "version": "1.2.3",
                        }
                    ),
                )
            size = path.stat().st_size
            self.assertRegex(VSIX["inspect"](path, "1.2.3", size), "^[0-9a-f]{64}$")
            upload, current = Mock(), Mock()
            with (
                patch.dict(
                    VSIX["publish"].__globals__,
                    MAX_RESPONSE_BYTES=size - 1,
                    current_bytes=current,
                ),
                self.assertRaisesRegex(ValueError, "readback limit"),
            ):
                VSIX["publish"]("marketplace", path, "1.2.3", run=upload)
            upload.assert_not_called()
            current.assert_not_called()


if __name__ == "__main__":
    unittest.main()
