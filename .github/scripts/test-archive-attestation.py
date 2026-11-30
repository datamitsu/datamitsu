import hashlib
import importlib.util
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace

SCRIPT = Path(__file__).with_name("verify-archive-attestation.py")
SPEC = importlib.util.spec_from_file_location("archive_attestation", SCRIPT)
if SPEC is None or SPEC.loader is None:
    raise ImportError(f"cannot load {SCRIPT.name}")
ATTEST = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(ATTEST)
VERSION = "1.2.3"
METADATA = {
    "repository": "datamitsu/datamitsu",
    "source_tag": "v1.2.3",
    "source_sha": "a" * 40,
    "run_id": "100",
    "producing_attempt": "1",
    "index_id": "42",
    "index_archive_digest": "sha256:" + "b" * 64,
}


def expected_archive_names():
    names = [
        f"datamitsu_{VERSION}_{platform}_{arch}.tar.gz"
        for arch in ("amd64", "arm64")
        for platform in ("linux", "darwin", "freebsd")
    ]
    names.extend(
        f"datamitsu_{VERSION}_windows_{arch}.zip" for arch in ("amd64", "arm64")
    )
    names.extend(
        f"datamitsu_{VERSION}_{platform}_{arch}{'.exe' if platform == 'windows' else ''}"
        for arch in ("amd64", "arm64")
        for platform in ("linux", "darwin", "freebsd", "windows")
    )
    names.extend(
        f"datamitsu_{VERSION}_{platform}_{arch}.sbom"
        for arch in ("amd64", "arm64")
        for platform in ("linux", "darwin", "freebsd", "windows")
    )
    names.extend(
        f"datamitsu_{VERSION}_linux_{arch}.{extension}"
        for arch in ("amd64", "arm64")
        for extension in ("deb", "rpm", "apk")
    )
    names.append(f"datamitsu_parsers_{VERSION}.wasm")
    return sorted(names)


class ArchiveAttestationTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.directory = Path(temporary.name)
        self.expected_names = expected_archive_names()
        self.subject_paths = {}
        for name in self.expected_names:
            path = self.directory / name
            if name.startswith(f"datamitsu_{VERSION}_") and not name.endswith(
                (".tar.gz", ".zip", ".sbom", ".deb", ".rpm", ".apk")
            ):
                _, _, platform, arch = name.split("_")
                extension = ".exe" if arch.endswith(".exe") else ""
                arch = arch.removesuffix(".exe")
                path = (
                    self.directory
                    / "binaries"
                    / f"datamitsu-{platform}_{arch}{extension}"
                )
                path.parent.mkdir(exist_ok=True)
            path.write_bytes(("fixture:" + name).encode())
            self.subject_paths[name] = path
        (self.directory / "parsers-oci.json").write_bytes(b"parser pin")
        (self.directory / f"datamitsu-{VERSION}.vsix").write_bytes(b"vsix")
        (self.directory / "checksums.txt").write_text(
            "".join(
                f"{hashlib.sha256(self.subject_paths[name].read_bytes()).hexdigest()}  {name}\n"
                for name in self.expected_names
            )
        )

    def statement(self, metadata=METADATA, signing_attempt="2"):
        subjects = ATTEST.recompute_subjects(self.directory, VERSION)
        return {
            "_type": "https://in-toto.io/Statement/v1",
            "predicateType": ATTEST.PREDICATE_TYPE,
            "subject": [
                {"name": name, "digest": {"sha256": digest}}
                for name, digest in subjects.items()
            ],
            "predicate": ATTEST.build_predicate(metadata, signing_attempt),
        }

    def test_prepare_rehashes_exact_subject_set_and_binds_preparation(self):
        checksums = self.directory / "attested-checksums.txt"
        predicate = self.directory / "predicate.json"
        result = ATTEST.prepare(
            self.directory,
            VERSION,
            METADATA,
            signing_attempt="2",
            output_checksums=checksums,
            output_predicate=predicate,
        )
        self.assertEqual(len(result), 31)
        self.assertEqual(list(result), self.expected_names)
        self.assertEqual(
            {row.split("  ", 1)[1] for row in checksums.read_text().splitlines()},
            set(self.expected_names),
        )
        self.assertEqual(
            json.loads(predicate.read_text()), self.statement()["predicate"]
        )

    def test_cli_prepare_uses_trusted_asset_plan_paths(self):
        checksums = self.directory / "cli-subjects.txt"
        predicate = self.directory / "cli-predicate.json"
        command = [
            sys.executable,
            str(SCRIPT),
            "prepare",
            str(self.directory),
            VERSION,
            "--repository",
            METADATA["repository"],
            "--source-tag",
            METADATA["source_tag"],
            "--source-sha",
            METADATA["source_sha"],
            "--run-id",
            METADATA["run_id"],
            "--producing-attempt",
            METADATA["producing_attempt"],
            "--index-id",
            METADATA["index_id"],
            "--index-archive-digest",
            METADATA["index_archive_digest"],
            "--signing-attempt",
            "2",
            "--output-checksums",
            str(checksums),
            "--output-predicate",
            str(predicate),
        ]
        result = subprocess.run(command, check=True, capture_output=True, text=True)
        self.assertEqual(len(json.loads(result.stdout)["subjects"]), 31)
        binary = next(
            name for name in self.expected_names if name.endswith("_linux_amd64")
        )
        path = ATTEST.expected_subjects(self.directory, VERSION)[binary]
        self.assertEqual(path.parent.name, "binaries")
        self.assertNotEqual(path.name, binary)

    def test_proof_verifies_all_exact_subjects_and_original_index_link(self):
        statement = self.statement()
        statement["subject"].reverse()
        output = json.dumps([{"verificationResult": {"statement": statement}}])
        commands = []

        def run(args, **kwargs):
            commands.append(args)
            self.assertTrue(kwargs["check"])
            return SimpleNamespace(stdout=output)

        self.assertEqual(
            ATTEST.verify(self.directory, VERSION, METADATA, run=run),
            self.expected_names,
        )
        self.assertEqual(len(commands), 1)
        self.assertIn("--source-ref", commands[0])
        self.assertIn("refs/tags/v1.2.3", commands[0])

    def test_exact_original_index_is_selected_in_either_result_order(self):
        matching = self.statement()
        other_index = {**METADATA, "index_id": "43"}
        unrelated = self.statement(metadata=other_index)

        for records in ([unrelated, matching], [matching, unrelated]):
            with self.subTest(
                first_index=records[0]["predicate"]["buildDefinition"][
                    "externalParameters"
                ]["preparation"]["index_id"]
            ):
                output = json.dumps(
                    [
                        {"verificationResult": {"statement": statement}}
                        for statement in records
                    ]
                )
                verified = ATTEST.verify(
                    self.directory,
                    VERSION,
                    METADATA,
                    run=lambda *_args, output=output, **_kwargs: SimpleNamespace(
                        stdout=output
                    ),
                )
                self.assertEqual(verified, self.expected_names)

    def test_same_preparation_with_later_signing_attempt_is_accepted(self):
        first = self.statement(signing_attempt="2")
        retry = self.statement(signing_attempt="3")
        output = json.dumps(
            [
                {"verificationResult": {"statement": retry}},
                {"verificationResult": {"statement": first}},
            ]
        )
        self.assertEqual(
            ATTEST.verify(
                self.directory,
                VERSION,
                METADATA,
                run=lambda *_args, **_kwargs: SimpleNamespace(stdout=output),
            ),
            self.expected_names,
        )

    def test_all_malformed_results_fail_closed(self):
        output = json.dumps([{}, {"verificationResult": {"statement": None}}, None])
        with self.assertRaisesRegex(ValueError, "attestation is missing or invalid"):
            ATTEST.verify(
                self.directory,
                VERSION,
                METADATA,
                run=lambda *_args, **_kwargs: SimpleNamespace(stdout=output),
            )

    def test_duplicate_attested_subject_is_rejected(self):
        statement = self.statement()
        statement["subject"].append(statement["subject"][0])
        output = json.dumps([{"verificationResult": {"statement": statement}}])
        with self.assertRaisesRegex(ValueError, "does not match exact preparation"):
            ATTEST.verify(
                self.directory,
                VERSION,
                METADATA,
                run=lambda *_args, **_kwargs: SimpleNamespace(stdout=output),
            )

    def test_delivery_byte_change_fails_before_proof_lookup(self):
        self.subject_paths[self.expected_names[0]].write_bytes(b"changed")
        with self.assertRaisesRegex(ValueError, "checksum"):
            ATTEST.verify(
                self.directory,
                VERSION,
                METADATA,
                run=lambda *_args, **_kwargs: self.fail("must not query proof"),
            )

    def test_wrong_preparation_proof_is_rejected(self):
        statement = self.statement()
        statement["predicate"]["buildDefinition"]["externalParameters"]["preparation"][
            "index_id"
        ] = "43"
        output = json.dumps([{"verificationResult": {"statement": statement}}])
        with self.assertRaisesRegex(ValueError, "does not match exact preparation"):
            ATTEST.verify(
                self.directory,
                VERSION,
                METADATA,
                run=lambda *_args, **_kwargs: SimpleNamespace(stdout=output),
            )

    def test_missing_legacy_proof_has_explicit_cutover_diagnostic(self):
        with self.assertRaisesRegex(
            ValueError,
            "Legacy indexes need an explicitly approved legacy recovery path",
        ):
            ATTEST.verify(
                self.directory,
                VERSION,
                METADATA,
                run=lambda *_args, **_kwargs: (_ for _ in ()).throw(
                    subprocess.CalledProcessError(1, "gh attestation verify")
                ),
            )


if __name__ == "__main__":
    unittest.main()
