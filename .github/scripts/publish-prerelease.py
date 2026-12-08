#!/usr/bin/env python3
"""Publish checked GitHub release assets through a verified release ID."""
# cspell:ignore Ftags topo

import hashlib
import json
import os
import re
import subprocess
import sys
from pathlib import Path

REPOSITORY = "datamitsu/datamitsu"
VERSION_RE = re.compile(
    r"0\.0\.0-(unstable|preview)\.(?:([1-9][0-9]{11})\.)?([1-9][0-9]*)\.([1-9][0-9]*)"
)
TAG_RE = re.compile(
    r"(unstable|preview)-(?:([1-9][0-9]{11})-)?([1-9][0-9]*)-([1-9][0-9]*)"
)
TAGGED_VERSION_RE = re.compile(
    r"(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}(?:-rc\.(?:0|[1-9][0-9]*))?"
)


def require(ok, message):
    if not ok:
        raise ValueError(message)


def command(args, *, check=True):
    return subprocess.run(args, check=check, capture_output=True, text=True)


def tagged_release_notes(tag, version, source_sha, git_run=command):
    """Build deterministic notes from a reachable tag in the same major/minor line."""
    require(
        git_run(["git", "rev-parse", "--is-shallow-repository"]).stdout.strip()
        == "false",
        "tagged release notes require full Git history",
    )
    tag_sha = git_run(["git", "rev-parse", f"{tag}^{{commit}}"]).stdout.strip()
    require(
        tag_sha == source_sha,
        "tagged release notes require the approved tag and source commit in local history",
    )
    major, minor, _ = map(int, version.split("-", 1)[0].split("."))
    tags = git_run(["git", "tag", "--merged", tag, "--list", "v*"]).stdout.splitlines()
    require(
        isinstance(tags, list) and all(isinstance(item, str) for item in tags),
        "invalid local release tag inventory",
    )
    candidates = []
    for candidate in tags:
        match = re.fullmatch(
            r"v((?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-rc\.(?:0|[1-9][0-9]*))?)",
            candidate,
        )
        if match is None or candidate == tag:
            continue
        candidate_version = match.group(1)
        base = candidate_version.split("-", 1)[0]
        candidate_major, candidate_minor, _ = map(int, base.split("."))
        if (candidate_major, candidate_minor) != (major, minor):
            continue
        if _tag_order(candidate_version) >= _tag_order(version):
            continue
        ancestry = git_run(
            ["git", "merge-base", "--is-ancestor", candidate, tag], check=False
        )
        require(
            ancestry.returncode == 0,
            f"cannot validate reachability of previous release tag {candidate}",
        )
        candidates.append((candidate, candidate_version))
    require(
        len({candidate for candidate, _ in candidates}) == len(candidates),
        "duplicate previous release tags; cannot determine tagged release notes",
    )
    previous = max(candidates, key=lambda item: _tag_order(item[1]), default=None)
    if previous is None:
        log_range = tag
        boundary = f"Changes through {tag} (first release in this major/minor line)"
    else:
        log_range = f"{previous[0]}..{tag}"
        boundary = f"Changes from {previous[0]} to {tag}"
    commits = git_run(
        ["git", "log", "--topo-order", "--reverse", "--format=%s", log_range]
    ).stdout.splitlines()
    return (
        boundary + "\n\n" + "\n".join(f"- {subject}" for subject in commits if subject)
    )


def _tag_order(version):
    match = re.fullmatch(r"(\d+)\.(\d+)\.(\d+)(?:-rc\.(\d+))?", version)
    if match is None:
        raise ValueError(f"invalid reachable release tag: v{version}")
    major, minor, patch, rc = match.groups()
    return int(major), int(minor), int(patch), (1, 0) if rc is None else (0, int(rc))


def release_by_id(repository, release_id, run):
    require(type(release_id) is int and release_id > 0, "invalid release ID")
    record = json.loads(
        run(["gh", "api", f"repos/{repository}/releases/{release_id}"]).stdout
    )
    require(
        isinstance(record, dict)
        and type(record.get("id")) is int
        and record["id"] == release_id,
        "GitHub returned a different release ID",
    )
    return record


