import runpy
import unittest
from pathlib import Path
from unittest.mock import Mock, patch

A = runpy.run_path(str(Path(__file__).with_name("admit-release.py")))


class NpmEnvironmentTests(unittest.TestCase):
    def rule(self, pattern):
        return {
            "conditions": {"ref_name": {"include": [pattern], "exclude": []}},
            "rules": [
                {"type": key}
                for key in ("creation", "deletion", "non_fast_forward", "update")
            ],
        }

    def api(self, environments):
        api = Mock()

        def get(path):
            name, *suffix = path.removeprefix("environments/").split("/")
            if name not in environments:
                return {}
            if suffix:
                policies = environments[name]
                return {
                    "branch_policies": [
                        {"type": kind, "name": value} for kind, value in policies
                    ],
                    "total_count": len(policies),
                }
            return {
                "name": name,
                "deployment_branch_policy": {
                    "custom_branch_policies": True,
                    "protected_branches": False,
                },
            }

        api.get.side_effect = get
        return api

    def test_unstable_requires_npm_and_release_on_main_and_stable_tags(self):
        policy = [("branch", "main"), ("tag", "v*.*.*")]
        A["check_environments"](
            self.api({"npm": policy, "release": policy}),
            "unstable",
            [self.rule("refs/tags/v*.*.*")],
        )

    def test_unstable_refuses_missing_npm_environment(self):
        policy = [("branch", "main"), ("tag", "v*.*.*")]
        with self.assertRaisesRegex(ValueError, "environment npm is missing"):
            A["check_environments"](
                self.api({"release": policy}),
                "unstable",
                [self.rule("refs/tags/v*.*.*")],
            )

    def test_unstable_refuses_npm_branch_or_tag_expansion(self):
        release = [("branch", "main"), ("tag", "v*.*.*")]
        for npm in (
            [("branch", "*"), ("tag", "v*.*.*")],
            [("branch", "main"), ("tag", "*")],
        ):
            with (
                self.subTest(npm=npm),
                self.assertRaisesRegex(ValueError, "npm must admit exactly"),
            ):
                A["check_environments"](
                    self.api({"release": release, "npm": npm}),
                    "unstable",
                    [self.rule("refs/tags/v*.*.*")],
                )


class ProtectedDeployments(unittest.TestCase):
    def rule(self, pattern):
        return {
            "conditions": {"ref_name": {"include": [pattern], "exclude": []}},
            "rules": [
                {"type": key}
                for key in ("creation", "update", "deletion", "non_fast_forward")
            ],
        }

    def test_tag_admission_cannot_exceed_actual_protection(self):
        required = {"creation", "update", "deletion"}
        self.assertFalse(
            A["covered"]([self.rule("refs/tags/v*.*.*")], "refs/tags/v*", required)
        )
        self.assertTrue(
            A["covered"]([self.rule("refs/tags/v*")], "refs/tags/v*.*.*", required)
        )

    def test_preview_creation_bypass_cannot_also_cover_mutation(self):
        with self.assertRaisesRegex(ValueError, "separate creation and mutation"):
            A["check_preview"](
                Mock(),
                [self.rule("refs/tags/auto-prerelease/datamitsu/*")],
                "auto-prerelease/datamitsu/0.0.0-preview.202612012100.456.1",
            )


class MainPushCITests(unittest.TestCase):
    sha = "a" * 40

    def ci_run(self, status, conclusion=None):
        return {
            "id": 71,
            "run_attempt": 1,
            "head_sha": self.sha,
            "head_branch": "main",
            "event": "push",
            "path": ".github/workflows/pr-checks.yml",
            "head_repository": {"full_name": A["REPO"]},
            "status": status,
            "conclusion": conclusion,
        }

    def test_waits_for_same_ci_then_checks_every_required_job(self):
        jobs = [
            {"name": name, "head_sha": self.sha, "conclusion": "success"}
            for name in ("Test", "Lint", "Build Verification")
        ]
        for last in ("success", "skipped"):
            with self.subTest(last=last), patch("time.sleep"):
                api = Mock()
                api.pages.side_effect = [
                    [self.ci_run("queued")],
                    [self.ci_run("in_progress")],
                    [self.ci_run("completed", "success")],
                    [*jobs[:2], {**jobs[2], "conclusion": last}],
                ]
                if last == "success":
                    A["check_ci"](api, self.sha)
                else:
                    with self.assertRaisesRegex(ValueError, "Build Verification"):
                        A["check_ci"](api, self.sha)

    def test_refuses_unconfirmed_ci(self):
        active = self.ci_run("in_progress")
        for responses, timeout, message in (
            ([[]], 1, "missing"),
            ([[active, active]], 1, "ambiguous"),
            ([[active]], 0, "timed out"),
            ([[self.ci_run("completed", "failure")]], 1, "failure"),
            ([[active], [{**active, "run_attempt": 2}]], 1, "changed"),
        ):
            with (
                self.subTest(message=message),
                patch("time.sleep"),
                self.assertRaisesRegex(ValueError, message),
            ):
                api = Mock()
                api.pages.side_effect = responses
                A["check_ci"](api, self.sha, wait_seconds=timeout)


if __name__ == "__main__":
    unittest.main()
