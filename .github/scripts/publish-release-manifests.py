import argparse
import base64
import hashlib
import json
import os
import re
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

# cspell:ignore livecheck postflight

VERSION_RE = re.compile(r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\Z")
SHA256_RE = re.compile(r"[0-9a-f]{64}\Z")
ARCHES = {
    "darwin_amd64": "darwin/amd64",
    "darwin_arm64": "darwin/arm64",
    "linux_amd64": "linux/amd64",
    "linux_arm64": "linux/arm64",
    "windows_amd64": "windows/amd64",
    "windows_arm64": "windows/arm64",
}
GH_API = "https://api.github.com"


def require(condition, message):
    if not condition:
        raise ValueError(message)


def command(*args, input=None):
    return subprocess.run(args, check=True, input=input, capture_output=True).stdout


def gh_api(method, path, payload=None, expected=(200,), missing_ok=False):
    token = os.environ.get("GH_TOKEN")
    require(token, "GH_TOKEN is required for destination API operations")
    data = (
        None if payload is None else json.dumps(payload, separators=(",", ":")).encode()
    )
    request = urllib.request.Request(
        GH_API + path,
        data=data,
        method=method,
        headers={
            "Authorization": f"Bearer {token}",
            "Accept": "application/vnd.github+json",
            "X-GitHub-Api-Version": "2022-11-28",
            **({"Content-Type": "application/json"} if data else {}),
        },
    )
    try:
        with urllib.request.urlopen(request, timeout=30) as response:
            require(
                response.status in expected,
                f"unexpected GitHub API status {response.status} for {path}",
            )
            body = response.read()
            return json.loads(body) if body else None
    except urllib.error.HTTPError as error:
        with error:
            body = error.read()
        try:
            body_json = json.loads(body) if body else None
        except json.JSONDecodeError:
            body_json = None
        if (
            method == "GET"
            and missing_ok
            and error.code == 404
            and isinstance(body_json, dict)
            and body_json.get("message") == "Not Found"
            and isinstance(body_json.get("documentation_url"), str)
            and body_json.get("status", "404") == "404"
        ):
            return None
        raise ValueError(
            f"GitHub API {method} {path} failed with HTTP {error.code}"
        ) from error


def digest(path):
    with Path(path).open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def validate_dist(dist, version, source_sha):
    require(
        re.fullmatch(r"[0-9a-f]{40}", source_sha) is not None,
        "SOURCE_SHA must be a full lowercase Git SHA",
    )
    root = Path(dist).resolve(strict=True)
    require(root.is_dir(), "DIST must be a directory")
    checksums_path = root / "checksums.txt"
    require(checksums_path.is_file(), "DIST lacks GoReleaser checksums.txt")
    checksums = {}
    for line in checksums_path.read_text(encoding="ascii").splitlines():
        match = re.fullmatch(r"([0-9a-f]{64})  ([^\s]+)", line)
        if match is None or match.group(2) in checksums:
            raise ValueError("invalid checksums.txt")
        checksums[match.group(2)] = match.group(1)
    assets = {}
    for suffix in ARCHES:
        ext = ".zip" if suffix.startswith("windows") else ".tar.gz"
        filename = f"datamitsu_{version}_{suffix}{ext}"
        path = root / filename
        require(
            path.is_file() and path.stat().st_size > 0,
            f"missing staged asset: {filename}",
        )
        require(
            checksums.get(filename) == digest(path),
            f"GoReleaser checksum mismatch for {filename}",
        )
        assets[filename] = path
    return assets


def url(repository, version, filename):
    return f"https://github.com/{repository}/releases/download/v{version}/{filename}"


def read_current(repository, branch, path):
    encoded = urllib.parse.quote(path, safe="/")
    response = gh_api(
        "GET",
        f"/repos/{repository}/contents/{encoded}?ref={urllib.parse.quote(branch)}",
        expected=(200,),
        missing_ok=True,
    )
    if response is None:
        return None, None
    require(response.get("type") == "file", f"unexpected object at {repository}:{path}")
    content = base64.b64decode(response["content"], validate=False)
    require(
        base64.b64encode(content).decode().rstrip("=")
        == response["content"].replace("\n", "").rstrip("="),
        "invalid GitHub contents encoding",
    )
    return content, response["sha"]


def atomic_commit(repository, branch, path, content, message, expected_sha):
    ref = gh_api(
        "GET",
        f"/repos/{repository}/git/ref/heads/{urllib.parse.quote(branch, safe='')}",
    )
    parent = ref["object"]["sha"]
    blob = gh_api(
        "POST",
        f"/repos/{repository}/git/blobs",
        {"content": base64.b64encode(content).decode(), "encoding": "base64"},
        expected=(201,),
    )
    commit_tree = gh_api("GET", f"/repos/{repository}/git/commits/{parent}")["tree"][
        "sha"
    ]
    tree = gh_api(
        "POST",
        f"/repos/{repository}/git/trees",
        {
            "base_tree": commit_tree,
            "tree": [
                {"path": path, "mode": "100644", "type": "blob", "sha": blob["sha"]}
            ],
        },
        expected=(201,),
    )
    commit = gh_api(
        "POST",
        f"/repos/{repository}/git/commits",
        {"message": message, "tree": tree["sha"], "parents": [parent]},
        expected=(201,),
    )
    _, current_sha = read_current(repository, branch, path)
    require(current_sha == expected_sha, "destination manifest changed during update")
    current_ref = gh_api(
        "GET",
        f"/repos/{repository}/git/ref/heads/{urllib.parse.quote(branch, safe='')}",
    )
    require(
        current_ref.get("object", {}).get("sha") == parent,
        "destination branch changed during update",
    )
    result = gh_api(
        "PATCH",
        f"/repos/{repository}/git/refs/heads/{urllib.parse.quote(branch, safe='')}",
        {"sha": commit["sha"], "force": False},
        expected=(200,),
    )
    require(
        result["object"]["sha"] == commit["sha"],
        "destination ref did not advance to proposed commit",
    )


def repairable_scoop_urls(current, expected, version):
    try:
        observed = json.loads(current.decode("utf-8"))
        canonical = json.loads(expected.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        return False
    if not isinstance(observed, dict) or observed.get("version") != version:
        return False
    old_urls = {
        "64bit": "https://github.com/datamitsu/datamitsu/releases/download/v#{version}/datamitsu_#{version}_windows_amd64.zip",
        "arm64": "https://github.com/datamitsu/datamitsu/releases/download/v#{version}/datamitsu_#{version}_windows_arm64.zip",
    }
    expected_architecture = canonical.get("architecture")
    normalized = json.loads(json.dumps(observed))
    architecture = normalized.get("architecture")
    if not isinstance(architecture, dict) or set(architecture) != set(old_urls):
        return False
    for key, legacy_url in old_urls.items():
        entry = architecture.get(key)
        if not isinstance(entry, dict) or entry.get("url") != legacy_url:
            return False
        entry["url"] = expected_architecture[key]["url"]
    return normalized == canonical


def compare_upgrade(target, current, version):
    text = current.decode("utf-8")
    if target == "homebrew":
        match = re.search(
            r'^\s*version "([0-9]+\.[0-9]+\.[0-9]+)"\s*$', text, re.MULTILINE
        )
    elif target == "scoop":
        try:
            old = json.loads(text)["version"]
            require(
                VERSION_RE.fullmatch(old) is not None, "invalid current Scoop version"
            )
            require(
                tuple(map(int, version.split("."))) > tuple(map(int, old.split("."))),
                "refusing Scoop downgrade or duplicate-version update",
            )
            return
        except (KeyError, json.JSONDecodeError) as error:
            raise ValueError("cannot determine current Scoop version") from error
    else:
        raise ValueError("unknown mutable manifest target")
    if match is None:
        raise ValueError(f"cannot determine current {target} version")
    require(
        tuple(map(int, version.split(".")))
        > tuple(map(int, match.group(1).split("."))),
        f"refusing {target} downgrade or duplicate-version update",
    )


def homebrew(version, repository, assets):
    def block(suffix, platform):
        ext = ".zip" if suffix.startswith("windows") else ".tar.gz"
        filename = f"datamitsu_{version}_{suffix}{ext}"
        return f'      sha256 "{digest(assets[filename])}"\n      url "https://github.com/{repository}/releases/download/v#{{version}}/datamitsu_#{{version}}_{suffix}{ext}"'

    return (
        f'''# This file was generated by GoReleaser. DO NOT EDIT.\ncask "datamitsu" do\n  version "{version}"\n\n  on_macos do\n    on_arm do\n{block("darwin_arm64", "arm64")}\n    end\n    on_intel do\n{block("darwin_amd64", "amd64")}\n    end\n  end\n  on_linux do\n    on_arm do\n{block("linux_arm64", "arm64")}\n    end\n    on_intel do\n{block("linux_amd64", "amd64")}\n    end\n  end\n\n  name "datamitsu"\n  desc "Configuration management and binary distribution tool."\n  homepage "https://datamitsu.com/"\n\n  livecheck do\n    skip "Auto-generated on release."\n  end\n\n  binary "datamitsu"\n  bash_completion "completions/datamitsu.bash"\n  zsh_completion "completions/_datamitsu"\n  fish_completion "completions/datamitsu.fish"\n\n  postflight_steps do\n    on_macos do\n      run "/usr/bin/xattr", args: ["-dr", "com.apple.quarantine", "{{{{staged_path}}}}/datamitsu"]\n    end\n  end\n\n  zap :not_required\nend\n'''
    ).encode()


def scoop(version, repository, assets):
    architecture = {}
    for key, suffix in (("64bit", "windows_amd64"), ("arm64", "windows_arm64")):
        filename = f"datamitsu_{version}_{suffix}.zip"
        architecture[key] = {
            "url": url(repository, version, f"datamitsu_{version}_{suffix}.zip"),
            "bin": ["datamitsu.exe"],
            "hash": digest(assets[filename]),
        }
    return (
        json.dumps(
            {
                "version": version,
                "architecture": architecture,
                "homepage": "https://datamitsu.com/",
                "license": "MIT",
                "description": "Configuration management and binary distribution tool.\nJavaScript-configurable tool orchestration for linting and development workflows.",
            },
            indent=4,
        )
        + "\n"
    ).encode()


def winget_files(version, repository, assets, release_date):
    installers = []
    for arch, suffix in (("x64", "windows_amd64"), ("arm64", "windows_arm64")):
        filename = f"datamitsu_{version}_{suffix}.zip"
        installers.append(
            f"  - Architecture: {arch}\n    NestedInstallerType: portable\n    NestedInstallerFiles:\n      - RelativeFilePath: datamitsu.exe\n        PortableCommandAlias: datamitsu\n    InstallerUrl: {url(repository, version, filename)}\n    InstallerSha256: {digest(assets[filename])}\n    UpgradeBehavior: uninstallPrevious"
        )
    base = f"""# This file was generated by GoReleaser. DO NOT EDIT.\nPackageIdentifier: datamitsu.datamitsu\nPackageVersion: {version}\n"""
    files = {
        f"manifests/d/datamitsu/datamitsu/{version}/datamitsu.datamitsu.yaml": base
        + "DefaultLocale: en-US\nManifestType: version\nManifestVersion: 1.28.0\n",
        f"manifests/d/datamitsu/datamitsu/{version}/datamitsu.datamitsu.installer.yaml": base
        + f'InstallerLocale: en-US\nInstallerType: zip\nReleaseDate: "{release_date}"\nInstallers:\n'
        + "\n".join(installers)
        + "\nManifestType: installer\nManifestVersion: 1.28.0\n",
        f"manifests/d/datamitsu/datamitsu/{version}/datamitsu.datamitsu.locale.en-US.yaml": base
        + "PackageLocale: en-US\nPublisher: datamitsu\nPublisherUrl: https://datamitsu.com/\nPublisherSupportUrl: https://github.com/datamitsu/datamitsu/issues/new\nPackageName: datamitsu\nPackageUrl: https://datamitsu.com/\nLicense: mit\nLicenseUrl: https://github.com/datamitsu/datamitsu/blob/main/LICENSE\nCopyright: datamitsu contributors\nCopyrightUrl: https://github.com/datamitsu/datamitsu/blob/main/LICENSE\nShortDescription: Configuration management and binary distribution tool.\nDescription: |-\n  Configuration management and binary distribution tool.\n  JavaScript-configurable tool orchestration for linting and development workflows.\nMoniker: datamitsu\nTags:\n  - golang\n  - cli\n  - devtools\nReleaseNotesUrl: "
        + f"https://github.com/{repository}/releases/tag/v{version}\nManifestType: defaultLocale\nManifestVersion: 1.28.0\n",
    }
    return {name: content.encode() for name, content in files.items()}


def publish_mutable(target, args, assets):
    repositories = {
        "homebrew": ("datamitsu/homebrew-tap", "main", "Casks/datamitsu.rb"),
        "scoop": ("datamitsu/scoop-bucket", "main", "datamitsu.json"),
    }
    repo, branch, path = repositories[target]
    current, current_sha = read_current(repo, branch, path)
    content = (
        homebrew(args.version, args.source, assets)
        if target == "homebrew"
        else scoop(args.version, args.source, assets)
    )
    if current == content:
        return
    if current is not None and (
        target != "scoop" or not repairable_scoop_urls(current, content, args.version)
    ):
        compare_upgrade(target, current, args.version)
    atomic_commit(
        repo,
        branch,
        path,
        content,
        f"chore: update datamitsu {target} to {args.version}",
        current_sha,
    )


def tree_delta(repository, before_sha, after_sha, expected_files, prefix=""):
    allowed = set(expected_files)
    changed = set()

    def walk(old_sha, new_sha, path):
        if old_sha == new_sha:
            return
        if path and not any(
            item == path or item.startswith(path + "/") for item in allowed
        ):
            raise ValueError(f"WinGet branch diff has unrelated path: {path}")
        old_entries = (
            read_tree_entries(repository, old_sha) if old_sha is not None else {}
        )
        new_entries = read_tree_entries(repository, new_sha)
        for name in old_entries.keys() | new_entries.keys():
            child_path = f"{path}/{name}" if path else name
            old = old_entries.get(name)
            new = new_entries.get(name)
            if old == new:
                continue
            is_expected_file = child_path in allowed
            contains_allowed = any(
                item.startswith(child_path + "/") for item in allowed
            )
            if is_expected_file:
                if not (
                    new is not None
                    and new["type"] == "blob"
                    and new["mode"] == "100644"
                ):
                    raise ValueError(
                        f"WinGet branch is missing expected manifest: {child_path}"
                    )
                content = expected_files[child_path]
                expected_sha = hashlib.sha1(
                    b"blob " + str(len(content)).encode() + b"\0" + content
                ).hexdigest()
                require(
                    new["sha"] == expected_sha, f"WinGet branch differs: {child_path}"
                )
                changed.add(child_path)
            elif contains_allowed:
                require(
                    (old is None or old["type"] == "tree")
                    and (new is None or new["type"] == "tree"),
                    f"WinGet expected manifest path has a non-directory ancestor: {child_path}",
                )
                walk(
                    old["sha"] if old else None, new["sha"] if new else None, child_path
                )
            else:
                raise ValueError(f"WinGet branch diff has unrelated path: {child_path}")

    walk(before_sha, after_sha, prefix)
    require(changed == allowed, "WinGet branch diff has unrelated or missing manifests")


def read_tree_entries(repository, tree_sha):
    response = gh_api("GET", f"/repos/{repository}/git/trees/{tree_sha}")
    require(
        response.get("truncated") is False,
        "truncated WinGet tree; refusing incomplete diff",
    )
    entries = response.get("tree")
    require(isinstance(entries, list), "invalid WinGet tree response")
    result = {}
    for entry in entries:
        require(
            isinstance(entry, dict)
            and isinstance(entry.get("path"), str)
            and entry["path"]
            and "/" not in entry["path"]
            and isinstance(entry.get("type"), str)
            and isinstance(entry.get("sha"), str)
            and isinstance(entry.get("mode"), str)
            and entry["path"] not in result,
            "invalid or duplicate path in WinGet tree response",
        )
        result[entry["path"]] = {key: entry[key] for key in ("type", "mode", "sha")}
    return result


def read_winget_version_directory(repository, commit_sha, version):
    commit = gh_api("GET", f"/repos/{repository}/git/commits/{commit_sha}")
    require(
        commit.get("sha") == commit_sha,
        "WinGet commit SHA does not match the requested SHA",
    )
    tree_sha = commit.get("tree", {}).get("sha")
    require(isinstance(tree_sha, str), "invalid WinGet commit tree response")
    components = ("manifests", "d", "datamitsu", "datamitsu", version)
    path = ""
    for index, component in enumerate(components):
        path = f"{path}/{component}" if path else component
        entry = read_tree_entries(repository, tree_sha).get(component)
        if entry is None and index == len(components) - 1:
            return None
        require(
            entry is not None and entry["type"] == "tree" and entry["mode"] == "040000",
            f"WinGet manifest path is missing or not a directory: {path}",
        )
        tree_sha = entry["sha"]
    return read_tree_entries(repository, tree_sha)


def verify_winget_version_directory(repository, commit_sha, version, files):
    entries = read_winget_version_directory(repository, commit_sha, version)
    if entries is None:
        return False
    expected_directory = f"manifests/d/datamitsu/datamitsu/{version}"
    require(
        len(files) == 3
        and all(str(Path(path).parent) == expected_directory for path in files),
        "WinGet release requires exactly three files in its version directory",
    )
    expected = {Path(path).name: (path, content) for path, content in files.items()}
    require(
        len(expected) == len(files) and set(entries) == set(expected),
        "WinGet version directory has incomplete or extra manifest files",
    )
    for name, (path, content) in expected.items():
        entry = entries[name]
        expected_sha = hashlib.sha1(
            b"blob " + str(len(content)).encode() + b"\0" + content
        ).hexdigest()
        require(
            entry["type"] == "blob"
            and entry["mode"] == "100644"
            and entry["sha"] == expected_sha,
            f"WinGet version exists with different bytes: {path}",
        )
    return True


def require_ancestor(repository, base_sha, head_sha, message):
    if base_sha == head_sha:
        return
    # Compare includes file diffs on page one. Ancestry only needs the metadata.
    path = f"/repos/{repository}/compare/{base_sha}...{head_sha}?per_page=1&page=2"
    for delay in (1, 2, 4, 0):
        try:
            comparison = gh_api("GET", path)
        except ValueError as error:
            cause = error.__cause__
            if (
                not delay
                or not isinstance(cause, urllib.error.HTTPError)
                or cause.code != 422
            ):
                raise
            time.sleep(delay)
            continue
        require(
            comparison.get("base_commit", {}).get("sha") == base_sha
            and comparison.get("merge_base_commit", {}).get("sha") == base_sha
            and comparison.get("status") == "ahead",
            message,
        )
        return


def require_winget_targets_unchanged(parent_sha, master_sha, expected_files):
    if parent_sha == master_sha:
        return
    for path in expected_files:
        before, _ = read_current("microsoft/winget-pkgs", parent_sha, path)
        after, _ = read_current("microsoft/winget-pkgs", master_sha, path)
        require(
            before == after,
            f"WinGet master changed a target manifest path: {path}",
        )


def verify_winget_branch(
    repository,
    ref,
    expected_branch,
    expected_files,
    upstream_sha,
    return_parent=False,
    expected_parent=None,
):
    head_sha = ref.get("object", {}).get("sha")
    require(
        ref.get("ref") == f"refs/heads/{expected_branch}"
        and isinstance(head_sha, str)
        and re.fullmatch(r"[0-9a-f]{40}", head_sha) is not None,
        "invalid WinGet branch ref response",
    )
    commit = gh_api("GET", f"/repos/{repository}/git/commits/{head_sha}")
    require(
        commit.get("sha") == head_sha,
        "WinGet branch commit SHA does not match its ref",
    )
    parents = commit.get("parents")
    require(
        isinstance(parents, list)
        and len(parents) == 1
        and isinstance(parents[0], dict)
        and isinstance(parents[0].get("sha"), str)
        and re.fullmatch(r"[0-9a-f]{40}", parents[0]["sha"]) is not None,
        "WinGet branch must contain exactly one verifiable release commit",
    )
    parent_sha = parents[0]["sha"]
    if expected_parent is not None:
        require(
            parent_sha == expected_parent,
            "WinGet release commit parent differs from pinned fork master",
        )
    require_ancestor(
        "microsoft/winget-pkgs",
        parent_sha,
        upstream_sha,
        "WinGet release commit parent is not an ancestor of pinned master",
    )
    require_winget_targets_unchanged(parent_sha, upstream_sha, expected_files)
    parent = gh_api("GET", f"/repos/{repository}/git/commits/{parent_sha}")
    require(
        parent.get("sha") == parent_sha,
        "WinGet branch parent SHA does not match its commit",
    )
    before_tree = parent.get("tree", {}).get("sha")
    after_tree = commit.get("tree", {}).get("sha")
    require(
        isinstance(before_tree, str) and isinstance(after_tree, str),
        "invalid WinGet commit tree response",
    )
    tree_delta(repository, before_tree, after_tree, expected_files)
    return (head_sha, parent_sha) if return_parent else head_sha


def require_winget_version_absent(repository, commit_sha, version, files, message):
    require(
        not verify_winget_version_directory(repository, commit_sha, version, files),
        message,
    )


def verify_winget_pr(
    pr,
    branch,
    head_sha,
    base_sha,
    parent_sha=None,
    expected_files=None,
    release_version=None,
):
    base = pr.get("base") if isinstance(pr, dict) else None
    head = pr.get("head") if isinstance(pr, dict) else None
    base_repo = base.get("repo") if isinstance(base, dict) else None
    head_repo = head.get("repo") if isinstance(head, dict) else None
    pr_base_sha = base.get("sha") if isinstance(base, dict) else None
    require(
        isinstance(pr, dict)
        and pr.get("state") == "open"
        and isinstance(base, dict)
        and base.get("ref") == "master"
        and isinstance(base_repo, dict)
        and base_repo.get("full_name") == "microsoft/winget-pkgs"
        and isinstance(head, dict)
        and head.get("ref") == branch
        and isinstance(head_repo, dict)
        and head_repo.get("full_name") == "datamitsu/winget-pkgs"
        and head.get("sha") == head_sha
        and isinstance(pr_base_sha, str)
        and re.fullmatch(r"[0-9a-f]{40}", pr_base_sha) is not None,
        "WinGet pull request does not match the verified branch and repositories",
    )
    if parent_sha is None:
        require(
            pr_base_sha == base_sha,
            "WinGet pull request base is not the verified upstream master",
        )
    else:
        require_ancestor(
            "microsoft/winget-pkgs",
            parent_sha,
            pr_base_sha,
            "WinGet pull request base diverged from the verified release branch",
        )
        require(
            isinstance(expected_files, dict) and bool(expected_files),
            "WinGet PR validation requires the expected manifest paths",
        )
        require_winget_targets_unchanged(parent_sha, pr_base_sha, expected_files)
        require_ancestor(
            "microsoft/winget-pkgs",
            pr_base_sha,
            base_sha,
            "WinGet pull request base is not an ancestor of current master",
        )
        require_winget_targets_unchanged(pr_base_sha, base_sha, expected_files)
        if release_version is not None:
            require_winget_version_absent(
                "microsoft/winget-pkgs",
                pr_base_sha,
                release_version,
                expected_files,
                "WinGet target version appeared on the pull request base",
            )
            require_winget_version_absent(
                "microsoft/winget-pkgs",
                base_sha,
                release_version,
                expected_files,
                "WinGet target version appeared on current upstream master",
            )
    number = pr.get("number")
    require(type(number) is int and number > 0, "WinGet PR has no valid number")
    return f"https://github.com/microsoft/winget-pkgs/pull/{number}"


def read_winget_master_sha(repository):
    ref = gh_api("GET", f"/repos/{repository}/git/ref/heads/master")
    sha = ref.get("object", {}).get("sha")
    require(
        isinstance(sha, str) and re.fullmatch(r"[0-9a-f]{40}", sha) is not None,
        "invalid WinGet master ref",
    )
    return sha


def list_winget_prs(upstream, branch):
    head = urllib.parse.quote(f"datamitsu:{branch}", safe=":")
    prs = gh_api(
        "GET",
        f"/repos/{upstream}/pulls?head={head}&state=all&per_page=100&page=1",
    )
    require(isinstance(prs, list), "invalid WinGet pull request response")
    require(len(prs) < 100, "incomplete WinGet pull request search")
    require(len(prs) <= 1, "multiple WinGet pull requests claim the release branch")
    return prs


def verified_winget_branch_snapshot(
    fork,
    branch,
    expected_files,
    expected_parent=None,
    expected_head=None,
    pinned_fork_master=None,
    release_version=None,
):
    ref_path = f"/repos/{fork}/git/ref/heads/{urllib.parse.quote(branch, safe='')}"
    if pinned_fork_master is not None:
        require(
            read_winget_master_sha(fork) == pinned_fork_master,
            "WinGet fork master changed during branch validation",
        )
    upstream = "microsoft/winget-pkgs"
    master_before = read_winget_master_sha(upstream)
    if release_version is not None:
        require_winget_version_absent(
            upstream,
            master_before,
            release_version,
            expected_files,
            "WinGet target version appeared before pull request verification",
        )
    ref_before = gh_api("GET", ref_path)
    head_sha, parent_sha = verify_winget_branch(
        fork,
        ref_before,
        branch,
        expected_files,
        master_before,
        return_parent=True,
        expected_parent=expected_parent,
    )
    require(
        expected_head is None or head_sha == expected_head,
        "WinGet release branch differs from the prepared commit",
    )
    master_after = read_winget_master_sha(upstream)
    require_ancestor(
        upstream,
        master_before,
        master_after,
        "WinGet master diverged during branch validation",
    )
    require_winget_targets_unchanged(master_before, master_after, expected_files)
    if release_version is not None:
        require_winget_version_absent(
            upstream,
            master_after,
            release_version,
            expected_files,
            "WinGet target version appeared during branch validation",
        )
    if pinned_fork_master is not None:
        require(
            read_winget_master_sha(fork) == pinned_fork_master,
            "WinGet fork master changed during branch validation",
        )
    ref_after = gh_api("GET", ref_path)
    require(
        ref_before.get("ref") == f"refs/heads/{branch}"
        and ref_after.get("ref") == f"refs/heads/{branch}"
        and ref_after.get("object", {}).get("sha") == head_sha,
        "WinGet release branch changed during validation",
    )
    return master_after, head_sha, parent_sha


def reconcile_winget_pr(
    fork,
    upstream,
    branch,
    expected_head,
    expected_parent,
    expected_files,
    pr_number=None,
    pinned_fork_master=None,
    release_version=None,
):
    if pinned_fork_master is not None:
        require(
            read_winget_master_sha(fork) == pinned_fork_master,
            "WinGet fork master changed during pull request reconciliation",
        )
    master_before = read_winget_master_sha(upstream)
    if release_version is not None:
        require_winget_version_absent(
            upstream,
            master_before,
            release_version,
            expected_files,
            "WinGet target version appeared before pull request reconciliation",
        )
    ref_path = f"/repos/{fork}/git/ref/heads/{urllib.parse.quote(branch, safe='')}"
    ref_before = gh_api("GET", ref_path)
    head_sha, parent_sha = verify_winget_branch(
        fork,
        ref_before,
        branch,
        expected_files,
        master_before,
        return_parent=True,
        expected_parent=expected_parent,
    )
    require(
        head_sha == expected_head and parent_sha == expected_parent,
        "WinGet release branch moved during pull request reconciliation",
    )
    if pr_number is None:
        prs = list_winget_prs(upstream, branch)
        require(
            len(prs) == 1,
            "no exact WinGet pull request is visible after creation; refusing a duplicate create",
        )
        pr_number = prs[0].get("number")
    require(type(pr_number) is int and pr_number > 0, "WinGet PR has no valid number")
    pr = gh_api("GET", f"/repos/{upstream}/pulls/{pr_number}")
    require(
        isinstance(pr, dict)
        and type(pr.get("number")) is int
        and pr.get("number") == pr_number,
        "WinGet PR ID lookup differed from the requested ID",
    )
    master_after = read_winget_master_sha(upstream)
    require_ancestor(
        upstream,
        master_before,
        master_after,
        "WinGet master diverged during pull request reconciliation",
    )
    require_winget_targets_unchanged(master_before, master_after, expected_files)
    if release_version is not None:
        require_winget_version_absent(
            upstream,
            master_after,
            release_version,
            expected_files,
            "WinGet target version appeared during pull request reconciliation",
        )
    if pinned_fork_master is not None:
        require(
            read_winget_master_sha(fork) == pinned_fork_master,
            "WinGet fork master changed during pull request reconciliation",
        )
    ref_after = gh_api("GET", ref_path)
    require(
        ref_before.get("ref") == f"refs/heads/{branch}"
        and ref_after.get("ref") == f"refs/heads/{branch}"
        and ref_after.get("object", {}).get("sha") == head_sha,
        "WinGet release branch changed during final verification",
    )
    return verify_winget_pr(
        pr,
        branch,
        head_sha,
        master_after,
        parent_sha=parent_sha,
        expected_files=expected_files,
        release_version=release_version,
    )


def submit_winget_pr(
    fork,
    upstream,
    branch,
    head_sha,
    parent_sha,
    files,
    version,
    pinned_fork_master=None,
    release_version=None,
):
    payload = {
        "title": f"datamitsu.datamitsu: {version}",
        "head": f"datamitsu:{branch}",
        "base": "master",
        "body": f"Update datamitsu to {version}.",
    }
    try:
        created = gh_api("POST", f"/repos/{upstream}/pulls", payload, expected=(201,))
    except (ValueError, OSError) as error:
        try:
            prs = list_winget_prs(upstream, branch)
            require(
                len(prs) == 1,
                "no exact WinGet pull request is visible after the ambiguous create",
            )
            number = prs[0].get("number")
            return reconcile_winget_pr(
                fork,
                upstream,
                branch,
                head_sha,
                parent_sha,
                files,
                number,
                pinned_fork_master,
                release_version,
            )
        except (ValueError, OSError) as reconcile_error:
            raise ValueError(
                "WinGet pull request creation outcome is unconfirmed; refusing to create again: "
                + str(reconcile_error)
            ) from error
    number = created.get("number") if isinstance(created, dict) else None
    if type(number) is not int or number <= 0:
        return reconcile_winget_pr(
            fork,
            upstream,
            branch,
            head_sha,
            parent_sha,
            files,
            pinned_fork_master=pinned_fork_master,
            release_version=release_version,
        )
    return reconcile_winget_pr(
        fork,
        upstream,
        branch,
        head_sha,
        parent_sha,
        files,
        number,
        pinned_fork_master,
        release_version,
    )


def create_winget_pr(
    fork,
    upstream,
    branch,
    files,
    version,
    branch_created,
    expected_parent=None,
    expected_head=None,
    pinned_fork_master=None,
    release_version=None,
):
    snapshot_args = {
        "expected_parent": expected_parent,
        "expected_head": expected_head,
        "pinned_fork_master": pinned_fork_master,
        "release_version": release_version,
    }
    _, head_sha, parent_sha = verified_winget_branch_snapshot(
        fork, branch, files, **snapshot_args
    )
    prs = list_winget_prs(upstream, branch)
    if prs:
        return reconcile_winget_pr(
            fork,
            upstream,
            branch,
            head_sha,
            parent_sha,
            files,
            prs[0].get("number"),
            pinned_fork_master,
            release_version,
        )
    require(
        branch_created,
        "WinGet release branch already exists without a matching PR; refusing a duplicate create",
    )
    # Recheck the upstream and exact branch after the PR search, immediately before POST.
    _, latest_head, latest_parent = verified_winget_branch_snapshot(
        fork, branch, files, **snapshot_args
    )
    require(
        latest_head == head_sha and latest_parent == parent_sha,
        "WinGet release branch moved before pull request creation",
    )
    prs = list_winget_prs(upstream, branch)
    if prs:
        return reconcile_winget_pr(
            fork,
            upstream,
            branch,
            head_sha,
            parent_sha,
            files,
            prs[0].get("number"),
            pinned_fork_master,
            release_version,
        )
    return submit_winget_pr(
        fork,
        upstream,
        branch,
        head_sha,
        parent_sha,
        files,
        version,
        pinned_fork_master,
        release_version,
    )


def publish_winget(args, assets, release_date):
    fork = "datamitsu/winget-pkgs"
    upstream = "microsoft/winget-pkgs"
    branch = f"datamitsu-v{args.version}"
    files = winget_files(args.version, args.source, assets, release_date)
    require(len(files) == 3, "WinGet release requires exactly three manifests")

    master_sha = read_winget_master_sha(upstream)
    if verify_winget_version_directory(upstream, master_sha, args.version, files):
        current_master = read_winget_master_sha(upstream)
        require_ancestor(
            upstream,
            master_sha,
            current_master,
            "WinGet master diverged while verifying existing manifests",
        )
        require_winget_targets_unchanged(master_sha, current_master, files)
        require(
            verify_winget_version_directory(
                upstream, current_master, args.version, files
            ),
            "WinGet version directory changed during verification",
        )
        return "upstream"

    fork_master_sha = read_winget_master_sha(fork)
    require_ancestor(
        upstream,
        fork_master_sha,
        master_sha,
        "WinGet fork master is not an ancestor of upstream master",
    )
    require_winget_version_absent(
        fork,
        fork_master_sha,
        args.version,
        files,
        "WinGet target version already exists on fork master",
    )

    ref_path = f"/repos/{fork}/git/ref/heads/{urllib.parse.quote(branch, safe='')}"
    existing_ref = gh_api("GET", ref_path, missing_ok=True)
    if existing_ref is not None:
        expected_head = existing_ref.get("object", {}).get("sha")
        require(
            existing_ref.get("ref") == f"refs/heads/{branch}"
            and isinstance(expected_head, str)
            and re.fullmatch(r"[0-9a-f]{40}", expected_head) is not None,
            "invalid existing WinGet release branch ref",
        )
        return create_winget_pr(
            fork,
            upstream,
            branch,
            files,
            args.version,
            False,
            expected_head=expected_head,
            release_version=args.version,
        )

    parent = gh_api("GET", f"/repos/{fork}/git/commits/{fork_master_sha}")
    require(
        parent.get("sha") == fork_master_sha,
        "WinGet fork parent SHA does not match its commit",
    )
    parent_tree = parent.get("tree", {}).get("sha")
    require(isinstance(parent_tree, str), "invalid WinGet fork parent tree")

    entries = []
    for path, content in files.items():
        blob = gh_api(
            "POST",
            f"/repos/{fork}/git/blobs",
            {"content": base64.b64encode(content).decode(), "encoding": "base64"},
            expected=(201,),
        )
        entries.append(
            {"path": path, "mode": "100644", "type": "blob", "sha": blob["sha"]}
        )
    tree = gh_api(
        "POST",
        f"/repos/{fork}/git/trees",
        {"base_tree": parent_tree, "tree": entries},
        expected=(201,),
    )
    tree_sha = tree.get("sha")
    require(isinstance(tree_sha, str), "invalid prepared WinGet tree response")
    commit = gh_api(
        "POST",
        f"/repos/{fork}/git/commits",
        {
            "message": f"datamitsu.datamitsu: {args.version}",
            "tree": tree_sha,
            "parents": [fork_master_sha],
        },
        expected=(201,),
    )
    commit_sha = commit.get("sha") if isinstance(commit, dict) else None
    require(
        isinstance(commit_sha, str)
        and re.fullmatch(r"[0-9a-f]{40}", commit_sha) is not None
        and commit.get("tree", {}).get("sha") == tree_sha,
        "prepared WinGet commit does not match its tree",
    )
    prepared_ref = {"ref": f"refs/heads/{branch}", "object": {"sha": commit_sha}}
    prepared_head, prepared_parent = verify_winget_branch(
        fork,
        prepared_ref,
        branch,
        files,
        master_sha,
        return_parent=True,
        expected_parent=fork_master_sha,
    )
    require(
        prepared_head == commit_sha and prepared_parent == fork_master_sha,
        "prepared WinGet branch identity changed",
    )
    require(
        verify_winget_version_directory(fork, commit_sha, args.version, files),
        "prepared WinGet version directory does not match the release manifests",
    )

    latest_master = read_winget_master_sha(upstream)
    require_ancestor(
        upstream,
        master_sha,
        latest_master,
        "WinGet master diverged before release branch creation",
    )
    require_ancestor(
        upstream,
        fork_master_sha,
        latest_master,
        "WinGet fork master is not an ancestor of latest upstream master",
    )
    latest_has_version = verify_winget_version_directory(
        upstream, latest_master, args.version, files
    )
    if latest_has_version:
        current_master = read_winget_master_sha(upstream)
        require_ancestor(
            upstream,
            latest_master,
            current_master,
            "WinGet master diverged while confirming existing manifests",
        )
        require_winget_targets_unchanged(latest_master, current_master, files)
        require(
            verify_winget_version_directory(
                upstream, current_master, args.version, files
            ),
            "WinGet version directory changed during verification",
        )
        return "upstream"
    require_winget_targets_unchanged(master_sha, latest_master, files)
    require(
        read_winget_master_sha(fork) == fork_master_sha,
        "WinGet fork master changed before release branch creation",
    )

    raced_ref = gh_api("GET", ref_path, missing_ok=True)
    branch_created = raced_ref is None
    if raced_ref is not None:
        require(
            raced_ref.get("ref") == f"refs/heads/{branch}"
            and raced_ref.get("object", {}).get("sha") == commit_sha,
            "WinGet release branch appeared with a different commit",
        )
    else:
        created_ref = gh_api(
            "POST",
            f"/repos/{fork}/git/refs",
            {"ref": f"refs/heads/{branch}", "sha": commit_sha},
            expected=(201,),
        )
        require(
            isinstance(created_ref, dict)
            and created_ref.get("ref") == f"refs/heads/{branch}"
            and created_ref.get("object", {}).get("sha") == commit_sha,
            "WinGet release ref did not point to the prepared commit",
        )
    return create_winget_pr(
        fork,
        upstream,
        branch,
        files,
        args.version,
        branch_created,
        expected_parent=fork_master_sha,
        expected_head=commit_sha,
        pinned_fork_master=fork_master_sha,
        release_version=args.version,
    )


def run(args):
    require(
        VERSION_RE.fullmatch(args.version) is not None,
        "version must be stable numeric SemVer",
    )
    require(
        re.fullmatch(r"[0-9a-f]{40}", args.source_sha) is not None,
        "SOURCE_SHA must be a full lowercase Git SHA",
    )
    args.source = "datamitsu/datamitsu"
    assets = validate_dist(args.dist, args.version, args.source_sha)
    if args.target == "winget":
        release = gh_api("GET", f"/repos/{args.source}/releases/tags/v{args.version}")
        require(
            release.get("draft") is False and release.get("prerelease") is False,
            "tag is not a published stable release",
        )
        require(
            release.get("tag_name") == f"v{args.version}",
            "release tag/version mismatch",
        )
        release_date = (release.get("published_at") or "")[:10]
        require(
            re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}", release_date) is not None,
            "release has no valid publication date",
        )
        return publish_winget(args, assets, release_date)
    else:
        publish_mutable(args.target, args, assets)


def main():
    parser = argparse.ArgumentParser(
        description="Publish one stable package-manager manifest from staged GoReleaser artifacts"
    )
    parser.add_argument("target", choices=("homebrew", "scoop", "winget"))
    parser.add_argument(
        "dist", help="directory containing the checked staged release payload"
    )
    parser.add_argument("version")
    parser.add_argument(
        "source_sha", help="full source commit SHA represented by the staged release"
    )
    args = parser.parse_args()
    receipt = run(args)
    if receipt is not None:
        print(f"WinGet manifest: {receipt}")
        if output := os.environ.get("GITHUB_OUTPUT"):
            with open(output, "a") as stream:
                print(f"winget_receipt={receipt}", file=stream)


if __name__ == "__main__":
    try:
        main()
    except (
        OSError,
        ValueError,
        subprocess.CalledProcessError,
        json.JSONDecodeError,
        urllib.error.URLError,
    ) as error:
        raise SystemExit(f"publish-release-manifests: {error}")
