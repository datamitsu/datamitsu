import importlib.util
import subprocess
import unittest
from pathlib import Path
from unittest.mock import patch

SCRIPT = Path(__file__).with_name("publish-prepared-images.py")
spec = importlib.util.spec_from_file_location("publish_prepared_images", SCRIPT)
if spec is None or spec.loader is None:
    raise ImportError(f"cannot load {SCRIPT}")
images = importlib.util.module_from_spec(spec)
spec.loader.exec_module(images)


class DestinationDigestTests(unittest.TestCase):
    repository = "ghcr.io/datamitsu/datamitsu-unstable"
    tag = "unstable-202611292309-46321762762-1"

    def test_quoted_skopeo_manifest_unknown_confirms_absence(self):
        stderr = rb'time="2026-11-30T02:31:53+03:00" level=fatal msg="Error parsing image name \"docker://ghcr.io/datamitsu/datamitsu-unstable:unstable-202611292309-46321762762-1\": reading manifest unstable-202611292309-46321762762-1 in ghcr.io/datamitsu/datamitsu-unstable: manifest unknown"'
        result = subprocess.CompletedProcess([], 2, b"", stderr + b"\n")
        with patch.object(images.subprocess, "run", return_value=result):
            self.assertIsNone(images.destination_digest(self.repository, self.tag))

    def test_unconfirmed_absence_blocks_publication_with_safe_diagnostic(self):
        for stderr, diagnostic in (
            (b"HTTP 404 from registry gateway", "HTTP 404"),
            (b"denied: access forbidden: manifest unknown", "denied"),
            (
                b"unauthorized: https://registry.invalid/?token=secret\r::error::injected",
                "unauthorized",
            ),
        ):
            with self.subTest(diagnostic=diagnostic):
                result = subprocess.CompletedProcess([], 2, b"", stderr)
                with (
                    patch.object(images.subprocess, "run", return_value=result),
                    self.assertRaisesRegex(ValueError, diagnostic) as caught,
                ):
                    images.destination_digest(self.repository, self.tag)
                message = str(caught.exception)
                self.assertNotIn("secret", message)
                self.assertNotIn("::error::", message)


