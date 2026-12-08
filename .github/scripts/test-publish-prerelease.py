import hashlib
import importlib.util
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

# cspell:ignore Ftags

SCRIPT = Path(__file__).with_name("publish-prerelease.py")
SPEC = importlib.util.spec_from_file_location("publish_prerelease", SCRIPT)
if SPEC is None or SPEC.loader is None:
    raise ImportError(f"cannot load {SCRIPT.name}")
PUBLISH = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(PUBLISH)


class Result:
    def __init__(self, stdout=""):
        self.stdout = stdout


class PublishTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        self.version = "0.0.0-preview.12345678901.2"
        self.tag = f"auto-prerelease/datamitsu/{self.version}"
        self.sha = "a" * 40
        names = [
            f"datamitsu_{self.version}_{os}_{arch}.tar.gz"
            for arch in ("amd64", "arm64")
            for os in ("linux", "darwin", "freebsd")
        ]
        names += [
            f"datamitsu_{self.version}_windows_{arch}.zip"
            for arch in ("amd64", "arm64")
        ]
        names += [
            "checksums.txt",
            "checksums.txt.sigstore.json",
            f"datamitsu_parsers_{self.version}.wasm",
            "parsers-oci.json",
        ]
        for name in names:
            (self.directory / name).write_bytes(("contents:" + name).encode())
        (self.directory / "checksums.txt").write_text(
            "".join(
                f"{hashlib.sha256((self.directory / name).read_bytes()).hexdigest()}  {name}\n"
                for name in names
                if name.endswith((".tar.gz", ".zip", ".wasm"))
            )
        )
        PUBLISH.asset_plan(
            self.directory, self.version, unsigned=True, preparing_preview=True
        )
        self.assets = PUBLISH.inventory(self.directory, self.version)
        self.real_tagged_notes = PUBLISH.tagged_release_notes
        self.tagged_notes = patch.object(
            PUBLISH, "tagged_release_notes", return_value="validated notes"
        )
        self.tagged_notes_mock = self.tagged_notes.start()
        self.addCleanup(self.tagged_notes.stop)
        self.record = {
            "id": 42,
            "tag_name": self.tag,
            "target_commitish": self.sha,
            "draft": True,
            "prerelease": True,
            "body": "",
            "assets": [],
        }
        self.exists = True
        self.created = False
        self.hide_created_release = False
        self.tag_exists = True
        self.additional_releases = []
        self.get_release_id_override = None
        self.create_response_id = 42
        self.uploaded = set()
        self.calls = []

    def fake_cli(self, args):
        self.calls.append(args)
        if args[:5] == [
            "gh",
            "api",
            "-X",
            "POST",
            f"repos/{PUBLISH.REPOSITORY}/releases",
        ]:
            self.assertFalse(self.exists)

            def parameter(name):
                for flag, value in zip(args[5::2], args[6::2]):
                    if flag in ("-f", "-F") and value.startswith(name + "="):
                        return value.split("=", 1)[1]
                self.fail(f"missing release creation parameter: {name}")

            self.assertEqual(parameter("tag_name"), self.tag)
            self.assertEqual(parameter("target_commitish"), self.sha)
            self.assertEqual(parameter("name"), self.tag)
            self.assertEqual(
                parameter("body"), "validated notes" if self.tag.startswith("v") else ""
            )
            self.assertEqual(parameter("draft"), "true")
            self.assertEqual(
                parameter("prerelease"), str(self.record["prerelease"]).lower()
            )
            self.assertEqual(parameter("make_latest"), "false")
            self.record.update(
                tag_name=self.tag,
                target_commitish=self.sha,
                name=self.tag,
                body=parameter("body"),
                draft=True,
                prerelease=parameter("prerelease") == "true",
                assets=[],
            )
            self.exists = True
            self.created = True
            response = dict(self.record)
            if self.create_response_id is None:
                response.pop("id")
            else:
                response["id"] = self.create_response_id
            return Result(json.dumps(response))

        if args[:4] == ["gh", "api", "-X", "POST"]:
            name = args[4].split("?name=", 1)[1]
            self.assertEqual(
                args[4],
                f"https://uploads.github.com/repos/{PUBLISH.REPOSITORY}/releases/42/assets?name={name}",
            )
            self.assertNotIn(name, self.uploaded)
            self.assertEqual(
                hashlib.sha256(Path(args[-1]).read_bytes()).hexdigest(),
                self.assets[name],
            )
            self.uploaded.add(name)
            return Result()

        if args[:2] == ["gh", "api"]:
            if "/commits/refs%2Ftags%2F" in args[2]:
                self.assertEqual(
                    args[2],
                    f"repos/{PUBLISH.REPOSITORY}/commits/refs%2Ftags%2F{self.tag}",
                )
                return Result(json.dumps({"sha": getattr(self, "tag_sha", self.sha)}))
            if "/git/matching-refs/" in args[2]:
                refs = (
                    [
                        {
                            "ref": f"refs/tags/{self.tag}",
                            "object": {"type": "commit", "sha": self.sha},
                        }
                    ]
                    if self.tag_exists
                    else []
                )
                return Result(json.dumps(refs))
            if args[2] == "--paginate":
                self.record["assets"] = [
                    {"name": n, "digest": "sha256:" + d}
                    for n, d in self.assets.items()
                    if n in self.uploaded
                ]
                entries = []
                if self.exists and not (self.created and self.hide_created_release):
                    entries.append(self.record)
                entries.extend(self.additional_releases)
                return Result(json.dumps([entries]))
            if args[2] == "repos/datamitsu/datamitsu/releases/latest":
                return Result(json.dumps(self.record))
            endpoint = f"repos/{PUBLISH.REPOSITORY}/releases/{self.record['id']}"
            if args[2] == endpoint:
                self.assertTrue(self.exists)
                self.record["assets"] = [
                    {"name": n, "digest": "sha256:" + d}
                    for n, d in self.assets.items()
                    if n in self.uploaded
                ]
                result = dict(self.record)
                if self.get_release_id_override is not None:
                    result["id"] = self.get_release_id_override
                return Result(json.dumps(result))
            if args[2:5] == ["-X", "PATCH", endpoint] and any(
                value.startswith("body=") for value in args
            ):
                self.record["body"] = next(
                    value[5:] for value in args if value.startswith("body=")
                )
                return Result(json.dumps(self.record))
            if args[2:5] == ["-X", "PATCH", endpoint]:
                self.assertIn("make_latest=false", args)
                self.assertIn(
                    f"prerelease={str(self.record['prerelease']).lower()}", args
                )
                self.record["draft"] = False
                return Result(json.dumps(self.record))

        raise AssertionError("unexpected API/CLI call: " + repr(args))

    def release_create_calls(self):
        endpoint = f"repos/{PUBLISH.REPOSITORY}/releases"
        return [
            call
            for call in self.calls
            if call[:5] == ["gh", "api", "-X", "POST", endpoint]
        ]

    def asset_upload_calls(self):
        return [
            call
            for call in self.calls
            if call[:4] == ["gh", "api", "-X", "POST"]
            and call[4].startswith("https://uploads.github.com/")
        ]

    def test_tagged_notes_use_nearest_reachable_same_line_tag(self):
        with tempfile.TemporaryDirectory() as directory:

            def git(args, *, check=True):
                return subprocess.run(
                    args, cwd=directory, check=check, capture_output=True, text=True
                )

            git(["git", "init", "--quiet"])
            git(["git", "config", "user.name", "Release Test"])
            git(["git", "config", "user.email", "release@example.invalid"])
            git(["git", "config", "commit.gpgSign", "false"])
            git(["git", "config", "tag.gpgSign", "false"])
            (Path(directory) / "history.txt").write_text("base\n")
            git(["git", "add", "."])
            git(["git", "commit", "--quiet", "-m", "release 1.3.0"])
            git(["git", "branch", "-M", "main"])
            git(["git", "tag", "v1.3.0"])
            (Path(directory) / "history.txt").write_text("base\nrelease\n")
            git(["git", "commit", "--quiet", "-am", "release 1.3.1"])
            git(["git", "tag", "v1.3.1"])
            git(["git", "tag", "v2.0.0"])
            git(["git", "switch", "--orphan", "unrelated"])
            (Path(directory) / "other.txt").write_text("unrelated\n")
            git(["git", "add", "."])
            git(["git", "commit", "--quiet", "-m", "unrelated release line"])
            git(["git", "tag", "v1.3.1-rc.99"])
            git(["git", "switch", "-q", "main"])
            (Path(directory) / "history.txt").write_text("base\nrelease\nfinal\n")
            git(["git", "commit", "--quiet", "-am", "release 1.3.2"])
            git(["git", "tag", "v1.3.2"])
            source_sha = git(["git", "rev-parse", "HEAD"]).stdout.strip()

            notes = self.real_tagged_notes("v1.3.2", "1.3.2", source_sha, git_run=git)

        self.assertIn("Changes from v1.3.1 to v1.3.2", notes)
        self.assertIn("- release 1.3.2", notes)
        self.assertNotIn("release 1.3.0", notes)
        self.assertNotIn("unrelated", notes)

    def test_tagged_notes_fail_closed_for_shallow_history(self):
        calls = []

        def shallow(args, *, check=True):
            calls.append(args)
            return Result("true\n")

        with self.assertRaisesRegex(ValueError, "full Git history"):
            self.real_tagged_notes("v1.2.3", "1.2.3", "a" * 40, shallow)
        self.assertEqual(len(calls), 1)

    def test_tagged_notes_failure_prevents_draft_creation(self):
        version = "1.2.3"
        self.prepare_tagged_assets(version)
        self.version = version
        self.tag = f"v{version}"
        self.exists = False
        self.tagged_notes_mock.side_effect = ValueError("full history unavailable")

        with self.assertRaisesRegex(ValueError, "restore full Git history"):
            PUBLISH.publish(
                self.directory,
                version,
                self.tag,
                self.sha,
                PUBLISH.REPOSITORY,
                self.fake_cli,
            )

        self.assertEqual(self.release_create_calls(), [])
        self.assertFalse(any("-X" in call for call in self.calls))

    def test_empty_draft_notes_failure_has_recovery_instruction(self):
        version = "1.2.3"
        self.prepare_tagged_assets(version)
        self.version = version
        self.tag = f"v{version}"
        self.record.update(tag_name=self.tag, body="", prerelease=False)
        self.tagged_notes_mock.side_effect = ValueError("shallow history")

        with self.assertRaisesRegex(ValueError, "draft unpublished"):
            PUBLISH.publish(
                self.directory,
                version,
                self.tag,
                self.sha,
                PUBLISH.REPOSITORY,
                self.fake_cli,
            )

        self.assertEqual(self.record["body"], "")
        self.assertFalse(any("-X" in call for call in self.calls))

    def test_rejects_generated_source_tag_for_another_version_before_api_calls(self):
        self.tag += ".1"
        with self.assertRaisesRegex(ValueError, "source tag does not identify"):
            PUBLISH.publish(
                self.directory,
                self.version,
                self.tag,
                self.sha,
                repository=PUBLISH.REPOSITORY,
                run=self.fake_cli,
            )
        self.assertEqual(self.calls, [])

    def test_uploads_missing_then_verifies_and_publishes(self):
        result = PUBLISH.publish(
            self.directory,
            self.version,
            self.tag,
            self.sha,
            repository=PUBLISH.REPOSITORY,
            run=self.fake_cli,
        )
        self.assertEqual(set(result["assets"]), set(self.assets))
        self.assertEqual(len(self.asset_upload_calls()), len(self.assets))
        self.assertTrue(
            all("--clobber" not in call for call in self.asset_upload_calls())
        )
        self.assertFalse(self.record["draft"])

    def test_retry_skips_matching_existing_assets(self):
        self.uploaded = set(sorted(self.assets)[:3])
        PUBLISH.publish(
            self.directory,
            self.version,
            self.tag,
            self.sha,
            repository=PUBLISH.REPOSITORY,
            run=self.fake_cli,
        )
        self.assertEqual(len(self.asset_upload_calls()), len(self.assets) - 3)

    def test_created_release_id_survives_lagging_tag_listing(self):
        self.exists = False
        self.hide_created_release = True
        PUBLISH.publish(
            self.directory,
            self.version,
            self.tag,
            self.sha,
            repository=PUBLISH.REPOSITORY,
            run=self.fake_cli,
        )
        self.assertTrue(self.exists)
        self.assertFalse(self.record["draft"])
        self.assertEqual(len(self.release_create_calls()), 1)
        self.assertEqual(
            sum(
                call[2] == "--paginate"
                for call in self.calls
                if call[:2] == ["gh", "api"]
            ),
            1,
        )
        self.assertIn(
            ["gh", "api", f"repos/{PUBLISH.REPOSITORY}/releases/42"], self.calls
        )

        self.hide_created_release = False
        self.calls.clear()
        PUBLISH.publish(
            self.directory,
            self.version,
            self.tag,
            self.sha,
            repository=PUBLISH.REPOSITORY,
            run=self.fake_cli,
        )
        self.assertEqual(self.release_create_calls(), [])
        self.assertTrue(
            all(call[:2] == ["gh", "api"] and "-X" not in call for call in self.calls)
        )

    def test_missing_creation_id_fails_before_asset_writes(self):
        self.exists = False
        self.create_response_id = None
        with self.assertRaisesRegex(ValueError, "no valid ID"):
            PUBLISH.publish(
                self.directory,
                self.version,
                self.tag,
                self.sha,
                repository=PUBLISH.REPOSITORY,
                run=self.fake_cli,
            )
        self.assertTrue(self.exists)
        self.assertEqual(len(self.release_create_calls()), 1)
        self.assertEqual(self.asset_upload_calls(), [])
        self.assertNotIn(
            ["gh", "api", f"repos/{PUBLISH.REPOSITORY}/releases/42"], self.calls
        )

    def test_created_release_id_must_match_by_id_response(self):
        self.exists = False
        self.get_release_id_override = 43
        with self.assertRaisesRegex(ValueError, "different release ID"):
            PUBLISH.publish(
                self.directory,
                self.version,
                self.tag,
                self.sha,
                repository=PUBLISH.REPOSITORY,
                run=self.fake_cli,
            )
        self.assertEqual(len(self.release_create_calls()), 1)
        self.assertEqual(self.asset_upload_calls(), [])

    def test_lost_create_response_is_reconciled_without_second_create(self):
        self.exists = False

        def lose_create_response(args):
            if args[:5] == [
                "gh",
                "api",
                "-X",
                "POST",
                f"repos/{PUBLISH.REPOSITORY}/releases",
            ]:
                self.fake_cli(args)
                raise subprocess.CalledProcessError(1, args, stderr="response lost")
            return self.fake_cli(args)

        with self.assertRaises(subprocess.CalledProcessError):
            PUBLISH.publish(
                self.directory,
                self.version,
                self.tag,
                self.sha,
                repository=PUBLISH.REPOSITORY,
                run=lose_create_response,
            )
        self.assertEqual(len(self.release_create_calls()), 1)
        self.assertEqual(self.asset_upload_calls(), [])

        self.calls.clear()
        PUBLISH.publish(
            self.directory,
            self.version,
            self.tag,
            self.sha,
            repository=PUBLISH.REPOSITORY,
            run=self.fake_cli,
        )
        self.assertEqual(self.release_create_calls(), [])
        self.assertEqual(len(self.asset_upload_calls()), len(self.assets))

    def test_ambiguous_release_listing_fails_before_writes(self):
        self.additional_releases = [{**self.record, "id": 43}]
        with self.assertRaisesRegex(ValueError, "multiple releases claim"):
            PUBLISH.publish(
                self.directory,
                self.version,
                self.tag,
                self.sha,
                repository=PUBLISH.REPOSITORY,
                run=self.fake_cli,
            )
        self.assertEqual(self.release_create_calls(), [])
        self.assertEqual(self.asset_upload_calls(), [])

    def test_missing_admitted_tag_fails_before_release_creation(self):
        self.exists = False
        self.tag_exists = False
        with self.assertRaisesRegex(ValueError, "Git tag does not point"):
            PUBLISH.publish(
                self.directory,
                self.version,
                self.tag,
                self.sha,
                repository=PUBLISH.REPOSITORY,
                run=self.fake_cli,
            )
        self.assertEqual(self.release_create_calls(), [])
        self.assertEqual(self.asset_upload_calls(), [])

    def test_preview_manifest_excludes_unpublished_rows(self):
        path = self.directory / "checksums.txt"
        with path.open("a") as out:
            print("f" * 64 + "  unused.deb", file=out)
        with self.assertRaisesRegex(ValueError, "manifest differs"):
            PUBLISH.inventory(self.directory, self.version, unsigned=True)
        cli = [
            sys.executable,
            str(SCRIPT),
            "--prepare-preview-checksums",
            str(self.directory),
            self.version,
        ]
        subprocess.run(cli, check=True)
        released = PUBLISH.inventory(self.directory, self.version)
        checked = {line.split()[1] for line in path.read_text().splitlines()}
        self.assertEqual(
            checked, released.keys() - {"checksums.txt", "checksums.txt.sigstore.json"}
        )

    def test_preflight_rejects_missing_windows_archive(self):
        (self.directory / "checksums.txt.sigstore.json").unlink()
        PUBLISH.inventory(self.directory, self.version, unsigned=True)
        (self.directory / f"datamitsu_{self.version}_windows_arm64.zip").unlink()
        with self.assertRaisesRegex(ValueError, "missing one or more"):
            PUBLISH.inventory(self.directory, self.version, unsigned=True)

    def test_tagged_inventory_verifies_standalone_executables(self):
        for version in ("1.2.3", "1.2.3-rc.2"):
            with self.subTest(version=version):
                binaries = self.prepare_tagged_assets(version)
                (binaries / "datamitsu-windows_arm64.exe").write_bytes(b"changed")
                with self.assertRaisesRegex(ValueError, "windows_arm64\\.exe"):
                    PUBLISH.inventory(self.directory, version, unsigned=True)

    def test_operator_notes_are_preserved(self):
        version = "1.2.3-rc.2"
        self.prepare_tagged_assets(version)
        self.version = version
        self.tag = f"v{version}"
        self.assets = PUBLISH.inventory(self.directory, version)
        self.record.update(tag_name=self.tag, body="operator-authored notes")
        self.uploaded.update(self.assets)

        PUBLISH.publish(
            self.directory,
            version,
            self.tag,
            self.sha,
            PUBLISH.REPOSITORY,
            self.fake_cli,
        )

        self.assertEqual(self.record["body"], "operator-authored notes")
        self.assertFalse(
            any("body=" in str(arg) for call in self.calls for arg in call)
        )

    def test_published_release_is_not_edited_for_empty_notes(self):
        version = "1.2.3"
        self.prepare_tagged_assets(version)
        self.version = version
        self.tag = f"v{version}"
        self.assets = PUBLISH.inventory(self.directory, version)
        self.record.update(tag_name=self.tag, draft=False, prerelease=False, body="")
        self.uploaded.update(self.assets)

        result = PUBLISH.publish(
            self.directory,
            version,
            self.tag,
            self.sha,
            PUBLISH.REPOSITORY,
            self.fake_cli,
        )

        self.assertEqual(result["tag"], self.tag)
        self.assertFalse(self.record["draft"])
        self.assertFalse(any("-X" in call for call in self.calls))
        self.tagged_notes_mock.assert_not_called()

    def test_tagged_preflight_requires_vsix_without_a_signature(self):
        version = "1.2.3-rc.2"
        self.prepare_tagged_assets(version)
        (self.directory / "checksums.txt.sigstore.json").unlink()
        command = [
            sys.executable,
            "-B",
            str(SCRIPT),
            "--check-only",
            str(self.directory),
            version,
        ]
        subprocess.run(command, check=True, capture_output=True)
        (self.directory / f"datamitsu-{version}.vsix").unlink()
        result = subprocess.run(command, check=False, capture_output=True, text=True)
        self.assertEqual(result.returncode, 1)
        self.assertIn("missing one or more required release assets", result.stderr)

    def prepare_tagged_assets(self, version):
        binaries = self.directory / "binaries"
        binaries.mkdir(exist_ok=True)
        rows = []
        expected = {}
        for platform in ("linux", "darwin", "freebsd", "windows"):
            for arch in ("amd64", "arm64"):
                stem = f"datamitsu_{version}_{platform}_{arch}"
                suffix = ".exe" if platform == "windows" else ""
                files = [
                    (stem + suffix, binaries / f"datamitsu-{platform}_{arch}{suffix}")
                ]
                expected[stem + suffix] = hashlib.sha256(
                    (stem + suffix).encode()
                ).hexdigest()
                extensions = [".zip" if suffix else ".tar.gz", ".sbom"]
                if platform == "linux":
                    extensions += [".deb", ".rpm", ".apk"]
                files += [
                    (stem + ext, self.directory / (stem + ext)) for ext in extensions
                ]
                for name, path in files:
                    path.write_bytes(name.encode())
                    rows.append(
                        f"{hashlib.sha256(name.encode()).hexdigest()}  {name}\n"
                    )
        wasm = f"datamitsu_parsers_{version}.wasm"
        (self.directory / wasm).write_bytes(b"wasm")
        rows.append(f"{hashlib.sha256(b'wasm').hexdigest()}  {wasm}\n")
        (self.directory / f"datamitsu-{version}.vsix").write_bytes(b"extension")
        (self.directory / "checksums.txt").write_text("".join(rows))
        actual = PUBLISH.inventory(self.directory, version, unsigned=True)
        self.assertEqual({name: actual.get(name) for name in expected}, expected)
        upload_name = f"datamitsu_{version}_windows_arm64.exe"
        source, digest = PUBLISH.asset_plan(self.directory, version, unsigned=True)[
            upload_name
        ]
        self.assertEqual(digest, expected[upload_name])
        calls = []
        PUBLISH.upload_asset(PUBLISH.REPOSITORY, 42, upload_name, source, calls.append)
        self.assertEqual(
            calls,
            [
                [
                    "gh",
                    "api",
                    "-X",
                    "POST",
                    f"https://uploads.github.com/repos/{PUBLISH.REPOSITORY}/releases/42/assets?name={upload_name}",
                    "-H",
                    "Content-Type: application/octet-stream",
                    "--input",
                    str(binaries / "datamitsu-windows_arm64.exe"),
                ]
            ],
        )
        return binaries

    def test_tagged_recovery(self):
        for version in ("1.2.3", "1.2.3-rc.2"):
            with self.subTest(version=version):
                self.prepare_tagged_assets(version)
                self.tag = f"v{version}"
                self.assets = PUBLISH.inventory(self.directory, version)
                self.record.update(
                    tag_name=self.tag, prerelease="-rc." in version, draft=True
                )
                self.exists = False
                self.uploaded.clear()

                def interrupt(args):
                    if args[:4] == ["gh", "api", "-X", "POST"] and self.uploaded:
                        raise RuntimeError("interrupted")
                    return self.fake_cli(args)

                with self.assertRaisesRegex(RuntimeError, "interrupted"):
                    PUBLISH.publish(
                        self.directory,
                        version,
                        self.tag,
                        self.sha,
                        PUBLISH.REPOSITORY,
                        interrupt,
                    )
                self.assertEqual(len(self.uploaded), 1)
                PUBLISH.publish(
                    self.directory,
                    version,
                    self.tag,
                    self.sha,
                    PUBLISH.REPOSITORY,
                    self.fake_cli,
                )
                self.assertEqual(self.uploaded, self.assets.keys())
                self.assertFalse(self.record["draft"])
                self.calls.clear()
                PUBLISH.publish(
                    self.directory,
                    version,
                    self.tag,
                    self.sha,
                    PUBLISH.REPOSITORY,
                    self.fake_cli,
                )
                self.assertTrue(
                    all(
                        call[:2] == ["gh", "api"] and "-X" not in call
                        for call in self.calls
                    )
                )

    def test_tagged_rejects_moved_tag_and_conflicting_digest(self):
        version = "1.2.3"
        self.prepare_tagged_assets(version)
        self.tag = f"v{version}"
        self.assets = PUBLISH.inventory(self.directory, version)
        self.record.update(tag_name=self.tag, prerelease=False)
        self.tag_sha = "b" * 40
        with self.assertRaisesRegex(ValueError, "approved source commit"):
            PUBLISH.publish(
                self.directory,
                version,
                self.tag,
                self.sha,
                PUBLISH.REPOSITORY,
                self.fake_cli,
            )
        self.tag_sha = self.sha
        name = f"datamitsu-{version}.vsix"
        self.uploaded.add(name)
        (self.directory / name).write_bytes(b"changed")
        with self.assertRaisesRegex(ValueError, "existing GitHub asset differs"):
            PUBLISH.publish(
                self.directory,
                version,
                self.tag,
                self.sha,
                PUBLISH.REPOSITORY,
                self.fake_cli,
            )
        self.assertTrue(
            all(call[:2] == ["gh", "api"] and "-X" not in call for call in self.calls)
        )

    def test_wrong_target_fails_before_writes(self):
        self.record["target_commitish"] = "b" * 40
        with self.assertRaises(ValueError):
            PUBLISH.publish(
                self.directory,
                self.version,
                self.tag,
                self.sha,
                repository=PUBLISH.REPOSITORY,
                run=self.fake_cli,
            )
        self.assertTrue(
            all(call[:2] == ["gh", "api"] and "-X" not in call for call in self.calls)
        )

    def test_stops_uploading_if_draft_becomes_public(self):
        def publish_after_first_upload(args):
            result = self.fake_cli(args)
            if args[:4] == ["gh", "api", "-X", "POST"] and args[4].startswith(
                "https://uploads.github.com/"
            ):
                self.record["draft"] = False
            return result

        with self.assertRaisesRegex(ValueError, "draft state changed"):
            PUBLISH.publish(
                self.directory,
                self.version,
                self.tag,
                self.sha,
                repository=PUBLISH.REPOSITORY,
                run=publish_after_first_upload,
            )
        writes = self.asset_upload_calls()
        self.assertEqual(len(writes), 1)

    def test_refuses_stale_checksums_before_api_calls(self):
        (self.directory / "checksums.txt").write_text("stale\n")
        with self.assertRaisesRegex(ValueError, "checksum"):
            PUBLISH.publish(
                self.directory,
                self.version,
                self.tag,
                self.sha,
                repository=PUBLISH.REPOSITORY,
                run=self.fake_cli,
            )
        self.assertEqual(self.calls, [])

    def test_unknown_api_error_fails_closed(self):
        def fail(args):
            raise RuntimeError("unexpected API failure")

        with self.assertRaises(RuntimeError):
            PUBLISH.publish(
                self.directory,
                self.version,
                self.tag,
                self.sha,
                repository=PUBLISH.REPOSITORY,
                run=fail,
            )

    def test_wrong_tag_and_repository_are_rejected(self):
        with self.assertRaises(ValueError):
            PUBLISH.publish(
                self.directory,
                self.version,
                "unstable-12345678901-3",
                self.sha,
                repository=PUBLISH.REPOSITORY,
                run=self.fake_cli,
            )
        with self.assertRaises(ValueError):
            PUBLISH.publish(
                self.directory,
                self.version,
                self.tag,
                self.sha,
                repository="attacker/repo",
                run=self.fake_cli,
            )


if __name__ == "__main__":
    unittest.main()