def validate_release(
    record, release_id, tag, source_sha, tagged, prerelease, *, draft=None
):
    require(
        isinstance(record, dict)
        and type(record.get("id")) is int
        and record["id"] == release_id,
        "GitHub release ID does not match the selected release",
    )
    require(record.get("tag_name") == tag, "GitHub release tag does not match")
    require(
        isinstance(record.get("draft"), bool)
        and record.get("prerelease") is prerelease,
        "GitHub release has invalid or unexpected status flags",
    )
    if draft is not None:
        require(record["draft"] is draft, "GitHub release draft state changed")
    require(
        tagged or record.get("target_commitish") == source_sha,
        "release points at a different source commit",
    )


def update_release_notes(repository, release_id, tag, body, run):
    endpoint = f"repos/{repository}/releases/{release_id}"
    updated = json.loads(
        run(["gh", "api", "-X", "PATCH", endpoint, "-f", f"body={body}"]).stdout
    )
    require(
        isinstance(updated, dict)
        and type(updated.get("id")) is int
        and updated.get("id") == release_id
        and updated.get("tag_name") == tag
        and updated.get("draft") is True
        and updated.get("body") == body,
        "could not confirm release notes on the existing draft",
    )
    verified = release_by_id(repository, release_id, run)
    require(
        verified.get("tag_name") == tag
        and verified.get("draft") is True
        and verified.get("body") == body,
        "could not verify release notes on the existing draft",
    )
    return verified


def release(tag, repository, run=command):
    result = run(
        [
            "gh",
            "api",
            "--paginate",
            "--slurp",
            f"repos/{repository}/releases?per_page=100",
        ]
    )
    pages = json.loads(result.stdout)
    require(
        isinstance(pages, list) and all(isinstance(page, list) for page in pages),
        "invalid GitHub release listing",
    )
    matches = []
    for page in pages:
        for entry in page:
            require(isinstance(entry, dict), "invalid GitHub release listing entry")
            if entry.get("tag_name") == tag:
                matches.append(entry)
    require(len(matches) <= 1, "multiple releases claim the approved tag")
    return matches[0] if matches else None


def asset_plan(directory, version, *, unsigned=False, preparing_preview=False):
    directory = Path(directory)
    archives = [
        f"datamitsu_{version}_{os_name}_{arch}.tar.gz"
        for arch in ("amd64", "arm64")
        for os_name in ("linux", "darwin", "freebsd")
    ]
    archives += [
        f"datamitsu_{version}_windows_{arch}.zip" for arch in ("amd64", "arm64")
    ]
    standalone = {}
    if TAGGED_VERSION_RE.fullmatch(version):
        for arch in ("amd64", "arm64"):
            for platform in ("linux", "darwin", "freebsd", "windows"):
                suffix = ".exe" if platform == "windows" else ""
                name = f"datamitsu_{version}_{platform}_{arch}{suffix}"
                standalone[name] = (
                    directory / "binaries" / f"datamitsu-{platform}_{arch}{suffix}"
                )
        archives += list(standalone)
        archives += [
            f"datamitsu_{version}_{platform}_{arch}.sbom"
            for arch in ("amd64", "arm64")
            for platform in ("linux", "darwin", "freebsd", "windows")
        ]
        archives += [
            f"datamitsu_{version}_linux_{arch}.{extension}"
            for arch in ("amd64", "arm64")
            for extension in ("deb", "rpm", "apk")
        ]
    wasm = f"datamitsu_parsers_{version}.wasm"
    names = archives + ["checksums.txt", wasm, "parsers-oci.json"]
    if TAGGED_VERSION_RE.fullmatch(version):
        names.append(f"datamitsu-{version}.vsix")
    if not unsigned:
        names.append("checksums.txt.sigstore.json")
    require(
        all(name in standalone or (directory / name).is_file() for name in names),
        "dist is missing one or more required release assets",
    )
    assets = {}
    for name in names:
        path = standalone.get(name, directory / name)
        require(
            path.is_file() and path.stat().st_size > 0,
            f"missing or empty asset: {name}",
        )
        with path.open("rb") as source:
            assets[name] = (path, hashlib.file_digest(source, "sha256").hexdigest())
    rows = (directory / "checksums.txt").read_text().splitlines()
    for name in (*archives, wasm):
        entries = [row.split() for row in rows if row.split()[1:] == [name]]
        require(
            entries == [[assets[name][1], name]],
            f"missing, duplicate, or incorrect checksum for {name}",
        )
    if version.startswith("0.0.0-preview."):
        names_to_hash = sorted([*archives, wasm, "parsers-oci.json"])
        manifest = "".join(
            f"{assets[name][1]}  {name}\n" for name in names_to_hash
        ).encode("ascii")
        path = directory / "checksums.txt"
        if preparing_preview:
            path.write_bytes(manifest)
            assets[path.name] = (path, hashlib.sha256(manifest).hexdigest())
        else:
            require(
                path.read_bytes() == manifest,
                "preview checksum manifest differs from the release inventory",
            )
    return assets


