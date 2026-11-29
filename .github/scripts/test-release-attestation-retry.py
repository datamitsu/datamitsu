import base64
import hashlib
import io
import json
import runpy
import subprocess
import sys
import tempfile
import unittest
from contextlib import nullcontext
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch
from zipfile import ZipFile

# cspell:ignore dsse

SCRIPTS = Path(__file__).resolve().parent
FETCH = runpy.run_path(str(SCRIPTS / "fetch-npm-provenance.py"))["fetch"]
NPM = runpy.run_path(str(SCRIPTS / "check-npm-release.py"))
REPO = "datamitsu/datamitsu"
REPO_URL = f"https://github.com/{REPO}"
TAG = "v1.2.3-rc.1"
REF = f"refs/tags/{TAG}"
SHA = "a" * 40
RUN = "100"
INDEX = "42"


def archive(name, value):
    output = io.BytesIO()
    with ZipFile(output, "w") as bundle:
        bundle.writestr(name, json.dumps(value))
    return output.getvalue()


def digest(raw):
    return "sha256:" + hashlib.sha256(raw).hexdigest()


class AttestationRetryTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name).resolve()
        self.npm = self.root / "npm"
        self.npm.mkdir()
        self.proofs = self.root / "proofs"
        self.payloads = {
            "release": {"id": "1", "archive_digest": "sha256:" + "b" * 64},
            "vsix": {"id": "2", "archive_digest": "sha256:" + "c" * 64},
        }
        self.index = archive(
            "release-artifact-index.json",
            {
                "run_id": RUN,
                "mode": "tag",
                "release_tag": TAG,
                "source_tag": TAG,
                "version": TAG[1:],
                "github_release": True,
                "source_sha": SHA,
                "preparation_attempt": "1",
                "producing_attempt": "1",
                "artifacts": self.payloads,
            },
        )
        self.metadata = []
        self.bundles = {}
        for id_, name in enumerate(NPM["archive_names"](), start=100):
            package = self.npm / name
            data = name.encode()
            package.write_bytes(data)
            attempt = "2" if name == "datamitsu.tgz" else "1"
            statement = {
                "_type": "https://in-toto.io/Statement/v1",
                "predicateType": "https://slsa.dev/provenance/v1",
                "subject": [
                    {
                        "name": f"pkg:npm/%40datamitsu/{package.stem}@{TAG[1:]}",
                        "digest": {"sha512": hashlib.sha512(data).hexdigest()},
                    }
                ],
                "predicate": {
                    "buildDefinition": {
                        "buildType": "https://slsa-framework.github.io/github-actions-buildtypes/workflow/v1",
                        "externalParameters": {
                            "workflow": {
                                "repository": REPO_URL,
                                "ref": REF,
                                "path": ".github/workflows/release.yml",
                            },
                            "preparation": {
                                "index_id": INDEX,
                                "index_archive_digest": digest(self.index),
                            },
                        },
                        "resolvedDependencies": [
                            {
                                "uri": f"git+{REPO_URL}@{REF}",
                                "digest": {"gitCommit": SHA},
                            }
                        ],
                    },
                    "runDetails": {
                        "metadata": {
                            "invocationId": f"{REPO_URL}/actions/runs/{RUN}/attempts/{attempt}"
                        }
                    },
                },
            }
            raw = archive(
                f"{package.stem}.sigstore.json",
                {
                    "dsseEnvelope": {
                        "payloadType": "application/vnd.in-toto+json",
                        "payload": base64.b64encode(
                            json.dumps(statement).encode()
                        ).decode(),
                    }
                },
            )
            self.bundles[id_] = raw
            self.metadata.append(
                {
                    "id": id_,
                    "name": f"npm-provenance-{INDEX}-{attempt}-{package.stem}",
                    "expired": False,
                    "digest": digest(raw),
                    "size_in_bytes": len(raw),
                }
            )

    def validate_index(
        self,
        build_conclusion,
        *,
        index_value=None,
        run_fields=None,
        build_name="Prepare release artifacts",
        route=None,
    ):
        def write(name, data):
            path = self.root / name
            path.write_text(json.dumps(data))
            return str(path)

        data = (
            self.index
            if index_value is None
            else archive("release-artifact-index.json", index_value)
        )
        index = self.root / "index.zip"
        index.write_bytes(data)
        run = write(
            "run.json",
            {
                "id": int(RUN),
                "path": ".github/workflows/release.yml",
                "head_sha": SHA,
                "event": "push",
                "run_attempt": 1,
                "status": "completed",
                "conclusion": "failure",
                **(run_fields or {}),
            },
        )
        jobs = write(
            "jobs.json",
            [
                {
                    "jobs": [
                        {
                            "name": build_name,
                            "run_id": int(RUN),
                            "head_sha": SHA,
                            "run_attempt": 1,
                            "status": "completed",
                            "conclusion": build_conclusion,
                        }
                    ]
                }
            ],
        )
        artifacts = write(
            "artifacts.json",
            {
                "artifacts": [
                    {
                        "name": "release-artifact-index-attempt-1",
                        "id": int(INDEX),
                        "digest": digest(data),
                        "expired": False,
                    },
                    *[
                        {
                            "name": f"{prefix}-attempt-1",
                            "id": int(self.payloads[kind]["id"]),
                            "digest": self.payloads[kind]["archive_digest"],
                            "expired": False,
                        }
                        for kind, prefix in (
                            ("release", "release-artifacts"),
                            ("vsix", "vsix"),
                        )
                    ],
                ]
            },
        )
        return subprocess.run(
            [
                sys.executable,
                str(SCRIPTS / "verify-release-index.py"),
                "--run-id",
                RUN,
                "--index-id",
                INDEX,
                "--archive-digest",
                digest(data),
                *(route if route is not None else ["--trigger-tag", TAG]),
                "--archive",
                str(index),
                "--run-metadata",
                run,
                "--job-metadata",
                jobs,
                "--artifact-metadata",
                artifacts,
            ],
            check=False,
            capture_output=True,
            text=True,
        )

    def fetch_proofs(self):
        def open_bundle(args, **_kwargs):
            id_ = int(args[-1].split("/")[-2])
            process = SimpleNamespace(
                stdout=io.BytesIO(self.bundles[id_]), wait=lambda: 0
            )
            return nullcontext(process)

        with (
            patch.object(
                subprocess,
                "check_output",
                return_value=json.dumps([{"artifacts": self.metadata}]).encode(),
            ),
            patch.object(subprocess, "Popen", side_effect=open_bundle),
        ):
            FETCH(self.npm, self.proofs, RUN, "1", INDEX)

    def validate_proofs(self, *, index_id=INDEX):
        options = SimpleNamespace(
            repository=REPO,
            source_sha=SHA,
            source_ref=REF,
            source_run=RUN,
            producing_attempt="1",
            index_id=index_id,
            index_archive_digest=digest(self.index),
            provenance_dir=self.proofs,
        )
        return NPM["verify_provenance"](
            self.npm, TAG[1:], options, run=lambda *_args, **_kwargs: None
        )

    def test_failed_signing_attempt_reuses_successful_build_and_eight_proofs(self):
        result = self.validate_index("success")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout)["artifacts"], self.payloads)
        self.fetch_proofs()
        self.assertEqual(self.validate_proofs(), NPM["archive_names"]())

    def test_failed_build_cannot_use_its_uploaded_index(self):
        result = self.validate_index("failure")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("release build did not succeed", result.stderr)

    def test_preparation_run_number_matches_trusted_run_metadata(self):
        index = {
            "run_id": RUN,
            "run_number": "17",
            "workflow_id": "24",
            "oci_alias_policy": "ordered-v2",
            "mode": "tag",
            "release_tag": TAG,
            "source_tag": TAG,
            "version": TAG[1:],
            "github_release": True,
            "source_sha": SHA,
            "preparation_attempt": "1",
            "producing_attempt": "1",
            "artifacts": self.payloads,
        }
        result = self.validate_index(
            "success",
            index_value=index,
            run_fields={"run_number": 17, "workflow_id": 24},
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        mismatched = self.validate_index(
            "success", index_value=index, run_fields={"run_number": 18}
        )
        self.assertNotEqual(mismatched.returncode, 0)
        self.assertIn("does not match the preparation run number", mismatched.stderr)
        wrong_workflow = self.validate_index(
            "success",
            index_value=index,
            run_fields={"run_number": 17, "workflow_id": 25},
        )
        self.assertNotEqual(wrong_workflow.returncode, 0)
        self.assertIn(
            "does not match the preparation workflow ID", wrong_workflow.stderr
        )

    def test_unstable_index_matches_independent_build_identity(self):
        source = "b" * 40
        index = {
            "run_id": RUN,
            "mode": "unstable",
            "release_tag": f"unstable-{RUN}-1",
            "version": f"0.0.0-unstable.{RUN}.1",
            "github_release": False,
            "source_sha": source,
            "workflow_sha": SHA,
            "preparation_attempt": "1",
            "producing_attempt": "1",
            "artifacts": self.payloads,
        }
        route = [
            "--publish-mode",
            "unstable",
            "--trusted-dispatch-sha",
            SHA,
        ]
        name = f"Prepare unstable release artifacts [{source}]"
        run_fields = {"event": "workflow_dispatch", "conclusion": "success"}
        for label, overrides, job, dispatch, arguments, error in (
            ("independent source", {}, name, {}, route, None),
            (
                "timestamped identity",
                {
                    "release_tag": f"unstable-202611251830-{RUN}-1",
                    "version": f"0.0.0-unstable.202611251830.{RUN}.1",
                },
                name,
                {},
                route,
                None,
            ),
            (
                "mismatched timestamp",
                {"release_tag": f"unstable-202611251830-{RUN}-1"},
                name,
                {},
                route,
                "incorrect manual release version",
            ),
            (
                "index claims another source",
                {"source_sha": SHA},
                name,
                {},
                route,
                "mismatched release build",
            ),
            (
                "index claims another workflow",
                {"workflow_sha": source},
                name,
                {},
                route,
                "trusted dispatch SHA",
            ),
            (
                "unstable index requests GitHub publication",
                {"github_release": True},
                name,
                {},
                route,
                "GitHub destination does not match the preparation mode",
            ),
            ("unauthorized workflow", {}, name, {}, route[:-2], "trusted dispatch SHA"),
            (
                "failed preparation",
                {},
                name,
                {"conclusion": "failure"},
                route,
                "successful preparation attempt",
            ),
            (
                "manual prerelease route",
                {},
                name,
                {},
                ["--publish-mode", "prerelease", *route[2:]],
                "does not match the index mode",
            ),
        ):
            with self.subTest(label=label):
                result = self.validate_index(
                    "success",
                    index_value={**index, **overrides},
                    run_fields={**run_fields, **dispatch},
                    build_name=job,
                    route=arguments,
                )
                if error is None:
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertEqual(json.loads(result.stdout)["source_sha"], source)
                else:
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn(error, result.stderr)

    def test_manual_prerelease_requires_github_destination(self):
        index = {
            "run_id": RUN,
            "mode": "prerelease",
            "release_tag": f"preview-202611251830-{RUN}-1",
            "version": f"0.0.0-preview.202611251830.{RUN}.1",
            "source_tag": f"auto-prerelease/datamitsu/0.0.0-preview.202611251830.{RUN}.1",
            "source_sha": SHA,
            "preparation_attempt": "1",
            "producing_attempt": "1",
            "artifacts": self.payloads,
        }
        for label, github_release, source_tag, error in (
            ("valid source tag", True, index["source_tag"], None),
            (
                "missing requested GitHub destination",
                False,
                index["source_tag"],
                "GitHub destination does not match the preparation mode",
            ),
            (
                "source tag names another version",
                True,
                "auto-prerelease/datamitsu/0.0.0-preview.202611251830.999.1",
                "incorrect generated prerelease source tag",
            ),
        ):
            with self.subTest(label=label):
                result = self.validate_index(
                    "success",
                    index_value={
                        **index,
                        "github_release": github_release,
                        "source_tag": source_tag,
                    },
                    run_fields={"event": "workflow_dispatch", "conclusion": "success"},
                    route=["--publish-mode", "prerelease"],
                )
                if error is None:
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertEqual(
                        json.loads(result.stdout)["source_tag"], source_tag
                    )
                else:
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn(error, result.stderr)

    def test_automatic_prerelease_requires_trusted_producer_marker(self):
        index = {
            "run_id": RUN,
            "mode": "prerelease",
            "release_tag": f"unstable-{RUN}-1",
            "version": f"0.0.0-unstable.{RUN}.1",
            "source_sha": SHA,
            "workflow_sha": SHA,
            "github_release": True,
            "preparation_attempt": "1",
            "producing_attempt": "1",
            "artifacts": self.payloads,
        }
        marker = "Prepare prerelease for publication"
        for label, job, override, error in (
            ("trusted preparation", marker, {}, None),
            (
                "wrong mode prefix",
                marker,
                {
                    "release_tag": f"unstable-202611251830-{RUN}-1",
                    "version": f"0.0.0-unstable.202611251830.{RUN}.1",
                },
                "incorrect manual release tag for mode",
            ),
            (
                "manual-only preparation",
                "Prepare release artifacts",
                {},
                "mismatched release build",
            ),
            (
                "wrong workflow revision",
                marker,
                {"workflow_sha": "b" * 40},
                "trusted dispatch SHA",
            ),
            (
                "wrong product revision",
                marker,
                {"source_sha": "b" * 40},
                "index does not match run identity",
            ),
        ):
            with self.subTest(label=label):
                result = self.validate_index(
                    "success",
                    index_value={**index, **override},
                    run_fields={"event": "workflow_dispatch", "conclusion": "success"},
                    build_name=job,
                    route=[
                        "--publish-mode",
                        "prerelease",
                        "--trusted-dispatch-sha",
                        SHA,
                    ],
                )
                if error is None:
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertIs(json.loads(result.stdout)["github_release"], True)
                else:
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn(error, result.stderr)

    def test_same_bytes_on_another_index_are_not_accepted(self):
        self.fetch_proofs()
        with self.assertRaisesRegex(ValueError, "preparation index does not match"):
            self.validate_proofs(index_id="43")

    def test_duplicate_bundle_is_not_resolved_by_picking_the_latest(self):
        self.metadata.append(
            {**self.metadata[-1], "name": f"npm-provenance-{INDEX}-3-datamitsu"}
        )
        with self.assertRaisesRegex(ValueError, "ambiguous npm provenance"):
            self.fetch_proofs()

    def test_signing_attempt_must_match_artifact_label(self):
        self.metadata[-1]["name"] = f"npm-provenance-{INDEX}-1-datamitsu"
        self.fetch_proofs()
        with self.assertRaisesRegex(
            ValueError, "provenance run or attempt does not match"
        ):
            self.validate_proofs()


if __name__ == "__main__":
    unittest.main()
