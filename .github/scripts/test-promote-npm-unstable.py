import importlib.util
import io
import json
import tempfile
import unittest
from pathlib import Path
from unittest import mock
from urllib.parse import unquote

SCRIPT = Path(__file__).with_name("promote-npm-unstable.py")
SPEC = importlib.util.spec_from_file_location("promote_npm_unstable", SCRIPT)
if SPEC is None or SPEC.loader is None:
    raise ImportError(f"cannot load {SCRIPT.name}")
PROMOTE = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(PROMOTE)


class Response(io.BytesIO):
    pass


def attempt_response(
    url, *, promotion="success", run_conclusion="failure", job_attempt=None
):
    path, _, suffix = url.full_url.split("/actions/runs/")[1].partition("/attempts/")
    run_id = int(path)
    number, _, jobs = suffix.partition("/jobs?")
    attempt = int(number)
    sha = "a" * 40
    if jobs:
        names = {"npm": "success", "delivered": "success", "promote-npm": promotion}
        return Response(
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
                        }
                        for name, result in names.items()
                    ],
                }
            ).encode()
        )
    repo = {"full_name": "datamitsu/datamitsu"}
    return Response(
        json.dumps(
            {
                "id": run_id,
                "workflow_id": 17,
                "run_number": 120 if run_id == 12345678901 else 119,
                "run_attempt": attempt,
                "path": PROMOTE.PREPARATION_WORKFLOW_PATH,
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


class PromotionTest(unittest.TestCase):
    def test_cutover_requires_exact_baseline_and_never_rolls_back(self):
        for scenario in (
            "newer",
            "unpinned",
            "pinned",
            "drifted",
            "interrupted",
            "after-cutover",
        ):
            with self.subTest(scenario=scenario):
                self.check_promotion(scenario)

    def check_promotion(self, scenario):
        patcher = mock.patch.dict(
            "os.environ",
            {
                "GITHUB_REPOSITORY": "datamitsu/datamitsu",
                "GITHUB_TOKEN": "test-token",
                "PREPARATION_WORKFLOW_ID": "17",
                "PREPARATION_RUN_NUMBER": "120",
                "PREPARATION_ATTEMPT": "1",
            },
        )
        patcher.start()
        self.addCleanup(patcher.stop)
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            names = [
                f"datamitsu-{os}-{arch}.tgz"
                for os in ("darwin", "freebsd", "linux", "win32")
                for arch in ("arm64", "x64")
            ] + ["datamitsu.tgz"]
            import base64
            import hashlib

            for filename in names:
                (directory / filename).write_bytes(filename.encode())
            requests = []
            target = "0.0.0-unstable.202611251830.12345678901.1"
            legacy = "0.0.0-unstable.20261121.3f08339"
            launcher = "@datamitsu/datamitsu"
            tags = {f"@datamitsu/{Path(filename).stem}": target for filename in names}
            tags[launcher] = (
                "0.0.0-unstable.12345678901.2" if scenario == "newer" else legacy
            )
            platform = max(tags)
            if scenario == "drifted":
                tags[launcher], tags[platform] = target, legacy
                tags[sorted(tags)[1]] = "0.0.0-unstable.12345678900.1"
            elif scenario == "interrupted":
                tags[platform] = legacy
            elif scenario == "after-cutover":
                tags[launcher] = "0.0.0-unstable.12345678900.2"
            baseline = {name: None for name in tags}
            for name, current in tags.items():
                if current == legacy:
                    baseline[name] = (
                        legacy
                        if scenario != "drifted"
                        else "0.0.0-unstable.20261121.aaaaaaa"
                    )
            if scenario == "after-cutover":
                baseline[launcher] = legacy

            def fetch(url, timeout):
                if hasattr(url, "full_url"):
                    return attempt_response(url)
                package, version = url.rsplit("/", 2)[-2:]
                if version == "dist-tags":
                    return Response(
                        f'{{"unstable":"{tags[unquote(package)]}"}}'.encode()
                    )
                name = unquote(package).rsplit("/", 1)[-1]
                archive = directory / f"{name}.tgz"
                integrity = (
                    "sha512-"
                    + base64.b64encode(
                        hashlib.sha512(archive.read_bytes()).digest()
                    ).decode()
                )
                return Response(
                    (
                        f'{{"name":"@datamitsu/{name}","version":"{version}","dist":{{"integrity":"{integrity}"}}}}'
                    ).encode()
                )

            def run(args, **kwargs):
                requests.append(args)
                name, version = args[3].rsplit("@", 1)
                tags[name] = version
                if scenario == "interrupted" and len(requests) == 1:
                    raise RuntimeError("response lost")

            selected = (
                baseline
                if scenario in ("pinned", "drifted", "interrupted", "after-cutover")
                else None
            )
            if scenario == "interrupted":
                with self.assertRaisesRegex(RuntimeError, "response lost"):
                    PROMOTE.promote(directory, target, fetch, run, baseline=selected)
                PROMOTE.promote(directory, target, fetch, run, baseline=selected)
                self.assertTrue(all(current == target for current in tags.values()))
                self.assertEqual(
                    [command[3] for command in requests],
                    [f"{platform}@{target}", f"{launcher}@{target}"],
                )
                return
            if scenario in ("pinned", "after-cutover"):
                PROMOTE.promote(directory, target, fetch, run, baseline=selected)
                self.assertEqual(tags[launcher], target)
            else:
                with self.assertRaisesRegex(
                    ValueError,
                    "backward" if scenario == "newer" else "pinned cutover baseline",
                ):
                    PROMOTE.promote(directory, target, fetch, run, baseline=selected)
            self.assertEqual(
                sum(command[1] == "dist-tag" for command in requests),
                int(scenario in ("pinned", "after-cutover")),
            )

    def test_candidate_order_uses_workflow_run_number_and_attempt(self):
        with mock.patch.dict(
            "os.environ",
            {
                "PREPARATION_WORKFLOW_ID": "17",
                "PREPARATION_RUN_NUMBER": "120",
                "PREPARATION_ATTEMPT": "2",
            },
        ):
            self.assertEqual(PROMOTE.candidate_order(), (17, 120, 2))
        with mock.patch.dict(
            "os.environ",
            {
                "PREPARATION_WORKFLOW_ID": "17",
                "PREPARATION_RUN_NUMBER": "9",
                "PREPARATION_ATTEMPT": "1",
            },
        ):
            self.assertLess(PROMOTE.candidate_order(), (17, 10, 1))

    def test_candidate_order_fails_closed_without_preparation_metadata(self):
        with (
            mock.patch.dict("os.environ", {}, clear=True),
            self.assertRaisesRegex(ValueError, "PREPARATION_WORKFLOW_ID"),
        ):
            PROMOTE.candidate_order()

    def test_exact_attempt_endpoints_may_omit_only_original_attempt(self):
        version = "0.0.0-unstable.202611251830.12345678901"
        cases = ((1, None, True), (1, 2, False), (2, None, False))
        with mock.patch.dict(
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
                            return Response(json.dumps(record).encode())

                        if accepted:
                            self.assertEqual(
                                PROMOTE.resolve_run_order(
                                    f"{version}.{attempt}", fetch
                                ),
                                (17, 120, attempt),
                            )
                        else:
                            with self.assertRaises(ValueError):
                                PROMOTE.resolve_run_order(f"{version}.{attempt}", fetch)

    def test_order_uses_original_npm_job_not_overall_conclusion(self):
        version = "0.0.0-unstable.202611251830.12345678901.1"
        with mock.patch.dict(
            "os.environ",
            {"GITHUB_REPOSITORY": "datamitsu/datamitsu", "GH_TOKEN": "test"},
        ):

            def fetch(url, timeout):
                return attempt_response(url)

            self.assertEqual(PROMOTE.resolve_run_order(version, fetch), (17, 120, 1))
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
                    PROMOTE.resolve_run_order(
                        version,
                        lambda url, timeout, r=result, a=attempt: attempt_response(
                            url, promotion=r, job_attempt=a
                        ),
                        reconciled=uniform,
                    )
            for result in ("failure", "cancelled"):
                with self.subTest(result=result, uniform=True):
                    self.assertEqual(
                        PROMOTE.resolve_run_order(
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
