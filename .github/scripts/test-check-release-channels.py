import base64
import hashlib
import io
import json
import runpy
import subprocess
import tempfile
import unittest
from email.message import Message
from pathlib import Path
from unittest.mock import patch
from urllib.error import HTTPError
from urllib.parse import unquote

GUARD = runpy.run_path(str(Path(__file__).with_name("check-release-channels.py")))
CHECK = GUARD["check"]
BASE = "0.0.0-unstable.20261123.1b818be"
NEXT = "0.0.0-unstable.202612011200.123.1"


def attempt_response(
    url,
    *,
    promotion="success",
    run_conclusion="failure",
    job_attempt=None,
    direct=False,
    npm_result="success",
):
    path, _, suffix = url.full_url.split("/actions/runs/")[1].partition("/attempts/")
    run_id = int(path)
    number, _, jobs = suffix.partition("/jobs?")
    attempt = int(number)
    sha = "a" * 40
    if jobs:
        names = {"npm": "success", "delivered": "success", "promote-npm": promotion}
        if direct:
            names = {
                "build": "success",
                "admit": "success",
                "npm": npm_result,
                "delivered": "failure",
            }
        return io.BytesIO(
            json.dumps(
                {
                    "total_count": len(names),
                    "jobs": [
                        {
                            "name": name,
                            "run_id": run_id,
                            "run_attempt": job_attempt or attempt,
                            "head_sha": sha,
                            "status": "completed",
                            "conclusion": result,
                            "started_at": "2026-12-01T10:00:00Z",
                            "completed_at": "2026-12-01T12:00:00Z",
                        }
                        for name, result in names.items()
                    ],
                }
            ).encode()
        )
    repo = {"full_name": "datamitsu/datamitsu"}
    return io.BytesIO(
        json.dumps(
            {
                "id": run_id,
                "workflow_id": 17,
                "run_number": 120 if run_id == 12345678901 else 119,
                "run_attempt": attempt,
                "path": ".github/workflows/release.yml",
                "status": "completed",
                "conclusion": run_conclusion,
                "head_sha": sha,
                "head_branch": "main",
                "event": "workflow_dispatch",
                "repository": repo,
                "head_repository": repo,
            }
        ).encode()
    )