def inventory(directory, version, *, unsigned=False):
    return {
        name: digest
        for name, (_, digest) in asset_plan(
            directory, version, unsigned=unsigned
        ).items()
    }


def upload_asset(repository, release_id, upload_name, source_path, run):
    url = f"https://uploads.github.com/repos/{repository}/releases/{release_id}/assets?name={upload_name}"
    run(
        [
            "gh",
            "api",
            "-X",
            "POST",
            url,
            "-H",
            "Content-Type: application/octet-stream",
            "--input",
            str(source_path),
        ]
    )


def publish(
    directory,
    version,
    tag,
    source_sha,
    repository=None,
    run=command,
    *,
    promote_latest=False,
):
    repository = repository or os.environ.get("GITHUB_REPOSITORY", "")
    require(
        repository == REPOSITORY,
        "refusing publication to an unexpected GitHub repository",
    )
    tagged = TAGGED_VERSION_RE.fullmatch(version) is not None
    if tagged:
        require(tag == f"v{version}", "tag does not match the approved version")
    else:
        vm, tm = VERSION_RE.fullmatch(version), TAG_RE.fullmatch(tag)
        legacy_tag = bool(vm and tm and vm.groups() == tm.groups())
        generated_tag = (
            vm is not None
            and vm.group(1) == "preview"
            and tag == f"auto-prerelease/datamitsu/{version}"
        )
        require(
            legacy_tag or generated_tag,
            "source tag does not identify the approved prerelease version",
        )
    prerelease = not tagged or "-rc." in version
    require(
        not promote_latest or not prerelease, "only stable releases may become Latest"
    )
    require(re.fullmatch(r"[0-9a-f]{40}", source_sha) is not None, "invalid source SHA")
    plan = asset_plan(directory, version)
    assets = {name: digest for name, (_, digest) in plan.items()}

    def check_tag():
        if tagged:
            commit = json.loads(
                run(
                    ["gh", "api", f"repos/{repository}/commits/refs%2Ftags%2F{tag}"]
                ).stdout
            )
            require(
                commit.get("sha") == source_sha,
                "Git tag does not point to the approved source commit",
            )
            return
        refs = json.loads(
            run(
                ["gh", "api", f"repos/{repository}/git/matching-refs/tags/{tag}"]
            ).stdout
        )
        exact = [ref["object"] for ref in refs if ref["ref"] == f"refs/tags/{tag}"]
        require(
            len(exact) == 1
            and exact[0]["type"] == "commit"
            and exact[0]["sha"] == source_sha,
            "Git tag does not point directly to the approved source commit",
        )

    check_tag()
    listed = release(tag, repository, run)
    release_id = None
    record = None
    if listed is not None:
        release_id = listed.get("id")
        require(type(release_id) is int and release_id > 0, "invalid release ID")
        record = release_by_id(repository, release_id, run)
        validate_release(record, release_id, tag, source_sha, tagged, prerelease)

    if promote_latest:
        require(
            record is not None and record.get("draft") is False,
            "Latest requires a published release",
        )
    current_body = record.get("body") if record is not None else None
    require(
        record is None or current_body is None or isinstance(current_body, str),
        "invalid GitHub release notes body",
    )
    needs_notes = tagged and (
        record is None
        or (record.get("draft") is True and not (current_body or "").strip())
    )
    try:
        notes = tagged_release_notes(tag, version, source_sha) if needs_notes else None
    except Exception as error:
        raise ValueError(
            "could not validate tagged release notes; keep any draft unpublished, "
            "restore full Git history and inspect the original release bundle; do not rerun or recreate the tag"
        ) from error
    if record is None:
        check_tag()
        created = json.loads(
            run(
                [
                    "gh",
                    "api",
                    "-X",
                    "POST",
                    f"repos/{repository}/releases",
                    "-f",
                    f"tag_name={tag}",
                    "-F",
                    f"target_commitish={source_sha}",
                    "-f",
                    f"name={tag}",
                    "-f",
                    f"body={notes or ''}",
                    "-F",
                    "draft=true",
                    "-F",
                    f"prerelease={str(prerelease).lower()}",
                    "-f",
                    "make_latest=false",
                ]
            ).stdout
        )
        require(
            isinstance(created, dict),
            "release creation returned an invalid response; inspect destination before retrying",
        )
        release_id = created.get("id")
        require(
            type(release_id) is int and release_id > 0,
            "release creation returned no valid ID; inspect destination before retrying",
        )
        require(
            created.get("name") == tag
            and created.get("body") == (notes or "")
            and created.get("assets") == [],
            "release creation response conflicts with the expected empty draft",
        )
        validate_release(
            created, release_id, tag, source_sha, tagged, prerelease, draft=True
        )
        record = release_by_id(repository, release_id, run)
        validate_release(
            record, release_id, tag, source_sha, tagged, prerelease, draft=True
        )

    def listed_assets():
        observed = {}
        entries = record.get("assets")
        require(isinstance(entries, list), "invalid release asset inventory")
        for entry in entries:
            require(
                isinstance(entry, dict) and isinstance(entry.get("name"), str),
                "invalid GitHub asset entry",
            )
            name = entry["name"]
            require(name not in observed, f"duplicate GitHub asset: {name}")
            if entry.get("state") == "starter":
                raise ValueError(
                    f"incomplete GitHub asset upload for {name}; inspect the draft and remove only the empty starter asset before retrying"
                )
            digest = entry.get("digest")
            require(
                isinstance(digest, str)
                and re.fullmatch(r"sha256:[0-9a-f]{64}", digest),
                f"missing or invalid GitHub SHA-256 for {name}",
            )
            observed[name] = digest.removeprefix("sha256:")
        return observed

    observed = listed_assets()
    require(
        observed.keys() <= assets.keys(), "GitHub release contains unexpected assets"
    )
    for name, digest in observed.items():
        require(digest == assets[name], f"existing GitHub asset differs: {name}")
    if tagged and record.get("draft") is True:
        body = record.get("body")
        require(
            body is None or isinstance(body, str),
            "invalid GitHub release notes body",
        )
        if not body or not body.strip():
            try:
                record = update_release_notes(repository, release_id, tag, notes, run)
            except Exception as error:
                raise ValueError(
                    "could not populate empty draft notes; keep the draft unpublished, "
                    "inspect the original release bundle and destination state; do not rerun or recreate the tag"
                ) from error

    if record.get("draft") is False:
        check_tag()
        require(observed == assets, "published release asset inventory differs")
        if promote_latest:
            latest_url = f"repos/{repository}/releases/latest"
            response = run(["gh", "api", latest_url], check=False)
            if response.returncode != 0:
                require(
                    "HTTP 404" in response.stderr,
                    "could not verify the current Latest release",
                )
            else:
                latest = json.loads(response.stdout)
                latest_tag = latest.get("tag_name", "")
                require(
                    latest_tag.startswith("v")
                    and TAGGED_VERSION_RE.fullmatch(latest_tag[1:])
                    and "-rc." not in latest_tag
                    and latest.get("draft") is False
                    and latest.get("prerelease") is False,
                    "current Latest release is not a recognized stable release",
                )
                if tuple(map(int, latest_tag[1:].split("."))) > tuple(
                    map(int, version.split("."))
                ):
                    return {"tag": tag, "assets": sorted(assets), "latest": latest_tag}
                if latest_tag == tag:
                    require(
                        latest.get("id") == release_id,
                        "Latest points to a different release ID",
                    )
                    return {"tag": tag, "assets": sorted(assets), "latest": tag}
            run(
                [
                    "gh",
                    "api",
                    "-X",
                    "PATCH",
                    f"repos/{repository}/releases/{release_id}",
                    "-f",
                    "make_latest=true",
                ]
            )
            current = json.loads(run(["gh", "api", latest_url]).stdout)
            require(
                current.get("id") == release_id and current.get("tag_name") == tag,
                "could not confirm Latest promotion",
            )
            return {"tag": tag, "assets": sorted(assets), "latest": tag}
        return {"tag": tag, "assets": sorted(assets)}
    require(record.get("draft") is True, "invalid GitHub release draft state")

    def read_draft():
        check_tag()
        current = release_by_id(repository, release_id, run)
        validate_release(
            current, release_id, tag, source_sha, tagged, prerelease, draft=True
        )
        require(
            not tagged
            or isinstance(current.get("body"), str)
            and bool(current["body"].strip()),
            "validated release notes were removed from the draft",
        )
        return current

    for name in assets.keys() - observed.keys():
        record = read_draft()
        current = listed_assets()
        require(
            all(assets.get(key) == digest for key, digest in current.items()),
            "draft assets changed during upload",
        )
        if name in current:
            continue
        upload_asset(repository, release_id, name, plan[name][0], run)
    record = read_draft()
    observed = listed_assets()
    require(
        set(observed) == set(assets),
        "GitHub release asset inventory differs after upload",
    )
    for name, digest in assets.items():
        require(observed[name] == digest, f"uploaded GitHub asset differs: {name}")
    check_tag()
    published = json.loads(
        run(
            [
                "gh",
                "api",
                "-X",
                "PATCH",
                f"repos/{repository}/releases/{release_id}",
                "-F",
                "draft=false",
                "-F",
                f"prerelease={str(prerelease).lower()}",
                "-f",
                "make_latest=false",
            ]
        ).stdout
    )
    validate_release(
        published, release_id, tag, source_sha, tagged, prerelease, draft=False
    )
    record = release_by_id(repository, release_id, run)
    validate_release(
        record, release_id, tag, source_sha, tagged, prerelease, draft=False
    )
    require(
        listed_assets() == assets,
        "published release did not match approved inventory",
    )
    check_tag()
    return {"tag": tag, "assets": sorted(assets)}


