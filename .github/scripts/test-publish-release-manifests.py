import hashlib
import importlib.util
import io
import json
import tempfile
import unittest
import urllib.error
from email.message import Message
from pathlib import Path
from unittest.mock import patch

SCRIPT = Path(__file__).with_name("publish-release-manifests.py")
SPEC = importlib.util.spec_from_file_location("publish_release_manifests", SCRIPT)
if SPEC is None or SPEC.loader is None:
    raise ImportError(f"cannot load {SCRIPT.name}")
PUBLISHER = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(PUBLISHER)


class ReleaseManifestTests(unittest.TestCase):
    def setUp(self):
        token = patch.dict(PUBLISHER.os.environ, {"GH_TOKEN": "offline-fixture"})
        token.start()
        self.addCleanup(token.stop)

    def test_winget_checks_existing_manifests_at_captured_master_sha(self):
        version = "1.2.3"
        args = type("Args", (), {"version": version, "source": "owner/repo"})()
        assets = {
            f"datamitsu_{version}_{suffix}.zip": __file__
            for suffix in ("windows_amd64", "windows_arm64")
        }
        contents = PUBLISHER.winget_files(version, args.source, assets, "2026-01-01")
        master_sha = "a" * 40
        reads = []

        def api(method: str, path: str, *args, **kwargs) -> dict:
            if path == "/repos/microsoft/winget-pkgs/git/ref/heads/master":
                return {"object": {"sha": master_sha}}
            if path == "/repos/datamitsu/winget-pkgs/git/ref/heads/master":
                return {"object": {"sha": "b" * 40}}
            raise AssertionError(f"unexpected API call: {method} {path}")

        def read_current(repository, ref, path):
            reads.append((repository, ref, path))
            self.assertEqual(repository, "microsoft/winget-pkgs")
            self.assertEqual(ref, master_sha)
            return contents[path], "blob-sha"

        with (
            patch.object(PUBLISHER, "gh_api", side_effect=api),
            patch.object(PUBLISHER, "read_current", side_effect=read_current),
        ):
            self.assertEqual(
                PUBLISHER.publish_winget(args, assets, "2026-01-01"), "upstream"
            )

        self.assertEqual(len(reads), len(contents))
        self.assertTrue(all(ref == master_sha for _, ref, _ in reads))

    def test_scoop_uses_exact_versioned_release_urls(self):
        assets = {}
        for suffix in ("windows_amd64", "windows_arm64"):
            name = f"datamitsu_1.2.3_{suffix}.zip"
            assets[name] = __file__
        result = json.loads(PUBLISHER.scoop("1.2.3", "owner/repo", assets))
        for key, suffix in (("64bit", "windows_amd64"), ("arm64", "windows_arm64")):
            self.assertEqual(
                result["architecture"][key]["url"],
                f"https://github.com/owner/repo/releases/download/v1.2.3/datamitsu_1.2.3_{suffix}.zip",
            )

    def test_allowed_missing_requires_explicit_github_not_found(self):
        headers = Message()
        headers["Content-Type"] = "application/json"
        body = b'{"message":"Not Found","documentation_url":"https://docs.github.com/rest","status":"404"}'
        error = urllib.error.HTTPError(
            "https://api.github.com/repos/owner/repo/contents/a",
            404,
            "missing",
            headers,
            io.BytesIO(body),
        )
        with patch.object(PUBLISHER.urllib.request, "urlopen", side_effect=error):
            self.assertIsNone(
                PUBLISHER.gh_api("GET", "/repos/owner/repo/contents/a", missing_ok=True)
            )

    def test_other_404_payload_is_failure(self):
        error = urllib.error.HTTPError(
            "url",
            404,
            "missing",
            Message(),
            io.BytesIO(b'{"message":"Repository not found"}'),
        )
        with (
            patch.object(PUBLISHER.urllib.request, "urlopen", side_effect=error),
            self.assertRaisesRegex(ValueError, "failed with HTTP 404"),
        ):
            PUBLISHER.gh_api("GET", "/repos/owner/repo/contents/a", missing_ok=True)

    def test_scoop_archives_have_distinct_verified_hashes(self):
        with tempfile.TemporaryDirectory() as directory:
            assets = {}
            for suffix, data in (
                ("windows_amd64", b"x64 bytes"),
                ("windows_arm64", b"arm bytes"),
            ):
                path = Path(directory) / f"datamitsu_1.2.3_{suffix}.zip"
                path.write_bytes(data)
                assets[path.name] = path
            manifest = json.loads(PUBLISHER.scoop("1.2.3", "owner/repo", assets))
            for key, suffix, data in (
                ("64bit", "windows_amd64", b"x64 bytes"),
                ("arm64", "windows_arm64", b"arm bytes"),
            ):
                entry = manifest["architecture"][key]
                self.assertEqual(entry["hash"], hashlib.sha256(data).hexdigest())
                self.assertEqual(
                    entry["url"],
                    f"https://github.com/owner/repo/releases/download/v1.2.3/datamitsu_1.2.3_{suffix}.zip",
                )

    def test_scoop_repair_accepts_only_exact_legacy_urls_and_metadata(self):
        assets = {
            f"datamitsu_1.2.3_{suffix}.zip": __file__
            for suffix in ("windows_amd64", "windows_arm64")
        }
        expected = PUBLISHER.scoop("1.2.3", "datamitsu/datamitsu", assets)
        old = json.loads(expected)
        old["architecture"]["64bit"]["url"] = (
            "https://github.com/datamitsu/datamitsu/releases/download/v#{version}/"
            "datamitsu_#{version}_windows_amd64.zip"
        )
        old["architecture"]["arm64"]["url"] = (
            "https://github.com/datamitsu/datamitsu/releases/download/v#{version}/"
            "datamitsu_#{version}_windows_arm64.zip"
        )
        self.assertTrue(
            PUBLISHER.repairable_scoop_urls(json.dumps(old).encode(), expected, "1.2.3")
        )

        wrong_url = json.loads(json.dumps(old))
        wrong_url["architecture"]["64bit"]["url"] = (
            "https://github.com/datamitsu/datamitsu/releases/download/v1.2.3/"
            "datamitsu_windows_amd64.zip"
        )
        self.assertFalse(
            PUBLISHER.repairable_scoop_urls(
                json.dumps(wrong_url).encode(), expected, "1.2.3"
            )
        )

        wrong_metadata = json.loads(json.dumps(old))
        wrong_metadata["description"] = "different metadata"
        self.assertFalse(
            PUBLISHER.repairable_scoop_urls(
                json.dumps(wrong_metadata).encode(), expected, "1.2.3"
            )
        )

        wrong_hash = json.loads(json.dumps(old))
        wrong_hash["architecture"]["64bit"]["hash"] = "0" * 64
        self.assertFalse(
            PUBLISHER.repairable_scoop_urls(
                json.dumps(wrong_hash).encode(), expected, "1.2.3"
            )
        )

    def test_winget_branch_uses_single_commit_parent_and_bounded_patch(self):
        files = {"manifests/d/example.yaml": b"expected bytes"}
        blob_sha = hashlib.sha1(
            b"blob "
            + str(len(files["manifests/d/example.yaml"])).encode()
            + b"\0"
            + files["manifests/d/example.yaml"]
        ).hexdigest()
        ref = {"ref": "refs/heads/datamitsu-v1.2.3", "object": {"sha": "b" * 40}}
        trees = {
            "base-tree": [],
            "head-tree": [
                {
                    "path": "manifests",
                    "type": "tree",
                    "mode": "040000",
                    "sha": "head-manifests",
                }
            ],
            "head-manifests": [
                {"path": "d", "type": "tree", "mode": "040000", "sha": "head-d"}
            ],
            "head-d": [
                {
                    "path": "example.yaml",
                    "type": "blob",
                    "mode": "100644",
                    "sha": blob_sha,
                }
            ],
        }

        def verify(extra=False, truncated=False):
            calls = []

            def api(method, path, *args, **kwargs):
                calls.append(path)
                if "/compare/" in path:
                    self.assertTrue(
                        path.endswith("/compare/" + "a" * 40 + "..." + "c" * 40)
                    )
                    return {
                        "base_commit": {"sha": "a" * 40},
                        "merge_base_commit": {"sha": "a" * 40},
                        "status": "ahead",
                    }
                if path.endswith("/git/commits/" + "b" * 40):
                    return {
                        "tree": {"sha": "head-tree"},
                        "parents": [{"sha": "a" * 40}],
                    }
                if path.endswith("/git/commits/" + "a" * 40):
                    return {"tree": {"sha": "base-tree"}}
                if "/git/trees/" in path:
                    tree = path.rsplit("/", 1)[1]
                    result = json.loads(json.dumps(trees[tree]))
                    if extra and tree == "head-d":
                        result.append(
                            {
                                "path": "unrelated.yaml",
                                "type": "blob",
                                "mode": "100644",
                                "sha": "e" * 40,
                            }
                        )
                    return {"truncated": truncated, "tree": result}
                raise AssertionError(path)

            with patch.object(PUBLISHER, "gh_api", side_effect=api):
                head = PUBLISHER.verify_winget_branch(
                    "datamitsu/winget-pkgs", ref, "datamitsu-v1.2.3", files, "c" * 40
                )
            return head, calls

        head, calls = verify()
        self.assertEqual(head, "b" * 40)
        self.assertTrue(any("compare/" in path for path in calls))
        with self.assertRaisesRegex(ValueError, "unrelated path"):
            verify(extra=True)
        with self.assertRaisesRegex(ValueError, "truncated WinGet tree"):
            verify(truncated=True)

    def test_winget_rejects_multiple_commit_branch(self):
        ref = {"ref": "refs/heads/datamitsu-v1.2.3", "object": {"sha": "b" * 40}}
        with (
            patch.object(
                PUBLISHER,
                "gh_api",
                return_value={
                    "tree": {"sha": "tree"},
                    "parents": [{"sha": "a" * 40}, {"sha": "c" * 40}],
                },
            ),
            self.assertRaisesRegex(ValueError, "exactly one"),
        ):
            PUBLISHER.verify_winget_branch(
                "datamitsu/winget-pkgs",
                ref,
                "datamitsu-v1.2.3",
                {"file": b"bytes"},
                "d" * 40,
            )

    def test_existing_winget_pr_must_match_branch_head_and_base(self):
        pr = {
            "state": "open",
            "number": 123,
            "base": {
                "ref": "master",
                "sha": "c" * 40,
                "repo": {"full_name": "microsoft/winget-pkgs"},
            },
            "head": {
                "ref": "datamitsu-v1.2.3",
                "repo": {"full_name": "datamitsu/winget-pkgs"},
                "sha": "b" * 40,
            },
        }
        self.assertEqual(
            PUBLISHER.verify_winget_pr(pr, "datamitsu-v1.2.3", "b" * 40, "c" * 40),
            "https://github.com/microsoft/winget-pkgs/pull/123",
        )
        pr["head"]["sha"] = "d" * 40
        with self.assertRaisesRegex(ValueError, "does not match"):
            PUBLISHER.verify_winget_pr(pr, "datamitsu-v1.2.3", "b" * 40, "c" * 40)


if __name__ == "__main__":
    unittest.main()
