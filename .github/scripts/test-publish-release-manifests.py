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

    def numbered_winget_pr_api(self, created_number, observed_number):
        branch = "datamitsu-v1.2.3"
        calls = []
        list_calls = []
        pr = {
            "state": "open",
            "number": observed_number,
            "base": {
                "ref": "master",
                "sha": "e" * 40,
                "repo": {"full_name": "microsoft/winget-pkgs"},
            },
            "head": {
                "ref": branch,
                "repo": {"full_name": "datamitsu/winget-pkgs"},
                "sha": "b" * 40,
            },
        }

        def api(method, path, payload=None, expected=(200,), missing_ok=False):
            calls.append((method, path))
            if method == "POST" and path == "/repos/microsoft/winget-pkgs/pulls":
                return {"number": created_number}
            if (
                method == "GET"
                and path == f"/repos/microsoft/winget-pkgs/pulls/{created_number}"
            ):
                return pr
            if path == f"/repos/datamitsu/winget-pkgs/git/ref/heads/{branch}":
                return {"ref": f"refs/heads/{branch}", "object": {"sha": "b" * 40}}
            if "/pulls?head=" in path:
                list_calls.append(path)
                return []
            if "/compare/" in path:
                base, head = path.split("/compare/", 1)[1].split("...")
                return {
                    "base_commit": {"sha": base},
                    "merge_base_commit": {"sha": base},
                    "status": "ahead" if base != head else "identical",
                }
            raise AssertionError(f"unexpected API call: {method} {path}")

        return api, calls, list_calls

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

        self.assertEqual(len(reads), 2 * len(contents))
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

        def verify(extra=False, truncated=False, touched=False, diverged=False):
            calls = []

            def api(method, path, *args, **kwargs):
                calls.append(path)
                if "/compare/" in path:
                    self.assertTrue(
                        path.endswith("/compare/" + "a" * 40 + "..." + "c" * 40)
                    )
                    return {
                        "base_commit": {"sha": "a" * 40},
                        "merge_base_commit": {
                            "sha": "x" * 40 if diverged else "a" * 40
                        },
                        "status": "diverged" if diverged else "ahead",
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

            def read_current(repository, ref, path):
                self.assertEqual(repository, "microsoft/winget-pkgs")
                self.assertEqual(path, "manifests/d/example.yaml")
                if touched and ref == "c" * 40:
                    return b"upstream changed manifest", "changed-blob"
                return None, None

            with (
                patch.object(PUBLISHER, "gh_api", side_effect=api),
                patch.object(PUBLISHER, "read_current", side_effect=read_current),
            ):
                head = PUBLISHER.verify_winget_branch(
                    "datamitsu/winget-pkgs",
                    ref,
                    "datamitsu-v1.2.3",
                    files,
                    "c" * 40,
                )
            return head, calls

        head, calls = verify()
        self.assertEqual(head, "b" * 40)
        self.assertTrue(any("compare/" in path for path in calls))
        with self.assertRaisesRegex(ValueError, "unrelated path"):
            verify(extra=True)
        with self.assertRaisesRegex(ValueError, "truncated WinGet tree"):
            verify(truncated=True)
        with self.assertRaisesRegex(ValueError, "changed a target manifest path"):
            verify(touched=True)

        with self.assertRaisesRegex(ValueError, "parent is not an ancestor"):
            verify(diverged=True)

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

    def test_successful_pr_post_reads_returned_id_when_list_lags(self):
        api, calls, list_calls = self.numbered_winget_pr_api(123, 123)
        with (
            patch.object(PUBLISHER, "gh_api", side_effect=api),
            patch.object(PUBLISHER, "read_winget_master_sha", return_value="e" * 40),
            patch.object(
                PUBLISHER, "verify_winget_branch", return_value=("b" * 40, "a" * 40)
            ),
            patch.object(PUBLISHER, "read_current", return_value=(None, None)),
        ):
            receipt = PUBLISHER.submit_winget_pr(
                "datamitsu/winget-pkgs",
                "microsoft/winget-pkgs",
                "datamitsu-v1.2.3",
                "b" * 40,
                "a" * 40,
                {"file": b"bytes"},
                "1.2.3",
            )
        self.assertEqual(receipt, "https://github.com/microsoft/winget-pkgs/pull/123")
        self.assertIn(("GET", "/repos/microsoft/winget-pkgs/pulls/123"), calls)
        self.assertEqual(list_calls, [])

    def test_known_pr_id_mismatch_fails_without_fallback_lookup(self):
        api, calls, list_calls = self.numbered_winget_pr_api(123, 124)
        with (
            patch.object(PUBLISHER, "gh_api", side_effect=api),
            patch.object(PUBLISHER, "read_winget_master_sha", return_value="e" * 40),
            patch.object(
                PUBLISHER, "verify_winget_branch", return_value=("b" * 40, "a" * 40)
            ),
            patch.object(PUBLISHER, "read_current", return_value=(None, None)),
            self.assertRaisesRegex(ValueError, "requested ID"),
        ):
            PUBLISHER.submit_winget_pr(
                "datamitsu/winget-pkgs",
                "microsoft/winget-pkgs",
                "datamitsu-v1.2.3",
                "b" * 40,
                "a" * 40,
                {"file": b"bytes"},
                "1.2.3",
            )
        self.assertIn(("GET", "/repos/microsoft/winget-pkgs/pulls/123"), calls)
        self.assertEqual(list_calls, [])

    def test_winget_pr_accepts_only_unrelated_master_fast_forward(self):
        pr = {
            "state": "open",
            "number": 123,
            "base": {
                "ref": "master",
                "sha": "d" * 40,
                "repo": {"full_name": "microsoft/winget-pkgs"},
            },
            "head": {
                "ref": "datamitsu-v1.2.3",
                "repo": {"full_name": "datamitsu/winget-pkgs"},
                "sha": "b" * 40,
            },
        }
        files = {"manifests/d/example.yaml": b"expected bytes"}

        def verify(touched=False):
            calls = []

            def api(method, path, *args, **kwargs):
                calls.append(path)
                if path.endswith("/compare/" + "a" * 40 + "..." + "d" * 40):
                    return {
                        "base_commit": {"sha": "a" * 40},
                        "merge_base_commit": {"sha": "a" * 40},
                        "status": "ahead",
                    }
                if path.endswith("/compare/" + "d" * 40 + "..." + "e" * 40):
                    return {
                        "base_commit": {"sha": "d" * 40},
                        "merge_base_commit": {"sha": "d" * 40},
                        "status": "ahead",
                    }
                raise AssertionError(f"unexpected API call: {method} {path}")

            def read_current(repository, ref, path):
                self.assertEqual(repository, "microsoft/winget-pkgs")
                self.assertEqual(path, "manifests/d/example.yaml")
                if touched and ref == "d" * 40:
                    return b"upstream changed target", "changed-blob"
                return None, None

            with (
                patch.object(PUBLISHER, "gh_api", side_effect=api),
                patch.object(PUBLISHER, "read_current", side_effect=read_current),
            ):
                receipt = PUBLISHER.verify_winget_pr(
                    pr,
                    "datamitsu-v1.2.3",
                    "b" * 40,
                    "e" * 40,
                    parent_sha="a" * 40,
                    expected_files=files,
                )
            return receipt, calls

        receipt, calls = verify()
        self.assertEqual(receipt, "https://github.com/microsoft/winget-pkgs/pull/123")
        self.assertEqual(len(calls), 2)
        with self.assertRaisesRegex(ValueError, "changed a target manifest path"):
            verify(touched=True)

    def test_winget_pr_rejects_closed_or_mismatched_identity(self):
        def valid_pr():
            return {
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

        cases = (
            ("closed", lambda pr: pr.update(state="closed")),
            ("wrong base ref", lambda pr: pr["base"].update(ref="main")),
            (
                "wrong base repository",
                lambda pr: pr["base"]["repo"].update(full_name="other/winget-pkgs"),
            ),
            ("wrong head ref", lambda pr: pr["head"].update(ref="other-branch")),
            (
                "wrong head repository",
                lambda pr: pr["head"]["repo"].update(full_name="other/winget-pkgs"),
            ),
            ("wrong head SHA", lambda pr: pr["head"].update(sha="d" * 40)),
            ("wrong base SHA", lambda pr: pr["base"].update(sha="d" * 40)),
        )
        for name, mutate in cases:
            with self.subTest(name=name):
                pr = valid_pr()
                mutate(pr)
                with self.assertRaisesRegex(
                    ValueError, "does not match|not the verified upstream master"
                ):
                    PUBLISHER.verify_winget_pr(
                        pr, "datamitsu-v1.2.3", "b" * 40, "c" * 40
                    )

    def test_create_winget_pr_allows_unrelated_master_advance_before_post(self):
        snapshots = iter(
            [
                ("a" * 40, "b" * 40, "c" * 40),
                ("d" * 40, "b" * 40, "c" * 40),
            ]
        )
        url = "https://github.com/microsoft/winget-pkgs/pull/123"
        with (
            patch.object(
                PUBLISHER, "verified_winget_branch_snapshot", side_effect=snapshots
            ),
            patch.object(PUBLISHER, "list_winget_prs", side_effect=[[], []]),
            patch.object(PUBLISHER, "submit_winget_pr", return_value=url) as submit,
        ):
            result = PUBLISHER.create_winget_pr(
                "datamitsu/winget-pkgs",
                "microsoft/winget-pkgs",
                "datamitsu-v1.2.3",
                {"file": b"bytes"},
                "1.2.3",
                True,
            )
        self.assertEqual(result, url)
        submit.assert_called_once()

    def test_existing_branch_without_pr_never_retries_creation(self):
        with (
            patch.object(
                PUBLISHER,
                "verified_winget_branch_snapshot",
                return_value=("a" * 40, "b" * 40, "c" * 40),
            ),
            patch.object(PUBLISHER, "list_winget_prs", return_value=[]),
            patch.object(PUBLISHER, "submit_winget_pr") as submit,
            self.assertRaisesRegex(ValueError, "refusing a duplicate create"),
        ):
            PUBLISHER.create_winget_pr(
                "datamitsu/winget-pkgs",
                "microsoft/winget-pkgs",
                "datamitsu-v1.2.3",
                {"file": b"bytes"},
                "1.2.3",
                False,
            )
        submit.assert_not_called()

    def test_ambiguous_pr_create_reads_back_while_master_keeps_advancing(self):
        branch = "datamitsu-v1.2.3"
        files = {"manifests/d/example.yaml": b"expected bytes"}
        blob_sha = hashlib.sha1(
            b"blob "
            + str(len(files["manifests/d/example.yaml"])).encode()
            + b"\0"
            + files["manifests/d/example.yaml"]
        ).hexdigest()
        pr_base_sha = "f" * 40

        def current_pr():
            return {
                "state": "open",
                "number": 123,
                "base": {
                    "ref": "master",
                    "sha": pr_base_sha,
                    "repo": {"full_name": "microsoft/winget-pkgs"},
                },
                "head": {
                    "ref": branch,
                    "repo": {"full_name": "datamitsu/winget-pkgs"},
                    "sha": "b" * 40,
                },
            }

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
        master_sequence = "cdef01"
        master_read_count = 0
        reads_after_post = 0
        master_observations = []
        posts = []
        pr_visible = False

        def api(method, path, payload=None, expected=(200,), missing_ok=False):
            nonlocal pr_visible, master_read_count, reads_after_post, pr_base_sha
            if method == "POST" and path == "/repos/microsoft/winget-pkgs/pulls":
                posts.append(path)
                pr_base_sha = master_observations[-1]
                pr_visible = True
                raise TimeoutError("mocked lost PR creation response")
            if path == "/repos/microsoft/winget-pkgs/git/ref/heads/master":
                letter = master_sequence[master_read_count]
                master_read_count += 1
                sha = letter * 40
                master_observations.append(sha)
                if pr_visible:
                    reads_after_post += 1
                return {"object": {"sha": sha}}
            if path == f"/repos/datamitsu/winget-pkgs/git/ref/heads/{branch}":
                return {"ref": f"refs/heads/{branch}", "object": {"sha": "b" * 40}}
            if path == "/repos/microsoft/winget-pkgs/pulls/123":
                return current_pr()
            if "/compare/" in path:
                base, head = path.split("/compare/", 1)[1].split("...")
                rank = {letter * 40: index for index, letter in enumerate("acdef01")}
                self.assertLessEqual(rank[base], rank[head])
                return {
                    "base_commit": {"sha": base},
                    "merge_base_commit": {"sha": base},
                    "status": "ahead" if base != head else "identical",
                }
            if path.endswith("/git/commits/" + "b" * 40):
                return {"tree": {"sha": "head-tree"}, "parents": [{"sha": "a" * 40}]}
            if path.endswith("/git/commits/" + "a" * 40):
                return {"tree": {"sha": "base-tree"}}
            if "/git/trees/" in path:
                return {"truncated": False, "tree": trees[path.rsplit("/", 1)[1]]}
            if "/pulls?head=" in path:
                return [current_pr()] if pr_visible else []
            raise AssertionError(f"unexpected API call: {method} {path}")

        with (
            patch.object(PUBLISHER, "gh_api", side_effect=api),
            patch.object(PUBLISHER, "read_current", return_value=(None, None)),
        ):
            result = PUBLISHER.create_winget_pr(
                "datamitsu/winget-pkgs",
                "microsoft/winget-pkgs",
                branch,
                files,
                "1.2.3",
                True,
            )
        self.assertEqual(result, "https://github.com/microsoft/winget-pkgs/pull/123")
        self.assertEqual(len(posts), 1)
        self.assertEqual(master_read_count, len(master_observations))
        self.assertGreaterEqual(reads_after_post, 2)
        self.assertEqual(len(set(master_observations)), master_read_count)

    def test_ambiguous_pr_create_without_exact_receipt_does_not_retry(self):
        posts = []

        def api(method, path, payload=None, expected=(200,), missing_ok=False):
            if method == "POST" and path == "/repos/microsoft/winget-pkgs/pulls":
                posts.append(path)
                raise TimeoutError("mocked lost PR creation response")
            if "/pulls?head=" in path:
                return []
            raise AssertionError(f"unexpected API call: {method} {path}")

        with (
            patch.object(PUBLISHER, "gh_api", side_effect=api),
            self.assertRaisesRegex(ValueError, "refusing to create again"),
        ):
            PUBLISHER.submit_winget_pr(
                "datamitsu/winget-pkgs",
                "microsoft/winget-pkgs",
                "datamitsu-v1.2.3",
                "b" * 40,
                "a" * 40,
                {"file": b"bytes"},
                "1.2.3",
            )
        self.assertEqual(posts, ["/repos/microsoft/winget-pkgs/pulls"])


if __name__ == "__main__":
    unittest.main()
