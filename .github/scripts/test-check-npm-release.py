import base64
import hashlib
import io
import json
import runpy
import tempfile
import unittest
from email.message import Message
from pathlib import Path
from urllib.error import HTTPError

PUBLISH = runpy.run_path(str(Path(__file__).with_name("check-npm-release.py")))


class NpmPublishTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        for filename in PUBLISH["archive_names"]():
            (self.directory / filename).write_bytes(filename.encode())
        self.version = "0.0.0-preview.202612021234.12.1"

    def fetcher(self, published=None, tags=None):
        published = set() if published is None else published
        tags = {} if tags is None else tags

        def fetch(url, **_kwargs):
            from urllib.parse import unquote

            if "/-/package/" in url:
                package = unquote(
                    url.split("/-/package/", 1)[1].rsplit("/dist-tags", 1)[0]
                )
                return io.BytesIO(json.dumps(tags.get(package, {})).encode())
            package, version = url.rsplit("/", 2)[-2:]
            package = unquote(package)
            filename = package.split("/")[-1] + ".tgz"
            if filename not in published:
                raise HTTPError(url, 404, "missing", Message(), io.BytesIO())
            integrity = (
                "sha512-"
                + base64.b64encode(
                    hashlib.sha512((self.directory / filename).read_bytes()).digest()
                ).decode()
            )
            return io.BytesIO(
                json.dumps(
                    {
                        "name": package,
                        "version": version,
                        "dist": {"integrity": integrity},
                    }
                ).encode()
            )

        return fetch, tags

    def test_channel_for_version(self):
        cases = {
            "1.2.3": "latest",
            "1.2.3-rc.2": "next",
            "1.2.3-rc.0": "next",
            "0.0.0-unstable.202612011200.123.1": "unstable",
            self.version: "preview",
        }
        for version, channel in cases.items():
            self.assertEqual(PUBLISH["channel_for_version"](version), channel)
        for version in (
            "1.2.3-beta.1",
            "0.0.0-preview.1",
            "0.0.0-unstable.12",
            "01.2.3",
            "1.2.3-rc.01",
        ):
            with self.subTest(version=version), self.assertRaises(ValueError):
                PUBLISH["channel_for_version"](version)

    def test_existing_channel_advances_with_the_wrapper_last(self):
        published, commands, tags = set(), [], {}
        for filename in PUBLISH["archive_names"]():
            tags[f"@datamitsu/{Path(filename).stem}"] = {
                "preview": "0.0.0-preview.202612011234.11.1"
            }
        fetch, _ = self.fetcher(published, tags)

        def run(argv, **_kwargs):
            commands.append(argv)
            filename = Path(argv[2]).name
            published.add(filename)
            tags[f"@datamitsu/{Path(filename).stem}"] = {"preview": self.version}

        result = PUBLISH["upload_missing"](self.directory, self.version, fetch, run)
        self.assertEqual(
            [Path(argv[2]).name for argv in commands], PUBLISH["archive_names"]()
        )
        self.assertEqual(Path(commands[-1][2]).name, "datamitsu.tgz")
        self.assertEqual(result["verified"], PUBLISH["archive_names"]())
        for argv in commands:
            self.assertEqual(argv[argv.index("--tag") + 1], "preview")
            self.assertIn("--provenance=false", argv)

    def test_unconfirmed_platform_stops_before_launcher(self):
        published, commands, tags = set(), [], {}
        fetch, _ = self.fetcher(published, tags)

        def run(argv, **_kwargs):
            commands.append(argv)
            filename = Path(argv[2]).name
            if filename == PUBLISH["archive_names"]()[0]:
                return
            published.add(filename)
            tags[f"@datamitsu/{Path(filename).stem}"] = {"preview": self.version}

        with self.assertRaisesRegex(ValueError, "not confirmed"):
            PUBLISH["upload_missing"](self.directory, self.version, fetch, run)
        self.assertEqual(len(commands), 1)

    def test_platform_bytes_without_final_tag_stop_before_wrapper(self):
        published, commands = set(), []
        fetch, _ = self.fetcher(published)

        def run(argv, **_kwargs):
            commands.append(Path(argv[2]).name)
            published.add(commands[-1])

        with self.assertRaisesRegex(ValueError, "does not point to"):
            PUBLISH["upload_missing"](self.directory, self.version, fetch, run)
        self.assertEqual(commands, [PUBLISH["archive_names"]()[0]])

    def test_existing_wrong_tag_fails_without_publish(self):
        published = set(PUBLISH["archive_names"]())
        tags = {
            f"@datamitsu/{Path(name).stem}": {
                "preview": "0.0.0-preview.202612011234.11.1"
            }
            for name in published
        }
        fetch, _ = self.fetcher(published, tags)
        commands = []
        with self.assertRaisesRegex(ValueError, "does not point to"):
            PUBLISH["upload_missing"](
                self.directory, self.version, fetch, lambda *a, **k: commands.append(a)
            )
        self.assertEqual(commands, [])

    def test_ambiguous_dist_tag_response_fails_closed(self):
        with self.assertRaises(ValueError):
            PUBLISH["read_dist_tags"](
                "@datamitsu/datamitsu", lambda *_a, **_k: io.BytesIO(b"[]")
            )


if __name__ == "__main__":
    unittest.main()