if __name__ == "__main__":
    try:
        if len(sys.argv) == 4 and sys.argv[1] == "--prepare-preview-checksums":
            match = VERSION_RE.fullmatch(sys.argv[3])
            require(match and match[1] == "preview", "expected manual preview version")
            asset_plan(sys.argv[2], sys.argv[3], unsigned=True, preparing_preview=True)
            sys.exit(0)
        if len(sys.argv) == 4 and sys.argv[1] == "--check-only":
            require(
                VERSION_RE.fullmatch(sys.argv[3])
                or TAGGED_VERSION_RE.fullmatch(sys.argv[3]),
                "invalid release version",
            )
            inventory(sys.argv[2], sys.argv[3], unsigned=True)
            sys.exit(0)
        promote_latest = len(sys.argv) == 6 and sys.argv[1] == "--promote-latest"
        args = sys.argv[2:] if promote_latest else sys.argv[1:]
        if len(args) != 4:
            raise ValueError(
                "usage: publish-prerelease.py [--promote-latest] DIST VERSION TAG SOURCE_SHA"
            )
        print(
            json.dumps(
                publish(
                    *args,
                    repository=os.environ.get("GITHUB_REPOSITORY"),
                    promote_latest=promote_latest,
                )
            )
        )
    except (
        ValueError,
        OSError,
        subprocess.CalledProcessError,
        json.JSONDecodeError,
    ) as error:
        print(f"error: {error}", file=sys.stderr)
        sys.exit(1)
