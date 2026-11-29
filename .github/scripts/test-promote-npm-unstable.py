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
                    run_id = int(url.full_url.rsplit("/", 1)[1])
                    run_number = 120 if run_id == 12345678901 else 119
                    data = {
                        "id": run_id,
                        "run_number": run_number,
                        "workflow_id": 17,
                        "path": PROMOTE.PREPARATION_WORKFLOW_PATH,
                        "repository": {"full_name": "datamitsu/datamitsu"},
                        "head_repository": {"full_name": "datamitsu/datamitsu"},
                        "status": "completed",
                        "conclusion": "success",
                    }
                    return Response(json.dumps(data).encode())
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

    def test_legacy_resolution_rejects_failed_or_ambiguous_api_records(self):
        version = "0.0.0-preview.202611251830.12345678901.1"
        with (
            mock.patch.dict(
                "os.environ",
                {"GITHUB_REPOSITORY": "datamitsu/datamitsu", "GITHUB_TOKEN": "token"},
            ),
            mock.patch.object(PROMOTE, "CHECK") as check,
        ):
            for conclusion in ("failure", "success"):
                record = {
                    "id": 12345678901,
                    "path": PROMOTE.PREPARATION_WORKFLOW_PATH,
                    "repository": {"full_name": "datamitsu/datamitsu"},
                    "head_repository": {"full_name": "datamitsu/datamitsu"},
                    "conclusion": conclusion,
                    "workflow_id": 7,
                    "run_number": 20,
                }
                if conclusion == "success":
                    record["run_number"] = None
                opener = mock.MagicMock()
                opener.open.return_value.__enter__.return_value = io.BytesIO(
                    __import__("json").dumps(record).encode()
                )
                check.build_opener.return_value = opener
                with self.assertRaises(ValueError):
                    PROMOTE.resolve_run_order(version)


if __name__ == "__main__":
    unittest.main()
