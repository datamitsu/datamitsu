import gzip
import hashlib
import io
import json
import os
import runpy
import subprocess
import sys
import tempfile
import unittest
from email.message import Message
from pathlib import Path
from unittest.mock import Mock, patch
from zipfile import ZipFile

SCRIPT = Path(__file__).with_name("publish-prepared-vsix.py")
VSIX = runpy.run_path(str(SCRIPT))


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


if __name__ == "__main__":
    unittest.main()