class ChannelTest(unittest.TestCase):
    def test_only_exact_legacy_cutover_is_accepted_per_package(self):
        for last in (BASE, None, "0.0.0-unstable.20261122.aaaaaaa"):
            with self.subTest(last=last):
                urls = []

                def fetch(url, timeout, urls=urls, last=last):
                    urls.append(url)
                    value = last if len(urls) == 9 else BASE
                    return io.BytesIO(
                        json.dumps({"unstable": value} if value else {}).encode()
                    )

                if last == BASE:
                    CHECK("unstable", NEXT, fetch)
                else:
                    with self.assertRaisesRegex(ValueError, "unknown unstable pointer"):
                        CHECK("unstable", NEXT, fetch)
                self.assertEqual(len(set(urls)), 9)

    def test_stable_does_not_require_next(self):
        CHECK("stable", "2.0.0", lambda *a, **k: io.BytesIO(b'{"latest":"1.0.0"}'))

    def test_preview_uses_its_own_channel_even_when_next_is_rc(self):
        for nxt in ("1.0.0-rc.3", "1.0.0-rc.4"):
            CHECK(
                "prerelease",
                NEXT.replace("unstable", "preview"),
                lambda *a, nxt=nxt, **k: io.BytesIO(
                    json.dumps({"latest": "1.0.0", "next": nxt}).encode()
                ),
            )

    def test_existing_preview_and_unstable_require_an_ordered_confirmed_writer(self):
        for mode, channel in (("prerelease", "preview"), ("unstable", "unstable")):
            current = f"0.0.0-{channel}.202611251830.12345678901.1"
            candidate = f"0.0.0-{channel}.202612011200.15.1"

            def fetch(url, timeout, channel=channel, current=current):
                if hasattr(url, "full_url"):
                    return attempt_response(url, direct=True)
                return io.BytesIO(
                    json.dumps({channel: current, "next": "2.0.0-rc.4"}).encode()
                )

            env = {
                "GITHUB_REPOSITORY": "datamitsu/datamitsu",
                "GH_TOKEN": "test",
                "PREPARATION_ATTEMPT": "1",
            }
            for workflow, number, ok in (
                (17, 121, True),
                (17, 120, False),
                (17, 119, False),
                (19, 121, False),
            ):
                with (
                    self.subTest(mode=mode, workflow=workflow, number=number),
                    patch.dict(
                        "os.environ",
                        dict(
                            env,
                            PREPARATION_WORKFLOW_ID=str(workflow),
                            PREPARATION_RUN_NUMBER=str(number),
                        ),
                    ),
                ):
                    if ok:
                        CHECK(mode, candidate, fetch)
                    else:
                        with self.assertRaisesRegex(ValueError, "cannot advance"):
                            CHECK(mode, candidate, fetch)

    def test_split_preview_does_not_count_as_first_use(self):
        def fetch(url, timeout):
            return io.BytesIO(
                b'{"preview":"0.0.0-preview.202612011200.123.1"}'
                if "win32" in url
                else b'{"latest":"1.0.0"}'
            )

        with self.assertRaisesRegex(ValueError, "split preview"):
            CHECK("prerelease", NEXT.replace("unstable", "preview"), fetch)

    def test_rc_never_regresses_and_mode_cannot_select_another_channel(self):
        fetch = lambda *a, **k: io.BytesIO(b'{"latest":"1.0.0","next":"2.0.0-rc.10"}')
        with self.assertRaisesRegex(ValueError, "newer RC"):
            CHECK("rc", "2.0.0-rc.2", fetch)
        with self.assertRaisesRegex(ValueError, "does not match mode"):
            CHECK("rc", NEXT, fetch)

    def test_newer_stable_stops_admission(self):
        with self.assertRaisesRegex(ValueError, "newer latest"):
            CHECK("stable", "1.9.9", lambda *a, **k: io.BytesIO(b'{"latest":"2.0.0"}'))

    def test_unrecognized_pointer_does_not_authorize_publication(self):
        with (
            patch.dict(
                "os.environ",
                {
                    "PREPARATION_WORKFLOW_ID": "42",
                    "PREPARATION_RUN_NUMBER": "8",
                    "PREPARATION_ATTEMPT": "1",
                },
            ),
            self.assertRaisesRegex(ValueError, "unknown unstable"),
        ):
            CHECK(
                "unstable",
                NEXT,
                lambda *a, **k: io.BytesIO(b'{"unstable":"unexpected"}'),
            )

    def test_new_dispatch_after_partial_direct_publish(self):
        for mode, channel, previous in (
            ("prerelease", "preview", None),
            ("unstable", "unstable", BASE),
        ):
            with self.subTest(mode=mode), tempfile.TemporaryDirectory() as tmp:
                self.exercise_recovery(Path(tmp), mode, channel, previous)

    def exercise_recovery(self, directory, mode, channel, previous):
        npm = GUARD["NPM"]
        names = npm["archive_names"]()
        version = f"0.0.0-{channel}.202612011200.12345678901.1"
        fresh = f"0.0.0-{channel}.202612021200.93.1"
        for name in names:
            (directory / name).write_bytes(name.encode())
        tags = {npm["package_for"](name): previous for name in names}
        versions = {}
        artifact = {
            "id": 71,
            "digest": "sha256:" + "a" * 64,
            "created_at": "2026-12-01T11:00:00Z",
        }

        def publish(name, target):
            pkg = npm["package_for"](name)
            digest = hashlib.sha512((directory / name).read_bytes()).digest()
            versions[pkg, target] = "sha512-" + base64.b64encode(digest).decode()
            tags[pkg] = target

        def fetch(url, timeout):
            if hasattr(url, "full_url"):
                if "/artifacts?" in url.full_url:
                    result = {"total_count": 1, "artifacts": [artifact]}
                else:
                    return attempt_response(url, direct=True, npm_result="failure")
            elif "/-/package/" in url:
                current = tags[
                    unquote(url.split("/-/package/")[1].removesuffix("/dist-tags"))
                ]
                result = {channel: current} if current else {}
            elif url.endswith(".tgz"):
                pkg = url.split("/-/")[0].rsplit("/", 1)[1]
                return io.BytesIO((directory / f"{pkg}.tgz").read_bytes())
            else:
                pkg, target = unquote(url.split(".org/")[1]).rsplit("/", 1)
                if (pkg, target) not in versions:
                    raise HTTPError(url, 404, "not published", Message(), None)
                result = {
                    "name": pkg,
                    "version": target,
                    "dist": {
                        "integrity": versions[pkg, target],
                        "tarball": f"https://registry.npmjs.org/{pkg}/-/{pkg.split('/')[-1]}-{target}.tgz",
                    },
                }
            return io.BytesIO(json.dumps(result).encode())

        def publish_only_first(cmd, **_kwargs):
            name = Path(cmd[2]).name
            if name != names[0]:
                raise subprocess.CalledProcessError(1, cmd)
            publish(name, version)

        def stage(cmd, *, check, env):
            self.assertEqual(
                (env["GITHUB_RUN_ID"], env["GITHUB_RUN_ATTEMPT"], env["GITHUB_SHA"]),
                ("12345678901", "1", "a" * 40),
            )
            self.assertEqual(cmd[-3:], ["71", artifact["digest"], version])
            dest = Path(env["RUNNER_TEMP"]) / "release-payload/dist/npm"
            dest.mkdir(parents=True)
            for name in names:
                (dest / name).write_bytes((directory / name).read_bytes())

        env = {
            "GITHUB_REPOSITORY": "datamitsu/datamitsu",
            "GH_TOKEN": "test",
            "PREPARATION_WORKFLOW_ID": "17",
            "PREPARATION_RUN_NUMBER": "121",
            "PREPARATION_ATTEMPT": "1",
        }
        self.assertEqual(CHECK(mode, version, fetch), previous)
        with (
            patch.dict(npm["upload_missing"].__globals__, PACKAGE_WAIT=1),
            self.assertRaisesRegex(ValueError, "publication is unconfirmed"),
        ):
            npm["upload_missing"](
                directory,
                version,
                fetch,
                publish_only_first,
                provenance_mode="automatic",
                provenance_context={
                    "repository": "datamitsu/datamitsu",
                    "serverUrl": "https://github.com",
                    "productRef": "refs/heads/main",
                    "productSha": "a" * 40,
                    "controlRef": "refs/heads/main",
                    "workflowRef": "datamitsu/datamitsu/.github/workflows/release.yml@refs/heads/main",
                    "workflowSha": "a" * 40,
                    "workflowPath": ".github/workflows/release.yml",
                    "eventName": "workflow_dispatch",
                    "runId": "12345678901",
                    "runAttempt": "1",
                    "runnerEnvironment": "github-hosted",
                },
                npm_cli_root=directory,
                provenance_checker=lambda *_args: True,
            )
        self.assertEqual(set(versions), {(npm["package_for"](names[0]), version)})
        with (
            patch.dict("os.environ", env),
            patch("subprocess.run", side_effect=stage) as staged,
        ):
            if channel == "unstable":
                # Only this platform reached npm; no archive at this version exists for the other eight.
                first = (npm["package_for"](names[0]), version)
                self.assertEqual(CHECK(mode, fresh, fetch), tags)
                self.assertEqual(staged.call_count, 1)
                saved = versions.pop(first)
                with self.assertRaisesRegex(ValueError, "incomplete npm recovery"):
                    CHECK(mode, fresh, fetch)
                versions[first] = "sha512-wrong"
                with self.assertRaisesRegex(ValueError, "differs from prepared bytes"):
                    CHECK(mode, fresh, fetch)
                versions[first] = saved
                for workflow, number in ((17, 119), (17, 120), (18, 121)):
                    with (
                        self.subTest(workflow=workflow, number=number),
                        patch.dict(
                            "os.environ",
                            PREPARATION_WORKFLOW_ID=str(workflow),
                            PREPARATION_RUN_NUMBER=str(number),
                        ),
                        self.assertRaisesRegex(ValueError, "cannot advance unstable"),
                    ):
                        CHECK(mode, fresh, fetch)
                # Two packages from the same run share its bundle, but each must match its own digest.
                publish(names[1], version)
                staged.reset_mock()
                self.assertEqual(CHECK(mode, fresh, fetch), tags)
                self.assertEqual(staged.call_count, 1)
                versions[npm["package_for"](names[1]), version] = saved
                with self.assertRaisesRegex(ValueError, "differs from prepared bytes"):
                    CHECK(mode, fresh, fetch)
            else:
                with self.assertRaisesRegex(ValueError, "split preview"):
                    CHECK(mode, fresh, fetch)
            for name in names[1:]:
                publish(name, version)
            wrapper = (npm["package_for"](names[-1]), version)
            saved = versions.pop(wrapper)
            with self.assertRaisesRegex(ValueError, "incomplete npm recovery"):
                CHECK(mode, fresh, fetch)
            versions[wrapper] = "sha512-wrong"
            with self.assertRaisesRegex(ValueError, "differs from prepared bytes"):
                CHECK(mode, fresh, fetch)
            versions[wrapper] = saved
            self.assertEqual(CHECK(mode, fresh, fetch), version)
            artifact["created_at"] = "2026-12-02T11:00:00Z"
            with self.assertRaisesRegex(ValueError, "original build"):
                CHECK(mode, fresh, fetch)

    def test_candidate_order_uses_workflow_run_number_and_attempt(self):
        with patch.dict(
            "os.environ",
            {
                "PREPARATION_WORKFLOW_ID": "17",
                "PREPARATION_RUN_NUMBER": "120",
                "PREPARATION_ATTEMPT": "2",
            },
        ):
            self.assertEqual(GUARD["candidate_order"](), (17, 120, 2))
        with patch.dict(
            "os.environ",
            {
                "PREPARATION_WORKFLOW_ID": "17",
                "PREPARATION_RUN_NUMBER": "9",
                "PREPARATION_ATTEMPT": "1",
            },
        ):
            self.assertLess(GUARD["candidate_order"](), (17, 10, 1))

    def test_candidate_order_fails_closed_without_preparation_metadata(self):
        with (
            patch.dict("os.environ", {}, clear=True),
            self.assertRaisesRegex(ValueError, "PREPARATION_WORKFLOW_ID"),
        ):
            GUARD["candidate_order"]()

    def test_exact_attempt_endpoints_may_omit_only_original_attempt(self):
        version = "0.0.0-unstable.202611251830.12345678901"
        cases = ((1, None, True), (1, 2, False), (2, None, False))
        with patch.dict(
            "os.environ",
            {"GITHUB_REPOSITORY": "datamitsu/datamitsu", "GH_TOKEN": "test"},
        ):
            for attempt, reported, accepted in cases:
                for resource in ("run", "job"):
                    with self.subTest(
                        attempt=attempt, reported=reported, resource=resource
                    ):

                        def fetch(
                            url,
                            timeout,
                            resource=resource,
                            reported=reported,
                            attempt=attempt,
                        ):
                            self.assertIn(f"/attempts/{attempt}", url.full_url)
                            record = json.load(attempt_response(url))
                            if (resource == "job") == ("jobs" in record):
                                item = (
                                    record["jobs"][0] if resource == "job" else record
                                )
                                if reported is None:
                                    del item["run_attempt"]
                                else:
                                    item["run_attempt"] = reported
                            return io.BytesIO(json.dumps(record).encode())

                        if accepted:
                            self.assertEqual(
                                GUARD["resolve_run_order"](
                                    f"{version}.{attempt}", fetch
                                ),
                                (17, 120, attempt),
                            )
                        else:
                            with self.assertRaises(ValueError):
                                GUARD["resolve_run_order"](
                                    f"{version}.{attempt}", fetch
                                )

    def test_order_uses_original_npm_job_not_overall_conclusion(self):
        version = "0.0.0-unstable.202611251830.12345678901.1"
        with patch.dict(
            "os.environ",
            {"GITHUB_REPOSITORY": "datamitsu/datamitsu", "GH_TOKEN": "test"},
        ):

            def fetch(url, timeout):
                return attempt_response(url)

            self.assertEqual(GUARD["resolve_run_order"](version, fetch), (17, 120, 1))
            for result, attempt, uniform in (
                ("failure", 1, False),
                ("cancelled", 1, False),
                ("skipped", 1, True),
                ("success", 2, True),
            ):
                with (
                    self.subTest(result=result, attempt=attempt, uniform=uniform),
                    self.assertRaisesRegex(ValueError, "unconfirmed"),
                ):
                    GUARD["resolve_run_order"](
                        version,
                        lambda url, timeout, r=result, a=attempt: attempt_response(
                            url, promotion=r, job_attempt=a
                        ),
                        reconciled=uniform,
                    )
            for result in ("failure", "cancelled"):
                with self.subTest(result=result, uniform=True):
                    self.assertEqual(
                        GUARD["resolve_run_order"](
                            version,
                            lambda url, timeout, r=result: attempt_response(
                                url, promotion=r, run_conclusion=r
                            ),
                            reconciled=True,
                        ),
                        (17, 120, 1),
                    )


if __name__ == "__main__":
    unittest.main()