class NonstablePromotionTests(unittest.TestCase):
    repository = "ghcr.io/datamitsu/datamitsu"
    plans = (
        ("0.0.0-preview.1.2", "source", "local", "sha256:" + "a" * 64, ()),
        ("0.0.0-preview.1.2-alpine", "source", "local", "sha256:" + "b" * 64, ()),
    )

    def test_older_preparation_retains_both_aliases(self):
        with (
            patch.object(
                images, "destination_digest", side_effect=["sha256:old", "sha256:old"]
            ),
            patch.object(images, "verified_nonstable_order", return_value=(7, 10, 2)),
        ):
            self.assertEqual(
                images.nonstable_promotions(
                    self.repository, self.plans, (7, 9, 99), "preview"
                ),
                [],
            )

    def test_newer_preparation_plans_only_nonstable_aliases(self):
        with patch.object(images, "destination_digest", side_effect=[None, None]):
            result = images.nonstable_promotions(
                self.repository, self.plans, (7, 11, 1), "preview"
            )
        self.assertEqual([item[1] for item in result], ["preview", "preview-alpine"])
        self.assertEqual([item[2] for item in result], [plan[3] for plan in self.plans])

    def test_equal_identity_with_different_bytes_fails_closed(self):
        with (
            patch.object(images, "destination_digest", return_value="sha256:old"),
            patch.object(images, "verified_nonstable_order", return_value=(7, 11, 1)),
            self.assertRaisesRegex(ValueError, "same preparation identity"),
        ):
            images.nonstable_promotions(
                self.repository, self.plans, (7, 11, 1), "preview"
            )

    def test_different_workflows_cannot_be_compared(self):
        with (
            patch.object(images, "destination_digest", return_value="sha256:old"),
            patch.object(images, "verified_nonstable_order", return_value=(8, 10, 1)),
            self.assertRaisesRegex(ValueError, "different workflows"),
        ):
            images.nonstable_promotions(
                self.repository, self.plans, (7, 11, 1), "preview"
            )

    def test_current_alias_requires_matching_immutable_tag(self):
        labels = {
            "org.opencontainers.image.version": "0.0.0-preview.202611251830.11.1",
            "com.datamitsu.preparation-run": "11",
            "com.datamitsu.preparation-run-number": "8",
            "com.datamitsu.preparation-workflow-id": "77",
            "com.datamitsu.preparation-attempt": "1",
        }
        with (
            patch.object(
                images,
                "run",
                return_value=images.json.dumps({"config": {"Labels": labels}}),
            ),
            patch.object(images, "destination_digest", return_value="sha256:different"),
            self.assertRaisesRegex(ValueError, "immutable tag"),
        ):
            images.verified_nonstable_order(self.repository, "sha256:current", "")

    def test_platform_metadata_must_agree(self):
        calls = []

        def inspect(*args):
            calls.append(args)
            run_id = "11" if "amd64" in args else "12"
            return images.json.dumps(
                {
                    "config": {
                        "Labels": {
                            "org.opencontainers.image.version": "0.0.0-preview.1.2",
                            "com.datamitsu.preparation-run": run_id,
                            "com.datamitsu.preparation-run-number": "7",
                            "com.datamitsu.preparation-workflow-id": "77",
                            "com.datamitsu.preparation-attempt": "1",
                        }
                    }
                }
            ).encode()

        with (
            patch.object(images, "run", side_effect=inspect),
            self.assertRaisesRegex(ValueError, "platform image metadata disagree"),
        ):
            images.preparation_order("oci-archive:image")
        self.assertEqual(len(calls), 2)

    def test_order_uses_workflow_then_run_number_and_attempt(self):
        labels = ("0.0.0-preview.202611251830.900.2", "900", "42", "77", "2")
        with patch.object(images, "metadata", return_value=labels):
            self.assertEqual(images.preparation_order("image"), (77, 42, 2))

    def test_version_identity_must_match_run_and_attempt(self):
        labels = ("0.0.0-preview.202611251830.900.2", "901", "42", "77", "2")
        with (
            patch.object(images, "metadata", return_value=labels),
            self.assertRaisesRegex(
                ValueError, "version and preparation labels disagree"
            ),
        ):
            images.preparation_order("image")

    def test_missing_legacy_metadata_requires_trusted_mapping(self):
        labels = ("0.0.0-preview.202611251830.900.2", "900", None, None, "2")
        with (
            patch.object(images, "metadata", return_value=labels),
            patch.object(
                images, "resolve_run_metadata", side_effect=ValueError("ambiguous")
            ),
            self.assertRaisesRegex(ValueError, "ambiguous"),
        ):
            images.preparation_order("image")

    def test_legacy_run_mapping_requires_a_successful_canonical_workflow(self):
        metadata = {
            "id": 900,
            "run_number": 42,
            "workflow_id": 77,
            "path": ".github/workflows/release.yml",
            "repository": {"full_name": "datamitsu/datamitsu"},
            "head_repository": {"full_name": "datamitsu/datamitsu"},
            "status": "completed",
            "conclusion": "success",
        }
        with (
            patch.dict("os.environ", {"GITHUB_REPOSITORY": "datamitsu/datamitsu"}),
            patch.object(images, "run", return_value=images.json.dumps(metadata)),
        ):
            self.assertEqual(images.resolve_run_metadata("900"), (77, 42))
        metadata["conclusion"] = "failure"
        with (
            patch.dict("os.environ", {"GITHUB_REPOSITORY": "datamitsu/datamitsu"}),
            patch.object(images, "run", return_value=images.json.dumps(metadata)),
            self.assertRaisesRegex(ValueError, "successful trusted release run"),
        ):
            images.resolve_run_metadata("900")


if __name__ == "__main__":
    unittest.main()
