import hashlib
import importlib.util
import io
import json
import sys
import tempfile
import unittest
import urllib.error
from contextlib import redirect_stdout
from email.message import Message
from pathlib import Path
from typing import Any
from unittest.mock import MagicMock, patch

SCRIPT = Path(__file__).with_name("publish-release-manifests.py")
SPEC = importlib.util.spec_from_file_location("publish_release_manifests", SCRIPT)
if SPEC is None or SPEC.loader is None:
    raise ImportError(f"cannot load {SCRIPT.name}")
PUBLISHER = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(PUBLISHER)


class ReleaseManifestTests(unittest.TestCase):
    OLD_WINGET_MANIFEST = (
        "manifests/d/datamitsu/datamitsu/0.7.2/datamitsu.datamitsu.yaml"
    )

    def setUp(self):
        token = patch.dict(PUBLISHER.os.environ, {"GH_TOKEN": "offline-fixture"})
        token.start()
        self.addCleanup(token.stop)

    def test_winget_compare_retries_only_http_422(self):
        repository = "microsoft/winget-pkgs"
        base, head = "a" * 40, "b" * 40
        url = f"https://api.github.com/repos/{repository}/compare/{base}...{head}?per_page=1&page=2"
        for codes, delays, failure in (
            ((422, 200), (1,), None),
            ((422, 422, 422, 422), (1, 2, 4), 422),
            ((403,), (), 403),
        ):
            with self.subTest(codes=codes):
                response = MagicMock()
                response.__enter__.return_value.status = 200
                response.__enter__.return_value.read.return_value = json.dumps(
                    {
                        "base_commit": {"sha": base},
                        "merge_base_commit": {"sha": base},
                        "status": "ahead",
                    }
                ).encode()
                outcomes = [
                    response
                    if code == 200
                    else urllib.error.HTTPError(
                        url, code, "test failure", Message(), io.BytesIO(b"{}")
                    )
                    for code in codes
                ]
                with (
                    patch.object(
                        PUBLISHER.urllib.request, "urlopen", side_effect=outcomes
                    ) as request,
                    patch("time.sleep") as sleep,
                ):
                    if failure is None:
                        PUBLISHER.require_ancestor(repository, base, head, "diverged")
                    else:
                        with self.assertRaisesRegex(ValueError, f"HTTP {failure}"):
                            PUBLISHER.require_ancestor(
                                repository, base, head, "diverged"
                            )
                    self.assertEqual(
                        [
                            (call.args[0].get_method(), call.args[0].full_url)
                            for call in request.call_args_list
                        ],
                        [("GET", url)] * len(codes),
                    )
                    self.assertEqual(
                        [call.args[0] for call in sleep.call_args_list], list(delays)
                    )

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
                base, head = path.split("/compare/", 1)[1].split("?", 1)[0].split("...")
                return {
                    "base_commit": {"sha": base},
                    "merge_base_commit": {"sha": base},
                    "status": "ahead" if base != head else "identical",
                }
            raise AssertionError(f"unexpected API call: {method} {path}")

        return api, calls, list_calls

    @staticmethod
    def git_blob_sha(content):
        return hashlib.sha1(
            b"blob " + str(len(content)).encode() + b"\0" + content
        ).hexdigest()

    @classmethod
    def git_tree(cls, files):
        root = {}
        for path, content in files.items():
            parts = path.split("/")
            node = root
            for part in parts[:-1]:
                child = node.setdefault(part, {})
                if not isinstance(child, dict):
                    raise TypeError(f"tree path collision at {path}")
                node = child
            if parts[-1] in node:
                raise AssertionError(f"duplicate tree path: {path}")
            node[parts[-1]] = content

        trees = {}

        def encode(node):
            entries = []
            for name, child in sorted(node.items()):
                if isinstance(child, dict):
                    entries.append(
                        {
                            "path": name,
                            "mode": "040000",
                            "type": "tree",
                            "sha": encode(child),
                        }
                    )
                else:
                    entries.append(
                        {
                            "path": name,
                            "mode": "100644",
                            "type": "blob",
                            "sha": cls.git_blob_sha(child),
                        }
                    )
            tree_sha = hashlib.sha1(
                json.dumps(entries, sort_keys=True, separators=(",", ":")).encode()
            ).hexdigest()
            trees[tree_sha] = entries
            return tree_sha

        return encode(root), trees

    @staticmethod
    def staged_dist(directory, version):
        dist = Path(directory) / "dist"
        dist.mkdir()
        checksums = []
        for suffix in PUBLISHER.ARCHES:
            extension = ".zip" if suffix.startswith("windows") else ".tar.gz"
            filename = f"datamitsu_{version}_{suffix}{extension}"
            content = f"fixture {suffix}".encode()
            (dist / filename).write_bytes(content)
            checksums.append(f"{hashlib.sha256(content).hexdigest()}  {filename}")
        (dist / "checksums.txt").write_text("\n".join(checksums) + "\n")
        return dist

    def winget_main_api(
        self,
        version,
        files,
        fork_files,
        upstream_files,
        prepared_files,
        fork_master_reads=None,
        fork_is_ancestor=True,
        upstream_master_reads=None,
        upstream_files_by_sha=None,
        existing_branch_sha=None,
        existing_parent_sha=None,
        existing_parent_files=None,
        existing_pr=None,
    ):
        fork_sha = "a" * 40
        upstream_sha = "b" * 40
        commit_sha = "c" * 40
        branch = f"datamitsu-v{version}"
        branch_ref = f"refs/heads/{branch}"
        branch_parent_sha = existing_parent_sha or fork_sha
        branch_parent_files = (
            existing_parent_files if existing_parent_files is not None else fork_files
        )
        fork_tree, fork_trees = self.git_tree(fork_files)
        parent_tree, parent_trees = self.git_tree(branch_parent_files)
        upstream_snapshots = {upstream_sha: upstream_files}
        upstream_snapshots.update(upstream_files_by_sha or {})
        upstream_master_values = upstream_master_reads or [upstream_sha]
        upstream_tree_shas = {}
        upstream_trees = {}
        for sha, snapshot in upstream_snapshots.items():
            tree_sha, tree_entries = self.git_tree(snapshot)
            upstream_tree_shas[sha] = tree_sha
            upstream_trees.update(tree_entries)
        prepared_tree, prepared_trees = self.git_tree(prepared_files)
        trees = {**fork_trees, **parent_trees, **upstream_trees, **prepared_trees}
        state: dict[str, Any] = {
            "branch_sha": existing_branch_sha,
            "fork_master_reads": 0,
            "fork_master_values": fork_master_reads or [fork_sha],
            "upstream_master_reads": 0,
            "upstream_master_values": upstream_master_values,
            "writes": [],
            "calls": [],
            "pull_requests": [existing_pr] if existing_pr is not None else [],
        }
        commits = {
            fork_sha: {
                "sha": fork_sha,
                "tree": {"sha": fork_tree},
                "parents": [{"sha": branch_parent_sha}]
                if branch_parent_sha != fork_sha
                else [],
            },
            branch_parent_sha: {
                "sha": branch_parent_sha,
                "tree": {"sha": parent_tree},
                "parents": [],
            },
            commit_sha: {
                "sha": commit_sha,
                "tree": {"sha": prepared_tree},
                "parents": [{"sha": branch_parent_sha}],
            },
        }
        upstream_parents = [fork_sha, *upstream_master_values[:-1]]
        for sha, parent_sha in zip(upstream_master_values, upstream_parents):
            commits[sha] = {
                "sha": sha,
                "tree": {"sha": upstream_tree_shas[sha]},
                "parents": [{"sha": parent_sha}],
            }
        release = {
            "draft": False,
            "prerelease": False,
            "tag_name": f"v{version}",
            "published_at": "2026-01-02T03:04:05Z",
        }

        def api(
            method: str,
            path: str,
            payload: Any = None,
            expected: tuple[int, ...] = (200,),
            missing_ok: bool = False,
        ) -> Any:
            state["calls"].append((method, path, payload))
            if method == "POST":
                state["writes"].append((path, payload))
            if path == f"/repos/datamitsu/datamitsu/releases/tags/v{version}":
                return release
            if path == "/repos/microsoft/winget-pkgs/git/ref/heads/master":
                index = state["upstream_master_reads"]
                state["upstream_master_reads"] += 1
                values = state["upstream_master_values"]
                return {"object": {"sha": values[min(index, len(values) - 1)]}}
            if path == "/repos/datamitsu/winget-pkgs/git/ref/heads/master":
                index = state["fork_master_reads"]
                state["fork_master_reads"] += 1
                values = state["fork_master_values"]
                return {"object": {"sha": values[min(index, len(values) - 1)]}}
            if path == f"/repos/datamitsu/winget-pkgs/git/ref/heads/{branch}":
                if state["branch_sha"] is None:
                    if missing_ok:
                        return None
                    raise AssertionError("release branch ref is missing")
                return {"ref": branch_ref, "object": {"sha": state["branch_sha"]}}
            if "/compare/" in path:
                base, head = path.split("/compare/", 1)[1].split("?", 1)[0].split("...")
                lineage = []
                for sha in (branch_parent_sha, fork_sha, *upstream_master_values):
                    if sha not in lineage:
                        lineage.append(sha)
                rank = {sha: index for index, sha in enumerate(lineage)}
                valid = (
                    base in rank
                    and head in rank
                    and rank[base] < rank[head]
                    and not (base == fork_sha and not fork_is_ancestor)
                )
                return {
                    "base_commit": {"sha": base},
                    "merge_base_commit": {"sha": base if valid else "d" * 40},
                    "status": "ahead" if valid else "diverged",
                }
            if "/git/commits/" in path:
                commit = commits.get(path.rsplit("/", 1)[1])
                if commit is None:
                    raise AssertionError(f"unexpected commit lookup: {path}")
                return commit
            if "/git/trees/" in path:
                tree = trees.get(path.rsplit("/", 1)[1])
                if tree is None:
                    raise AssertionError(f"unexpected tree lookup: {path}")
                return {"truncated": False, "tree": tree}
            if method == "POST" and path == "/repos/datamitsu/winget-pkgs/git/blobs":
                content = PUBLISHER.base64.b64decode(payload["content"])
                self.assertIn(content, files.values())
                return {"sha": self.git_blob_sha(content)}
            if method == "POST" and path == "/repos/datamitsu/winget-pkgs/git/trees":
                self.assertEqual(payload["base_tree"], fork_tree)
                self.assertEqual(
                    {entry["path"] for entry in payload["tree"]}, set(files)
                )
                for entry in payload["tree"]:
                    self.assertEqual(entry["type"], "blob")
                    self.assertEqual(entry["mode"], "100644")
                    self.assertEqual(
                        entry["sha"], self.git_blob_sha(files[entry["path"]])
                    )
                return {"sha": prepared_tree}
            if method == "POST" and path == "/repos/datamitsu/winget-pkgs/git/commits":
                self.assertEqual(payload["tree"], prepared_tree)
                self.assertEqual(payload["parents"], [fork_sha])
                return {"sha": commit_sha, "tree": {"sha": prepared_tree}}
            if method == "POST" and path == "/repos/datamitsu/winget-pkgs/git/refs":
                self.assertEqual(payload, {"ref": branch_ref, "sha": commit_sha})
                state["branch_sha"] = commit_sha
                return {"ref": branch_ref, "object": {"sha": commit_sha}}
            if "/pulls?head=" in path:
                return list(state["pull_requests"])
            if method == "POST" and path == "/repos/microsoft/winget-pkgs/pulls":
                self.assertEqual(payload["head"], f"datamitsu:{branch}")
                self.assertEqual(payload["base"], "master")
                pr = {
                    "state": "open",
                    "number": 123,
                    "base": {
                        "ref": "master",
                        "sha": upstream_master_values[-1],
                        "repo": {"full_name": "microsoft/winget-pkgs"},
                    },
                    "head": {
                        "ref": branch,
                        "sha": commit_sha,
                        "repo": {"full_name": "datamitsu/winget-pkgs"},
                    },
                }
                state["pull_requests"].append(pr)
                return {"number": 123}
            if path == "/repos/microsoft/winget-pkgs/pulls/123":
                return state["pull_requests"][-1]
            raise AssertionError(f"unexpected API call: {method} {path}")

        return api, state, fork_sha, upstream_sha, commit_sha

    def run_winget_main(self, version, dist, output, api):
        stdout = io.StringIO()
        with (
            patch.object(PUBLISHER, "gh_api", side_effect=api),
            patch.object(PUBLISHER, "read_current", return_value=(None, None)),
            patch.object(
                sys,
                "argv",
                [
                    "publish-release-manifests.py",
                    "winget",
                    str(dist),
                    version,
                    "e" * 40,
                ],
            ),
            patch.dict(PUBLISHER.os.environ, {"GITHUB_OUTPUT": str(output)}),
            patch.object(
                PUBLISHER.urllib.request,
                "urlopen",
                side_effect=AssertionError("unexpected network request"),
            ),
            redirect_stdout(stdout),
        ):
            PUBLISHER.main()
        return stdout.getvalue()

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

        def read_master(repository):
            self.assertEqual(repository, "microsoft/winget-pkgs")
            return master_sha

        def verify_directory(repository, ref, observed_version, expected_files):
            reads.append((repository, ref, observed_version))
            self.assertEqual(repository, "microsoft/winget-pkgs")
            self.assertEqual(ref, master_sha)
            self.assertEqual(observed_version, version)
            self.assertEqual(expected_files, contents)
            return True

        with (
            patch.object(PUBLISHER, "read_winget_master_sha", side_effect=read_master),
            patch.object(
                PUBLISHER,
                "verify_winget_version_directory",
                side_effect=verify_directory,
            ),
        ):
            self.assertEqual(
                PUBLISHER.publish_winget(args, assets, "2026-01-01"), "upstream"
            )

        self.assertEqual(
            reads,
            [
                ("microsoft/winget-pkgs", master_sha, version),
                ("microsoft/winget-pkgs", master_sha, version),
            ],
        )

    def test_main_winget_builds_fork_based_branch_and_reads_pr_id(self):
        version = "1.2.3"
        with tempfile.TemporaryDirectory() as directory:
            dist = self.staged_dist(directory, version)
            assets = PUBLISHER.validate_dist(dist, version, "e" * 40)
            files = PUBLISHER.winget_files(
                version, "datamitsu/datamitsu", assets, "2026-01-02"
            )
            old_files = {self.OLD_WINGET_MANIFEST: b"older version"}
            workflow = ".github/workflows/domain-validation-assist.lock.yml"
            fork_files = dict(old_files)
            upstream_files = {**old_files, workflow: b"upstream-only workflow"}
            prepared_files = {**old_files, **files}
            api, state, fork_sha, upstream_sha, commit_sha = self.winget_main_api(
                version, files, fork_files, upstream_files, prepared_files
            )
            output = Path(directory) / "github-output"

            stdout = self.run_winget_main(version, dist, output, api)

            receipt = "https://github.com/microsoft/winget-pkgs/pull/123"
            self.assertEqual(stdout, f"WinGet manifest: {receipt}\n")
            self.assertEqual(output.read_text(), f"winget_receipt={receipt}\n")
            self.assertEqual(state["branch_sha"], commit_sha)
            self.assertEqual(
                set(prepared_files) - set(fork_files),
                set(files),
            )
            self.assertIn(workflow, upstream_files)
            self.assertNotIn(workflow, fork_files)
            self.assertNotIn(workflow, prepared_files)
            tree_payload = next(
                payload
                for path, payload in state["writes"]
                if path == "/repos/datamitsu/winget-pkgs/git/trees"
            )
            self.assertEqual(tree_payload["base_tree"], self.git_tree(fork_files)[0])
            self.assertEqual(
                {entry["path"] for entry in tree_payload["tree"]}, set(files)
            )
            commit_payload = next(
                payload
                for path, payload in state["writes"]
                if path == "/repos/datamitsu/winget-pkgs/git/commits"
            )
            self.assertEqual(commit_payload["parents"], [fork_sha])
            ref_writes = [
                payload
                for path, payload in state["writes"]
                if path == "/repos/datamitsu/winget-pkgs/git/refs"
            ]
            self.assertEqual(
                ref_writes,
                [{"ref": "refs/heads/datamitsu-v1.2.3", "sha": commit_sha}],
            )
            self.assertEqual(len(state["pull_requests"]), 1)
            self.assertEqual(state["pull_requests"][0]["head"]["sha"], commit_sha)
            self.assertEqual(state["pull_requests"][0]["base"]["sha"], upstream_sha)
            self.assertIn(
                (
                    "GET",
                    f"/repos/microsoft/winget-pkgs/compare/{fork_sha}...{upstream_sha}?per_page=1&page=2",
                    None,
                ),
                state["calls"],
            )

    def test_existing_winget_pr_survives_a_fork_master_sync(self):
        version = "1.2.3"
        with tempfile.TemporaryDirectory() as directory:
            dist = self.staged_dist(directory, version)
            assets = PUBLISHER.validate_dist(dist, version, "e" * 40)
            files = PUBLISHER.winget_files(
                version, "datamitsu/datamitsu", assets, "2026-01-02"
            )
            old_files = {self.OLD_WINGET_MANIFEST: b"older version"}
            workflow = ".github/workflows/domain-validation-assist.lock.yml"
            fork_files = {**old_files, workflow: b"synced workflow"}
            upstream_files = dict(fork_files)
            prepared_files = {**old_files, **files}
            fork_parent_sha = "9" * 40
            existing_head = "c" * 40
            upstream_sha = "b" * 40
            branch = f"datamitsu-v{version}"
            existing_pr = {
                "state": "open",
                "number": 123,
                "base": {
                    "ref": "master",
                    "sha": upstream_sha,
                    "repo": {"full_name": "microsoft/winget-pkgs"},
                },
                "head": {
                    "ref": branch,
                    "sha": existing_head,
                    "repo": {"full_name": "datamitsu/winget-pkgs"},
                },
            }
            api, state, fork_sha, _, commit_sha = self.winget_main_api(
                version,
                files,
                fork_files,
                upstream_files,
                prepared_files,
                existing_branch_sha=existing_head,
                existing_parent_sha=fork_parent_sha,
                existing_parent_files=old_files,
                existing_pr=existing_pr,
            )

            output = Path(directory) / "github-output"
            stdout = self.run_winget_main(version, dist, output, api)

            receipt = "https://github.com/microsoft/winget-pkgs/pull/123"
            self.assertEqual(stdout, f"WinGet manifest: {receipt}\n")
            self.assertEqual(output.read_text(), f"winget_receipt={receipt}\n")
            self.assertNotEqual(fork_sha, fork_parent_sha)
            self.assertEqual(commit_sha, existing_head)
            self.assertEqual(state["fork_master_reads"], 1)
            self.assertEqual(state["writes"], [])
            self.assertIn(
                (
                    "GET",
                    f"/repos/microsoft/winget-pkgs/compare/{fork_parent_sha}...{upstream_sha}?per_page=1&page=2",
                    None,
                ),
                state["calls"],
            )

    def test_main_winget_confirms_exact_upstream_version_before_ref(self):
        version = "1.2.3"
        with tempfile.TemporaryDirectory() as directory:
            dist = self.staged_dist(directory, version)
            assets = PUBLISHER.validate_dist(dist, version, "e" * 40)
            files = PUBLISHER.winget_files(
                version, "datamitsu/datamitsu", assets, "2026-01-02"
            )
            old_files = {self.OLD_WINGET_MANIFEST: b"older version"}
            workflow = ".github/workflows/domain-validation-assist.lock.yml"
            fork_files = dict(old_files)
            upstream_files = {**old_files, workflow: b"upstream-only workflow"}
            latest_master = "d" * 40
            exact_upstream_files = {**upstream_files, **files}
            upstream_sha = "b" * 40
            api, state, _, _, _ = self.winget_main_api(
                version,
                files,
                fork_files,
                upstream_files,
                {**old_files, **files},
                upstream_master_reads=[upstream_sha, latest_master],
                upstream_files_by_sha={latest_master: exact_upstream_files},
            )

            output = Path(directory) / "github-output"
            stdout = self.run_winget_main(version, dist, output, api)

            self.assertEqual(stdout, "WinGet manifest: upstream\n")
            self.assertEqual(output.read_text(), "winget_receipt=upstream\n")
            self.assertFalse(
                any(
                    path == "/repos/datamitsu/winget-pkgs/git/refs"
                    for path, _ in state["writes"]
                )
            )
            self.assertFalse(
                any(
                    path == "/repos/microsoft/winget-pkgs/pulls"
                    for path, _ in state["writes"]
                )
            )
            self.assertEqual(state["upstream_master_reads"], 3)

    def test_main_winget_rejects_divergence_and_occupied_version_directories(self):
        version = "1.2.3"
        for scenario in (
            "diverged fork",
            "partial fork directory",
            "extra upstream file",
        ):
            with (
                self.subTest(scenario=scenario),
                tempfile.TemporaryDirectory() as directory,
            ):
                dist = self.staged_dist(directory, version)
                assets = PUBLISHER.validate_dist(dist, version, "e" * 40)
                files = PUBLISHER.winget_files(
                    version, "datamitsu/datamitsu", assets, "2026-01-02"
                )
                old_files = {self.OLD_WINGET_MANIFEST: b"older version"}
                workflow = ".github/workflows/domain-validation-assist.lock.yml"
                fork_files = dict(old_files)
                upstream_files = {**old_files, workflow: b"upstream-only workflow"}
                fork_is_ancestor = True
                message = (
                    "WinGet version directory has incomplete or extra manifest files"
                )
                if scenario == "diverged fork":
                    fork_is_ancestor = False
                    message = "fork master is not an ancestor of upstream master"
                elif scenario == "partial fork directory":
                    path, content = next(iter(files.items()))
                    fork_files[path] = content
                else:
                    upstream_files[
                        f"manifests/d/datamitsu/datamitsu/{version}/unexpected.yaml"
                    ] = b"extra file"
                prepared_files = {**old_files, **files}
                api, state, _, _, _ = self.winget_main_api(
                    version,
                    files,
                    fork_files,
                    upstream_files,
                    prepared_files,
                    fork_is_ancestor=fork_is_ancestor,
                )

                with self.assertRaisesRegex(ValueError, message):
                    self.run_winget_main(
                        version, dist, Path(directory) / "github-output", api
                    )
                self.assertEqual(state["writes"], [])

    def test_main_winget_rechecks_fork_master_before_creating_ref(self):
        version = "1.2.3"
        with tempfile.TemporaryDirectory() as directory:
            dist = self.staged_dist(directory, version)
            assets = PUBLISHER.validate_dist(dist, version, "e" * 40)
            files = PUBLISHER.winget_files(
                version, "datamitsu/datamitsu", assets, "2026-01-02"
            )
            old_files = {self.OLD_WINGET_MANIFEST: b"older version"}
            workflow = ".github/workflows/domain-validation-assist.lock.yml"
            api, state, _, _, _ = self.winget_main_api(
                version,
                files,
                old_files,
                {**old_files, workflow: b"upstream-only workflow"},
                {**old_files, **files},
                fork_master_reads=["a" * 40, "d" * 40],
            )

            with self.assertRaisesRegex(ValueError, "fork master changed before"):
                self.run_winget_main(
                    version, dist, Path(directory) / "github-output", api
                )

            self.assertFalse(
                any(
                    path == "/repos/datamitsu/winget-pkgs/git/refs"
                    for path, _ in state["writes"]
                )
            )
            self.assertFalse(
                any(
                    path == "/repos/microsoft/winget-pkgs/pulls"
                    for path, _ in state["writes"]
                )
            )

    def test_winget_version_directory_requires_exact_files(self):
        version = "1.2.3"
        files = {
            f"manifests/d/datamitsu/datamitsu/{version}/one.yaml": b"one",
            f"manifests/d/datamitsu/datamitsu/{version}/two.yaml": b"two",
            f"manifests/d/datamitsu/datamitsu/{version}/three.yaml": b"three",
        }
        entries = {
            Path(path).name: {
                "type": "blob",
                "mode": "100644",
                "sha": self.git_blob_sha(content),
            }
            for path, content in files.items()
        }
        with patch.object(
            PUBLISHER, "read_winget_version_directory", return_value=entries
        ):
            self.assertTrue(
                PUBLISHER.verify_winget_version_directory(
                    "microsoft/winget-pkgs", "a" * 40, version, files
                )
            )
        incomplete = dict(list(entries.items())[:-1])
        extra = {**entries, "extra.yaml": entries["one.yaml"]}
        for invalid in (incomplete, extra):
            with (
                patch.object(
                    PUBLISHER,
                    "read_winget_version_directory",
                    return_value=invalid,
                ),
                self.assertRaisesRegex(ValueError, "incomplete or extra"),
            ):
                PUBLISHER.verify_winget_version_directory(
                    "microsoft/winget-pkgs", "a" * 40, version, files
                )
        wrong_bytes = dict(entries)
        wrong_bytes["one.yaml"] = {**entries["one.yaml"], "sha": "f" * 40}
        with (
            patch.object(
                PUBLISHER,
                "read_winget_version_directory",
                return_value=wrong_bytes,
            ),
            self.assertRaisesRegex(ValueError, "different bytes"),
        ):
            PUBLISHER.verify_winget_version_directory(
                "microsoft/winget-pkgs", "a" * 40, version, files
            )
        with patch.object(
            PUBLISHER, "read_winget_version_directory", return_value=None
        ):
            self.assertFalse(
                PUBLISHER.verify_winget_version_directory(
                    "microsoft/winget-pkgs", "a" * 40, version, files
                )
            )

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
                        path.endswith(
                            "/compare/"
                            + "a" * 40
                            + "..."
                            + "c" * 40
                            + "?per_page=1&page=2"
                        )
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
                        "sha": "b" * 40,
                        "tree": {"sha": "head-tree"},
                        "parents": [{"sha": "a" * 40}],
                    }
                if path.endswith("/git/commits/" + "a" * 40):
                    return {"sha": "a" * 40, "tree": {"sha": "base-tree"}}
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
                    "sha": "b" * 40,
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
                if path.endswith(
                    "/compare/" + "a" * 40 + "..." + "d" * 40 + "?per_page=1&page=2"
                ):
                    return {
                        "base_commit": {"sha": "a" * 40},
                        "merge_base_commit": {"sha": "a" * 40},
                        "status": "ahead",
                    }
                if path.endswith(
                    "/compare/" + "d" * 40 + "..." + "e" * 40 + "?per_page=1&page=2"
                ):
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
                base, head = path.split("/compare/", 1)[1].split("?", 1)[0].split("...")
                rank = {letter * 40: index for index, letter in enumerate("acdef01")}
                self.assertLessEqual(rank[base], rank[head])
                return {
                    "base_commit": {"sha": base},
                    "merge_base_commit": {"sha": base},
                    "status": "ahead" if base != head else "identical",
                }
            if path.endswith("/git/commits/" + "b" * 40):
                return {
                    "sha": "b" * 40,
                    "tree": {"sha": "head-tree"},
                    "parents": [{"sha": "a" * 40}],
                }
            if path.endswith("/git/commits/" + "a" * 40):
                return {"sha": "a" * 40, "tree": {"sha": "base-tree"}}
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
