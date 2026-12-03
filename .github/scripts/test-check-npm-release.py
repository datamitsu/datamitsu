import base64
import hashlib
import io
import json
import os
import runpy
import subprocess
import sys
import tempfile
import threading
import unittest
from contextlib import redirect_stderr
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

    def automatic_provenance_context(self):
        return {
            "repository": "datamitsu/datamitsu",
            "repositoryId": "1208393154",
            "repositoryOwnerId": "249633469",
            "serverUrl": "https://github.com",
            "productRef": "refs/heads/main",
            "productSha": "a" * 40,
            "controlRef": "refs/heads/main",
            "workflowRef": "datamitsu/datamitsu/.github/workflows/release.yml@refs/heads/main",
            "workflowSha": "a" * 40,
            "workflowPath": ".github/workflows/release.yml",
            "eventName": "workflow_dispatch",
            "runId": "1",
            "runAttempt": "1",
            "runnerEnvironment": "github-hosted",
        }

    def publish_missing(self, *args, **kwargs):
        kwargs.setdefault("provenance_mode", "automatic")
        kwargs.setdefault("provenance_context", self.automatic_provenance_context())
        kwargs.setdefault("npm_cli_root", self.directory)
        kwargs.setdefault("provenance_checker", lambda *_args: True)
        return PUBLISH["upload_missing"](*args, **kwargs)

    def test_missing_registry_attestation_is_not_confirmation(self):
        names = PUBLISH["archive_names"]()
        fetch, _ = self.fetcher(set(names))
        archives = PUBLISH["archive_inventory"](self.directory)
        packages = PUBLISH["_provenance_packages"](archives, [names[0]], self.version)
        self.assertFalse(
            PUBLISH["_verify_public_provenance"](
                names[0],
                packages,
                self.version,
                self.automatic_provenance_context(),
                self.directory,
                fetch,
                self.seconds + 10,
            )
        )

    def test_registry_attestation_url_must_remain_same_origin(self):
        names = PUBLISH["archive_names"]()
        normal_fetch, _ = self.fetcher(set(names))
        packages = PUBLISH["_provenance_packages"](
            PUBLISH["archive_inventory"](self.directory), [names[0]], self.version
        )
        requested = []

        def hostile_fetch(url, **kwargs):
            requested.append(url)
            response = normal_fetch(url, **kwargs)
            if url.endswith(f"/{self.version}"):
                metadata = json.load(response)
                metadata["dist"]["attestations"] = {
                    "url": "https://evil.invalid/attestations"
                }
                return io.BytesIO(json.dumps(metadata).encode())
            return response

        with self.assertRaisesRegex(ValueError, "unexpected npm attestation URL"):
            PUBLISH["_verify_public_provenance"](
                names[0],
                packages,
                self.version,
                self.automatic_provenance_context(),
                self.directory,
                hostile_fetch,
                self.seconds + 10,
            )
        self.assertFalse(any("evil.invalid" in url for url in requested))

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

    def test_definitive_npm_rejection_requires_structured_exact_422_target(self):
        registry = "http://127.0.0.1:38473"
        package = "@offline-contract/e422-json"
        url = f"{registry}/@offline-contract%2fe422-json"
        first_line = f"422 Unprocessable Entity - PUT {url} - Unprocessable Entity"
        summary = first_line + chr(10) + "repository IDs did not match the test claim"
        payload = {"error": {"code": "E422", "summary": summary, "detail": ""}}
        classify = PUBLISH["_definitive_npm_rejection"]
        self.assertEqual(classify(json.dumps(payload), package, registry), first_line)

        invalid = (
            ("E403", summary),
            (
                "E422",
                summary.replace("422 Unprocessable Entity", "403 Forbidden"),
            ),
            ("E422", summary.replace("PUT", "GET")),
            ("E422", summary.replace("e422-json", "other-package")),
            (
                "E422",
                summary.replace(registry, "https://registry.npmjs.org"),
            ),
        )
        for code, bad_summary in invalid:
            with self.subTest(code=code, summary=bad_summary):
                error = {"error": {"code": code, "summary": bad_summary}}
                self.assertIsNone(classify(json.dumps(error), package, registry))
        self.assertIsNone(
            classify(
                f"npm error code E422{chr(10)}npm error {summary}", package, registry
            )
        )
        self.assertIsNone(
            classify(json.dumps(payload), "@offline-contract/other", registry)
        )
        self.assertIsNone(
            classify(json.dumps(payload), package, "http://127.0.0.1:38474")
        )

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

        result = self.publish_missing(self.directory, self.version, fetch, run)
        submitted = [Path(argv[2]).name for argv in commands]
        self.assertEqual(set(submitted[:-1]), set(PUBLISH["archive_names"]()[:-1]))
        self.assertEqual(submitted[-1], "datamitsu.tgz")
        self.assertEqual(result["verified"], PUBLISH["archive_names"]())
        for argv in commands:
            self.assertEqual(argv[argv.index("--tag") + 1], "preview")
            self.assertIn("--provenance", argv)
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
            self.publish_missing(self.directory, self.version, fetch, run)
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
            self.publish_missing(self.directory, self.version, fetch, run)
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
            self.publish_missing(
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
            self.assertIn("--json", cmd)
            submitted.append(filename)
            published.add(filename)
            tags[PUBLISH["package_for"](filename)] = {"preview": self.version}
            if filename == names[0]:
                package = PUBLISH["package_for"](filename)
                url = f"{PUBLISH['REGISTRY']}/{package.replace('/', '%2f')}"
                summary = f"503 Service Unavailable - PUT {url} - temporary outage"
                raise subprocess.CalledProcessError(
                    1,
                    cmd,
                    output=json.dumps(
                        {"error": {"code": "E503", "summary": summary, "detail": ""}}
                    ),
                )

        result = self.publish_missing(self.directory, self.version, delayed, submit)
        self.assertEqual(set(submitted[:-1]), set(names[:-1]))
        self.assertEqual(submitted[-1], "datamitsu.tgz")
        self.assertEqual(result["verified"], names)
        self.assertEqual(len(submitted), len(names))
        self.assertEqual(len(set(submitted)), len(names))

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
                    self.publish_missing(self.directory, self.version, fetch, submit)
                self.assertEqual(self.seconds, 0)
                self.assertNotIn("datamitsu.tgz", submitted)
                self.assertEqual(set(submitted), set(PUBLISH["archive_names"]()[:-1]))

    def split_provenance_context(self):
        return {
            "repository": "datamitsu/datamitsu",
            "repositoryId": "1208393154",
            "repositoryOwnerId": "249633469",
            "serverUrl": "https://github.com",
            "productRef": "refs/heads/feature/product",
            "productSha": "b" * 40,
            "controlRef": "refs/heads/main",
            "workflowRef": "datamitsu/datamitsu/.github/workflows/release.yml@refs/heads/main",
            "workflowSha": "a" * 40,
            "workflowPath": ".github/workflows/release.yml",
            "eventName": "workflow_dispatch",
            "workflowInputs": {
                "mode": "unstable",
                "product_ref": "feature/product",
            },
            "runId": "77",
            "runAttempt": "1",
            "runnerEnvironment": "github-hosted",
        }

    def test_split_provenance_rejects_noncanonical_workflow_inputs(self):
        context = self.split_provenance_context()
        cases = {
            "missing product_ref": {"mode": "unstable"},
            "unknown input": {
                "mode": "unstable",
                "product_ref": "feature/product",
                "provenance_mode": "split",
            },
            "provenance mode mistaken for workflow mode": {
                "mode": "split",
                "product_ref": "feature/product",
            },
            "normalized ref instead of raw branch": {
                "mode": "unstable",
                "product_ref": "refs/heads/feature/product",
            },
        }
        for name, inputs in cases.items():
            with self.subTest(name=name), self.assertRaises((TypeError, ValueError)):
                PUBLISH["_validate_provenance_request"](
                    "split", {**context, "workflowInputs": inputs}, self.directory
                )

    def test_split_provenance_requires_valid_repository_ids(self):
        context = self.split_provenance_context()
        for key, value in (("repositoryId", ""), ("repositoryOwnerId", "not-numeric")):
            with (
                self.subTest(key=key),
                self.assertRaisesRegex(ValueError, f"invalid provenance {key}"),
            ):
                PUBLISH["_validate_provenance_request"](
                    "split", {**context, key: value}, self.directory
                )
        automatic_context = self.automatic_provenance_context()
        automatic_context.pop("repositoryId")
        automatic_context.pop("repositoryOwnerId")
        PUBLISH["_validate_provenance_request"](
            "automatic", automatic_context, self.directory
        )

    def test_split_provenance_is_prepared_and_verified_before_any_publish(self):
        names = PUBLISH["archive_names"]()
        published, tags, submitted = set(), {}, []
        fetch, _ = self.fetcher(published, tags)
        context = self.split_provenance_context()
        calls = []
        bundles_verified = set()
        lock = threading.Lock()
        barrier = threading.Barrier(8)

        def provenance_runner(command, _npm_cli_root, payload, output_dir=None):
            calls.append(command)
            if command == "sign":
                self.assertEqual(
                    {pkg["filename"] for pkg in payload["packages"]}, set(names)
                )
                self.assertEqual(
                    payload["context"]["workflowInputs"], context["workflowInputs"]
                )
                if output_dir is None:
                    raise AssertionError(
                        "sign command must receive an output directory"
                    )
                for package in payload["packages"]:
                    (
                        Path(output_dir)
                        / f"{Path(package['filename']).stem}.sigstore.json"
                    ).write_text("{}")
                return {"packages": names}
            self.assertEqual(command, "verify-files")
            self.assertEqual(len(submitted), 0)
            return {"verified": names}

        def verify(
            filename,
            packages,
            version,
            received_context,
            _npm_cli_root,
            _fetch,
            _deadline,
        ):
            self.assertEqual(received_context["productSha"], context["productSha"])
            with lock:
                bundles_verified.add(filename)
            return True

        def publish(argv, **_kwargs):
            filename = Path(argv[2]).name
            self.assertIn("--provenance-file", argv)
            self.assertNotIn("--provenance", argv)
            self.assertNotIn("--provenance=false", argv)
            bundle = Path(argv[argv.index("--provenance-file") + 1])
            self.assertTrue(bundle.is_file())
            if filename == "datamitsu.tgz":
                self.assertEqual(bundles_verified, set(names[:-1]))
            with lock:
                submitted.append(filename)
            if filename != "datamitsu.tgz":
                barrier.wait(timeout=5)
            published.add(filename)
            tags[PUBLISH["package_for"](filename)] = {"preview": self.version}

        result = PUBLISH["upload_missing"](
            self.directory,
            self.version,
            fetch,
            publish,
            provenance_mode="split",
            provenance_context=context,
            npm_cli_root=self.directory,
            provenance_checker=verify,
            provenance_runner=provenance_runner,
        )
        self.assertEqual(calls, ["sign", "verify-files"])
        self.assertEqual(set(submitted[:-1]), set(names[:-1]))
        self.assertEqual(submitted[-1], "datamitsu.tgz")
        self.assertEqual(bundles_verified, set(names))
        self.assertEqual(result["verified"], names)

    def test_split_provenance_signing_failure_prevents_all_npm_writes(self):
        published, commands, tags = set(), [], {}
        fetch, _ = self.fetcher(published, tags)

        def fail_sign(command, *_args, **_kwargs):
            self.assertEqual(command, "sign")
            raise ValueError("Sigstore evidence is unavailable")

        with self.assertRaisesRegex(ValueError, "Sigstore evidence is unavailable"):
            PUBLISH["upload_missing"](
                self.directory,
                self.version,
                fetch,
                lambda argv, **_kwargs: commands.append(argv),
                provenance_mode="split",
                provenance_context=self.split_provenance_context(),
                npm_cli_root=self.directory,
                provenance_checker=lambda *_args: True,
                provenance_runner=fail_sign,
            )
        self.assertEqual(commands, [])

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
            result = self.publish_missing(self.directory, self.version, fetch, run)
        self.assertEqual(set(submitted[:-1]), set(names[:-1]))
        self.assertEqual(submitted[-1], "datamitsu.tgz")
        self.assertEqual(result["verified"], names)

    @unittest.skipIf(os.name == "nt", "uses a POSIX npm stub executable")
    def test_subprocess_422_logs_while_peer_read_back_settles_without_retry_or_wrapper(
        self,
    ):
        names = PUBLISH["archive_names"]()
        slow_name, failed_name = names[0], names[1]
        failed_package = PUBLISH["package_for"](failed_name)
        registry = PUBLISH["REGISTRY"]
        marker_dir = self.directory / "publish-markers"
        marker_dir.mkdir()
        stub_bin = self.directory / "stub-bin"
        stub_bin.mkdir()
        stub = stub_bin / "npm"
        stub_source = (
            f"#!{sys.executable}\n"
            + """import json
import os
import sys
from pathlib import Path

args = sys.argv[1:]
if "--json" not in args:
    raise SystemExit(90)
if "--registry" not in args or args[args.index("--registry") + 1] != os.environ["NPM_TEST_REGISTRY"]:
    raise SystemExit(91)
filename = Path(args[1]).name
marker = Path(os.environ["NPM_TEST_MARKER_DIR"])
with (marker / ("calls-" + filename)).open("a", encoding="utf-8") as stream:
    stream.write("1")
if filename == os.environ["NPM_TEST_REJECT_FILE"]:
    package = os.environ["NPM_TEST_REJECT_PACKAGE"]
    registry = os.environ["NPM_TEST_REGISTRY"]
    package_path = package.replace("/", "%2f")
    summary = (
        "422 Unprocessable Entity - PUT "
        + registry
        + "/"
        + package_path
        + " - Unprocessable Entity"
        + chr(10)
        + os.environ["NPM_TEST_DIAGNOSTIC"]
    )
    print(json.dumps({"error": {"code": "E422", "summary": summary, "detail": ""}}))
    raise SystemExit(1)
(marker / ("published-" + filename)).write_text("accepted", encoding="utf-8")
print(json.dumps({"name": filename}))
"""
        )
        stub.write_text(stub_source, encoding="utf-8")
        stub.chmod(0o755)

        published, tags = set(), {}
        normal_fetch, _ = self.fetcher(published, tags)

        def fetch(url, **kwargs):
            for marker in marker_dir.glob("published-*"):
                filename = marker.name[len("published-") :]
                published.add(filename)
                tags[PUBLISH["package_for"](filename)] = {"preview": self.version}
            return normal_fetch(url, **kwargs)

        original_wait_visible = PUBLISH["upload_missing"].__globals__["wait_visible"]
        slow_read_back_started = threading.Event()
        release_slow_read_back = threading.Event()
        rejected_logged = threading.Event()
        expected_diagnostic = (
            f"npm publish rejected {failed_package}@{self.version} with E422:"
        )
        visible_calls, verified = [], set()
        lock = threading.Lock()
        outcome = {}

        class DiagnosticCapture(io.StringIO):
            def write(self, text):
                if expected_diagnostic in text:
                    rejected_logged.set()
                return super().write(text)

        def wait_visible(archive, *args, **kwargs):
            with lock:
                visible_calls.append(archive.name)
            original_wait_visible(archive, *args, **kwargs)
            if archive.name == slow_name:
                slow_read_back_started.set()
                if not release_slow_read_back.wait(timeout=5):
                    raise TimeoutError("slow platform read-back was not released")

        def verify(filename, *_args):
            with lock:
                verified.add(filename)
            return True

        def upload():
            try:
                self.publish_missing(
                    self.directory, self.version, fetch, provenance_checker=verify
                )
            except ValueError as error:
                outcome["error"] = error

        environment = {
            "PATH": os.pathsep.join((str(stub_bin), os.environ.get("PATH", ""))),
            "NPM_TEST_MARKER_DIR": str(marker_dir),
            "NPM_TEST_REJECT_FILE": failed_name,
            "NPM_TEST_REJECT_PACKAGE": failed_package,
            "NPM_TEST_REGISTRY": registry,
            "NPM_TEST_DIAGNOSTIC": "repository IDs did not match the test claim",
        }
        stderr_capture = DiagnosticCapture()
        with (
            patch.dict(os.environ, environment),
            patch.dict(
                PUBLISH["upload_missing"].__globals__,
                {"PACKAGE_WAIT": 6, "wait_visible": wait_visible},
            ),
            redirect_stderr(stderr_capture),
        ):
            worker = threading.Thread(target=upload)
            worker.start()
            try:
                self.assertTrue(
                    slow_read_back_started.wait(timeout=5),
                    f"outcome={outcome!r}; stderr={stderr_capture.getvalue()}",
                )
                self.assertTrue(rejected_logged.wait(timeout=5))
                self.assertTrue(worker.is_alive())
                with lock:
                    self.assertNotIn(failed_name, visible_calls)
                    self.assertNotIn("datamitsu.tgz", visible_calls)
                release_slow_read_back.set()
                worker.join(timeout=5)
            finally:
                release_slow_read_back.set()
                worker.join(timeout=5)

        error = outcome.get("error")
        self.assertFalse(worker.is_alive())
        self.assertIsInstance(error, ValueError)
        self.assertIn(f"{failed_package}@{self.version}", str(error))
        self.assertIn("E422", str(error))
        self.assertIn(
            f"422 Unprocessable Entity - PUT {registry}/{failed_package.replace('/', '%2f')}",
            str(error),
        )
        self.assertIn(expected_diagnostic, stderr_capture.getvalue())
        expected_confirmed = set(names[:-1]) - {failed_name}
        self.assertEqual(set(visible_calls), expected_confirmed)
        self.assertEqual(verified, expected_confirmed)
        calls = {
            path.name[len("calls-") :]: path.read_text(encoding="utf-8")
            for path in marker_dir.glob("calls-*")
        }
        self.assertEqual(set(calls), set(names[:-1]))
        self.assertEqual(set(calls.values()), {"1"})
        published_files = {
            path.name[len("published-") :] for path in marker_dir.glob("published-*")
        }
        self.assertEqual(published_files, expected_confirmed)
        self.assertLess(self.seconds, 6)

    def test_ambiguous_dist_tag_response_fails_closed(self):
        with self.assertRaises(ValueError):
            PUBLISH["read_dist_tags"](
                "@datamitsu/datamitsu", lambda *_a, **_k: io.BytesIO(b"[]")
            )


if __name__ == "__main__":
    unittest.main()
