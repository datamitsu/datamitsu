import base64
import hashlib
import io
import json
import runpy
import subprocess
import sys
import tempfile
import unittest

# cspell:ignore dsse
import urllib.parse
from contextlib import nullcontext
from email.message import Message
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch
from zipfile import ZipFile

SCRIPTS = Path(__file__).resolve().parent
FETCH = runpy.run_path(str(SCRIPTS / "fetch-npm-provenance.py"))["fetch"]
NPM = runpy.run_path(str(SCRIPTS / "check-npm-release.py"))
RECOVER = runpy.run_path(str(SCRIPTS / "recover-npm-provenance.py"))["recover"]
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
        self.metadata: list[dict[str, object]] = []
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

    def recovery_options(self, output):
        return SimpleNamespace(
            repository=REPO,
            source_sha=SHA,
            source_ref=REF,
            source_run=RUN,
            producing_attempt="1",
            index_id=INDEX,
            index_archive_digest=digest(self.index),
            provenance_dir=output,
        )

    def recovery_apis(self, artifacts, jobs):
        def check_output(args):
            endpoint = args[-1]
            if endpoint.endswith(f"/runs/{RUN}/artifacts?per_page=100"):
                return json.dumps(
                    [{"total_count": len(artifacts), "artifacts": artifacts}]
                ).encode()
            attempt = endpoint.split("/attempts/")[-1].split("/", 1)[0]
            if endpoint.endswith("/jobs?per_page=100"):
                entries = jobs.get(attempt, [])
                return json.dumps(
                    [{"total_count": len(entries), "jobs": entries}]
                ).encode()
            raise AssertionError(f"unexpected API request: {args!r}")

        return check_output

    def test_retry_signs_only_when_original_attestation_step_was_skipped(self):
        package = "datamitsu.tgz"
        claim = {"name": f"npm-provenance-claim-{INDEX}-datamitsu"}
        job = {
            "name": "Attest tagged npm package (datamitsu)",
            "run_attempt": 1,
            "status": "completed",
            "conclusion": "failure",
            "steps": [
                {
                    "name": "Create npm provenance attestation",
                    "status": "completed",
                    "conclusion": "skipped",
                }
            ],
        }
        output = self.root / "safe-retry"
        result = RECOVER(
            self.npm,
            output,
            RUN,
            "2",
            "1",
            INDEX,
            package,
            TAG[1:],
            self.recovery_options(output),
            check_output=self.recovery_apis([claim], {"1": [job]}),
        )
        self.assertEqual(result, {"action": "sign", "claim_exists": True})

    def test_retry_reuses_verified_saved_bundle_without_signing_again(self):
        package = "datamitsu.tgz"
        signing_attempt = "2"
        bundle_name = f"{Path(package).stem}.sigstore.json"
        metadata: list[dict[str, object]] = self.metadata
        bundle_id = next(
            entry["id"]
            for entry in metadata
            if entry.get("name")
            == f"npm-provenance-{INDEX}-{signing_attempt}-{Path(package).stem}"
        )
        if not isinstance(bundle_id, int):
            raise TypeError("provenance artifact id is not an integer")
        with ZipFile(io.BytesIO(self.bundles[bundle_id])) as source:
            bundle = json.loads(source.read(bundle_name))
        raw = archive(bundle_name, bundle)
        artifact = {
            "id": 800,
            "name": f"npm-provenance-{INDEX}-{signing_attempt}-{Path(package).stem}",
            "expired": False,
            "digest": digest(raw),
            "size_in_bytes": len(raw),
        }

        def open_artifact(_args, **_kwargs):
            return nullcontext(SimpleNamespace(stdout=io.BytesIO(raw), wait=lambda: 0))

        output = self.root / "reuse-bundle"
        result = RECOVER(
            self.npm,
            output,
            RUN,
            "2",
            "1",
            INDEX,
            package,
            TAG[1:],
            self.recovery_options(output),
            check_output=self.recovery_apis([artifact], {}),
            popen=open_artifact,
            run=lambda *_args, **_kwargs: None,
        )
        self.assertEqual(
            result,
            {
                "action": "reuse",
                "signing_attempt": signing_attempt,
                "upload_bundle": False,
            },
        )
        self.assertTrue((output / bundle_name).is_file())

    def test_new_index_attempt_has_no_prior_signer_history(self):
        package = "datamitsu.tgz"
        output = self.root / "new-index"
        calls = []

        def check_output(args):
            calls.append(args[-1])
            return json.dumps([{"total_count": 0, "artifacts": []}]).encode()

        result = RECOVER(
            self.npm,
            output,
            RUN,
            "2",
            "2",
            INDEX,
            package,
            TAG[1:],
            self.recovery_options(output),
            check_output=check_output,
        )
        self.assertEqual(result, {"action": "sign", "claim_exists": False})
        self.assertEqual(len(calls), 1)
        self.assertIn("/runs/100/artifacts", calls[0])

    def test_unknown_signature_outcome_holds_without_resigning(self):
        package = "datamitsu.tgz"
        claim = {"name": f"npm-provenance-claim-{INDEX}-datamitsu"}
        job = {
            "name": "Attest tagged npm package (datamitsu)",
            "run_attempt": 1,
            "status": "completed",
            "conclusion": "failure",
            "steps": [
                {
                    "name": "Create npm provenance attestation",
                    "status": "completed",
                    "conclusion": "failure",
                }
            ],
        }
        commands = []

        def run(args, **_kwargs):
            commands.append(args)
            self.assertEqual(args[1:3], ["attestation", "verify"])
            return SimpleNamespace(stdout="[]")

        output = self.root / "held"
        with self.assertRaisesRegex(
            ValueError, "signing outcome is unknown and must not be retried"
        ):
            RECOVER(
                self.npm,
                output,
                RUN,
                "2",
                "1",
                INDEX,
                package,
                TAG[1:],
                self.recovery_options(output),
                check_output=self.recovery_apis([claim], {"1": [job]}),
                run=run,
            )
        self.assertEqual(len(commands), 1)

    def test_retry_reuses_structured_verified_original_bundle(self):
        package = "datamitsu.tgz"
        bundle_name = f"{Path(package).stem}.sigstore.json"
        bundle_id = next(
            entry["id"]
            for entry in self.metadata
            if isinstance((name := entry.get("name")), str)
            and name.endswith(f"-{Path(package).stem}")
        )
        if not isinstance(bundle_id, int):
            raise TypeError("provenance artifact id is not an integer")
        with ZipFile(io.BytesIO(self.bundles[bundle_id])) as source:
            bundle = json.loads(source.read(bundle_name))
        statement = json.loads(
            base64.b64decode(bundle["dsseEnvelope"]["payload"], validate=True)
        )
        claim = {"name": f"npm-provenance-claim-{INDEX}-datamitsu"}
        job = {
            "name": "Attest tagged npm package (datamitsu)",
            "run_attempt": 1,
            "status": "completed",
            "conclusion": "failure",
            "steps": [
                {
                    "name": "Create npm provenance attestation",
                    "status": "completed",
                    "conclusion": "success",
                }
            ],
        }
        commands = []

        def run(args, **kwargs):
            commands.append(args)
            if args[1:3] != ["attestation", "verify"]:
                raise AssertionError(f"unexpected command: {args!r}")
            for flag in (
                "--digest-alg",
                "--signer-workflow",
                "--signer-digest",
                "--source-ref",
                "--source-digest",
                "--predicate-type",
                "--limit",
                "--format",
            ):
                self.assertIn(flag, args)
            return SimpleNamespace(
                stdout=json.dumps(
                    [
                        {
                            "attestation": {"bundle": bundle},
                            "verificationResult": {"statement": statement},
                        }
                    ]
                )
            )

        output = self.root / "recovered-bundle"
        result = RECOVER(
            self.npm,
            output,
            RUN,
            "2",
            "1",
            INDEX,
            package,
            TAG[1:],
            self.recovery_options(output),
            check_output=self.recovery_apis([claim], {"1": [job]}),
            run=run,
        )
        self.assertEqual(
            result, {"action": "reuse", "signing_attempt": "2", "upload_bundle": True}
        )
        self.assertEqual(len(commands), 1)
        self.assertTrue((output / bundle_name).is_file())

    def test_recovery_cli_entrypoint_loads_offline(self):
        result = subprocess.run(
            [sys.executable, str(SCRIPTS / "recover-npm-provenance.py"), "--help"],
            check=True,
            capture_output=True,
            text=True,
        )
        self.assertIn("current_attempt", result.stdout)
        self.assertIn("--index-archive-digest", result.stdout)

    def test_tagged_upload_uses_only_verified_provenance_file(self):
        npm_dir = self.npm
        self.fetch_proofs()
        calls = []

        def registry(url, **_kwargs):
            name, version = url.rsplit("/", 2)[-2:]
            archive_path = npm_dir / (
                urllib.parse.unquote(name).split("/")[-1] + ".tgz"
            )
            raw = archive_path.read_bytes()
            return io.BytesIO(
                json.dumps(
                    {
                        "name": "@datamitsu/" + archive_path.stem,
                        "version": version,
                        "dist": {
                            "integrity": "sha512-"
                            + base64.b64encode(hashlib.sha512(raw).digest()).decode()
                        },
                    }
                ).encode()
            )

        # All versions start absent; subsequent reads report exact prepared bytes.
        class FakeFetch:
            published = False

            def __call__(self, url, **kwargs):
                if not self.published:
                    from urllib.error import HTTPError

                    raise HTTPError(url, 404, "missing", Message(), io.BytesIO())
                return registry(url, **kwargs)

        fetch = FakeFetch()

        def publish(argv, *, cwd, check):
            calls.append((argv, cwd, check))
            fetch.published = True

        proof_checks = []

        def verify(*_args, **_kwargs):
            proof_checks.append(True)
            return NPM["archive_names"]()

        with patch.dict(
            NPM["upload_missing"].__globals__, {"verify_provenance": verify}
        ):
            result = NPM["upload_missing"](
                self.npm,
                TAG[1:],
                fetch=fetch,
                run=publish,
                provenance=SimpleNamespace(
                    repository=REPO,
                    source_sha=SHA,
                    source_ref=REF,
                    source_run=RUN,
                    producing_attempt="1",
                    index_id=INDEX,
                    index_archive_digest=digest(self.index),
                    provenance_dir=self.proofs,
                ),
            )
        self.assertEqual(len(calls), len(NPM["archive_names"]()))
        for argv, cwd, check in calls:
            self.assertIn("--provenance-file", argv)
            self.assertNotIn("--provenance=false", argv)
            self.assertNotEqual(cwd, str(Path.cwd().resolve()))
            self.assertTrue(check)
        self.assertEqual(proof_checks, [True])
        self.assertEqual(result["verified"], NPM["archive_names"]())

    def test_unstable_upload_disables_automatic_provenance(self):
        version = "0.0.0-unstable.202611301234.100.1"
        calls = []
        npm_dir = self.npm

        class FakeFetch:
            published = False

            def __call__(self, url, **_kwargs):
                from urllib.error import HTTPError

                if not self.published:
                    raise HTTPError(url, 404, "missing", Message(), io.BytesIO())
                name = urllib.parse.unquote(url.rsplit("/", 2)[-2])
                archive_path = npm_dir / (name.split("/")[-1] + ".tgz")
                raw = archive_path.read_bytes()
                return io.BytesIO(
                    json.dumps(
                        {
                            "name": "@datamitsu/" + archive_path.stem,
                            "version": version,
                            "dist": {
                                "integrity": "sha512-"
                                + base64.b64encode(
                                    hashlib.sha512(raw).digest()
                                ).decode()
                            },
                        }
                    ).encode()
                )

        fetch = FakeFetch()

        def publish(argv, **kwargs):
            calls.append(argv)
            fetch.published = True

        NPM["upload_missing"](self.npm, version, fetch=fetch, run=publish)
        self.assertEqual(len(calls), len(NPM["archive_names"]()))
        for argv in calls:
            self.assertIn("--provenance=false", argv)
            self.assertNotIn("--provenance-file", argv)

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
