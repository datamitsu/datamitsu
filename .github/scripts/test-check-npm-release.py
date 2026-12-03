import base64
import hashlib
import io
import json
import runpy
import subprocess
import tempfile
import threading
import unittest
from email.message import Message
from pathlib import Path
from unittest.mock import patch
from urllib.error import HTTPError

PUBLISH = runpy.run_path(str(Path(__file__).with_name("check-npm-release.py")))


class NpmPublishTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.seconds = 0

        class FakeTime:
            def monotonic(inner):
                return self.seconds

            def sleep(inner, delay):
                self.seconds += delay

        self.enterContext(
            patch.dict(PUBLISH["upload_missing"].__globals__, time=FakeTime())
        )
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

            if "/-/" in url and url.endswith(".tgz"):
                stem = url.split("/-/", 1)[0].rsplit("/", 1)[1]
                return io.BytesIO((self.directory / f"{stem}.tgz").read_bytes())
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
                        "dist": {
                            "integrity": integrity,
                            "tarball": f"https://registry.npmjs.org/{package}/-/{Path(filename).stem}-{version}.tgz",
                        },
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
        submitted = [Path(argv[2]).name for argv in commands]
        self.assertEqual(set(submitted[:-1]), set(PUBLISH["archive_names"]()[:-1]))
        self.assertEqual(submitted[-1], "datamitsu.tgz")
        self.assertEqual(result["verified"], PUBLISH["archive_names"]())
        for argv in commands:
            self.assertEqual(argv[argv.index("--tag") + 1], "preview")
            self.assertIn("--provenance=false", argv)
            self.assertIn("--fetch-retries=0", argv)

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

        with (
            patch.dict(PUBLISH["upload_missing"].__globals__, PACKAGE_WAIT=6),
            self.assertRaises((TimeoutError, ValueError)) as caught,
        ):
            PUBLISH["upload_missing"](self.directory, self.version, fetch, run)
        self.assertIn("datamitsu-darwin-arm64.tgz", str(caught.exception))
        self.assertNotIn("datamitsu.tgz", [Path(argv[2]).name for argv in commands])

    def test_platform_bytes_without_final_tag_stop_before_wrapper(self):
        published, commands = set(), []
        fetch, _ = self.fetcher(published)

        def run(argv, **_kwargs):
            commands.append(Path(argv[2]).name)
            published.add(commands[-1])

        with (
            patch.dict(PUBLISH["upload_missing"].__globals__, PACKAGE_WAIT=6),
            self.assertRaisesRegex(ValueError, "on preview"),
        ):
            PUBLISH["upload_missing"](self.directory, self.version, fetch, run)
        self.assertNotIn("datamitsu.tgz", commands)
        self.assertEqual(set(commands), set(PUBLISH["archive_names"]()[:-1]))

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
        with (
            patch.dict(PUBLISH["upload_missing"].__globals__, PACKAGE_WAIT=6),
            self.assertRaisesRegex(TimeoutError, "on preview"),
        ):
            PUBLISH["upload_missing"](
                self.directory, self.version, fetch, lambda *a, **k: commands.append(a)
            )
        self.assertEqual(commands, [])

    def test_accepted_upload_waits_for_metadata_cdn_and_channel_without_republishing(
        self,
    ):
        names = PUBLISH["archive_names"]()
        published, tags, submitted = set(), {}, []
        normal_fetch, _ = self.fetcher(published, tags)
        first = Path(names[0]).stem

        def delayed(url, **kwargs):
            if first in url and submitted:
                if url.endswith(".tgz") and self.seconds < 1800:
                    raise HTTPError(url, 503, "processing", Message(), None)
                if url.endswith("/dist-tags") and self.seconds < 1860:
                    return io.BytesIO(b'{"preview":"old"}')
                if self.seconds < 1200:
                    raise HTTPError(url, 404, "pending", Message(), None)
            return normal_fetch(url, **kwargs)

        def submit(cmd, **_kwargs):
            filename = Path(cmd[2]).name
            submitted.append(filename)
            published.add(filename)
            tags[PUBLISH["package_for"](filename)] = {"preview": self.version}
            if filename == names[0]:
                raise subprocess.CalledProcessError(1, cmd)

        result = PUBLISH["upload_missing"](
            self.directory, self.version, delayed, submit
        )
        self.assertEqual(set(submitted[:-1]), set(names[:-1]))
        self.assertEqual(submitted[-1], "datamitsu.tgz")
        self.assertEqual(result["verified"], names)

    def test_conflicting_cdn_bytes_or_forbidden_read_stops_immediately(self):
        for fault in ("wrong bytes", "forbidden"):
            with self.subTest(fault=fault):
                published, tags, submitted = set(), {}, []
                normal_fetch, _ = self.fetcher(published, tags)

                def fetch(url, fault=fault, normal_fetch=normal_fetch, **kwargs):
                    if url.endswith(".tgz"):
                        if fault == "forbidden":
                            raise HTTPError(url, 403, "forbidden", Message(), None)
                        return io.BytesIO(b"invalid")
                    return normal_fetch(url, **kwargs)

                def submit(
                    cmd, submitted=submitted, published=published, tags=tags, **_kwargs
                ):
                    filename = Path(cmd[2]).name
                    submitted.append(filename)
                    published.add(filename)
                    tags[PUBLISH["package_for"](filename)] = {"preview": self.version}

                with self.assertRaises(ValueError):
                    PUBLISH["upload_missing"](
                        self.directory, self.version, fetch, submit
                    )
                self.assertEqual(self.seconds, 0)
                self.assertNotIn("datamitsu.tgz", submitted)
                self.assertEqual(set(submitted), set(PUBLISH["archive_names"]()[:-1]))

    def test_platform_publications_overlap_and_wrapper_waits_for_all(self):
        names = PUBLISH["archive_names"]()
        published, tags, submitted = set(), {}, []
        fetch, _ = self.fetcher(published, tags)
        barrier = threading.Barrier(8)
        lock = threading.Lock()
        platform_confirmed = set()

        def run(argv, **_kwargs):
            filename = Path(argv[2]).name
            if filename == "datamitsu.tgz":
                self.assertEqual(platform_confirmed, set(names[:-1]))
            with lock:
                submitted.append(filename)
            if filename != "datamitsu.tgz":
                barrier.wait(timeout=5)
            published.add(filename)
            tags[PUBLISH["package_for"](filename)] = {"preview": self.version}

        original_wait_visible = PUBLISH["upload_missing"].__globals__["wait_visible"]

        def wait_visible(archive, *args, **kwargs):
            original_wait_visible(archive, *args, **kwargs)
            if archive.name != "datamitsu.tgz":
                with lock:
                    platform_confirmed.add(archive.name)

        with patch.dict(
            PUBLISH["upload_missing"].__globals__, wait_visible=wait_visible
        ):
            result = PUBLISH["upload_missing"](self.directory, self.version, fetch, run)
        self.assertEqual(set(submitted[:-1]), set(names[:-1]))
        self.assertEqual(submitted[-1], "datamitsu.tgz")
        self.assertEqual(result["verified"], names)

    def test_ambiguous_dist_tag_response_fails_closed(self):
        with self.assertRaises(ValueError):
            PUBLISH["read_dist_tags"](
                "@datamitsu/datamitsu", lambda *_a, **_k: io.BytesIO(b"[]")
            )


if __name__ == "__main__":
    unittest.main()
