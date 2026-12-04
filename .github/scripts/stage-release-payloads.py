import hashlib
import json
import os
import re
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile
from email.parser import BytesParser
from pathlib import Path
from zipfile import ZipFile

# cspell:ignore headersonly


def unpack(archive, output):
    with ZipFile(archive) as bundle:
        seen = set()
        for member in bundle.infolist():
            name = member.filename.rstrip("/")
            parts = name.split("/")
            if (
                any(part in ("", ".", "..") for part in parts)
                or "\\" in name
                or name in seen
            ):
                raise ValueError(f"invalid or duplicate ZIP member: {name!r}")
            seen.add(name)
            kind = stat.S_IFMT(member.external_attr >> 16)
            if kind not in (0, stat.S_IFDIR if member.is_dir() else stat.S_IFREG):
                raise ValueError(f"unexpected ZIP member type: {name!r}")
            target = output.joinpath(*parts)
            if member.is_dir():
                target.mkdir(parents=True, exist_ok=True)
            else:
                target.parent.mkdir(parents=True, exist_ok=True)
                with bundle.open(member) as source, target.open("xb") as dest:
                    shutil.copyfileobj(source, dest)


def open_tar_member(archive: tarfile.TarFile, member: tarfile.TarInfo):
    stream = archive.extractfile(member)
    if stream is None:
        raise ValueError(f"archive member is not readable: {member.name}")
    return stream


def stream_digest(stream):
    digest = hashlib.sha256()
    for block in iter(lambda: stream.read(65536), b""):
        digest.update(block)
    return digest.digest()


def verify_npm_packages(directory, version):
    number = r"(?:0|[1-9][0-9]*)"
    tagged = rf"{number}\.{number}\.{number}(?:-rc\.{number})?"
    unstable = r"0\.0\.0-(?:unstable\.(?:[1-9][0-9]{11}\.)?|preview\.[1-9][0-9]{11}\.)[1-9][0-9]*\.[1-9][0-9]*"
    if not re.fullmatch(rf"(?:{tagged}|{unstable})", version):
        raise ValueError("invalid approved npm release version")
    names = [
        f"datamitsu-{platform}-{arch}"
        for platform in ("darwin", "freebsd", "linux", "win32")
        for arch in ("arm64", "x64")
    ] + ["datamitsu"]
    if {p.name for p in directory.glob("*.tgz")} != {f"{name}.tgz" for name in names}:
        raise ValueError("unexpected npm package inventory")
    for name in names:
        with tarfile.open(directory / f"{name}.tgz", "r:gz") as bundle:
            metadata = []
            seen = set()
            directories = set()
            files = set()
            for member in bundle:
                path = member.name.removesuffix("/") if member.isdir() else member.name
                if "\\" in path or any(
                    part in ("", ".", "..") for part in path.split("/")
                ):
                    raise ValueError(f"noncanonical npm archive path in {name}.tgz")
                if path == "package" and not member.isdir():
                    raise ValueError(f"invalid package root in {name}.tgz")
                if path != "package" and not path.startswith("package/"):
                    raise ValueError(f"unexpected npm archive root in {name}.tgz")
                if path in seen or not (member.isdir() or member.isfile()):
                    raise ValueError(
                        f"duplicate or unsupported npm archive member in {name}.tgz"
                    )
                seen.add(path)
                parents = {str(parent) for parent in Path(path).parents}
                if parents & files or (member.isfile() and path in directories):
                    raise ValueError(f"conflicting npm archive member in {name}.tgz")
                directories.update(parents)
                if member.isfile():
                    files.add(path)
                if path == "package/package.json":
                    metadata.append(member)
            if (
                len(metadata) != 1
                or not metadata[0].isfile()
                or metadata[0].size > 65536
            ):
                raise ValueError(f"invalid package.json in {name}.tgz")
            with open_tar_member(bundle, metadata[0]) as source:
                package = json.load(source)
                if "tag" in package or "publishConfig" in package:
                    raise ValueError(
                        f"npm publication overrides are forbidden in {name}.tgz"
                    )
            if name == "datamitsu":
                pin = bundle.getmember("package/parsers-oci.json")
                expected_pin = directory.parent / "parsers-oci.json"
                if (
                    not pin.isfile()
                    or pin.size > 65536
                    or pin.size != expected_pin.stat().st_size
                ):
                    raise ValueError("invalid parser pin in launcher tarball")
                with open_tar_member(bundle, pin) as source:
                    if source.read() != expected_pin.read_bytes():
                        raise ValueError(
                            "launcher parser pin differs from prepared parser pin"
                        )
        if (
            package.get("name") != f"@datamitsu/{name}"
            or package.get("version") != version
        ):
            raise ValueError(f"unexpected npm coordinates in {name}.tgz")
        if name == "datamitsu":
            expected = {f"@datamitsu/{platform}": version for platform in names[:-1]}
            if package.get("optionalDependencies") != expected:
                raise ValueError(
                    "launcher platform dependencies do not match the approved version"
                )


def verify_distribution_hashes(directory, names):
    expected = []
    for name in sorted(names):
        with (directory / name).open("rb") as artifact:
            if not (directory / name).stat().st_size:
                raise ValueError(f"empty release artifact: {name}")
            expected.append(
                f"{hashlib.file_digest(artifact, 'sha256').hexdigest()}  {name}"
            )
    if sorted((directory / "SHA256SUMS").read_text().splitlines()) != sorted(expected):
        raise ValueError(f"distribution checksums differ in {directory.name}")


def verify_gem_payload(dist):
    expected = {}
    for platform in ("linux", "darwin", "freebsd", "windows"):
        suffix = ".exe" if platform == "windows" else ""
        for arch, ruby_arch in (("amd64", "x64"), ("arm64", "arm64")):
            expected[f"libexec/datamitsu-{platform}-{ruby_arch}/datamitsu{suffix}"] = (
                dist / "binaries" / f"datamitsu-{platform}_{arch}{suffix}"
            )
    seen = set()
    with tarfile.open(dist / "ruby" / "datamitsu.gem", "r:") as gem:
        data = [member for member in gem if member.name == "data.tar.gz"]
        if len(data) != 1 or not data[0].isfile():
            raise ValueError("missing or ambiguous gem data archive")
        with (
            open_tar_member(gem, data[0]) as compressed,
            tarfile.open(fileobj=compressed, mode="r|gz") as payload,
        ):
            for member in payload:
                if member.name not in expected and member.name != "bin/datamitsu":
                    continue
                if (
                    member.name in seen
                    or not member.isfile()
                    or not member.size
                    or not member.mode & 0o111
                ):
                    raise ValueError(f"invalid gem executable: {member.name}")
                seen.add(member.name)
                if member.name in expected:
                    with (
                        open_tar_member(payload, member) as actual,
                        expected[member.name].open("rb") as source,
                    ):
                        if (
                            stream_digest(actual)
                            != hashlib.file_digest(source, "sha256").digest()
                        ):
                            raise ValueError(
                                f"gem executable differs from prepared binary: {member.name}"
                            )
    if seen != expected.keys() | {"bin/datamitsu"}:
        raise ValueError("incomplete gem executable inventory")


def verify_tagged_wheels(dist, version):
    wheel_version = version.replace("-rc.", "rc", 1)
    targets = {
        "manylinux2014_x86_64": ("linux", "amd64"),
        "manylinux2014_aarch64": ("linux", "arm64"),
        "macosx_13_0_x86_64": ("darwin", "amd64"),
        "macosx_13_0_arm64": ("darwin", "arm64"),
        "win_amd64": ("windows", "amd64"),
        "win_arm64": ("windows", "arm64"),
    }
    wheels = {
        f"datamitsu-{wheel_version}-py3-none-{tag}.whl": target
        for tag, target in targets.items()
    }
    if {wheel.name for wheel in (dist / "python").glob("*.whl")} != wheels.keys():
        raise ValueError("unexpected tagged wheel inventory")
    verify_distribution_hashes(dist / "python", wheels)
    metadata_path = f"datamitsu-{wheel_version}.dist-info/METADATA"
    for name, (platform, arch) in wheels.items():
        suffix = ".exe" if platform == "windows" else ""
        python_arch = "x86_64" if arch == "amd64" else arch
        binary_name = (
            f"datamitsu/bin/datamitsu-{platform}-{python_arch}/datamitsu{suffix}"
        )
        expected = dist / "binaries" / f"datamitsu-{platform}_{arch}{suffix}"
        with ZipFile(dist / "python" / name) as wheel:
            entries = [
                entry for entry in wheel.infolist() if entry.filename == metadata_path
            ]
            if len(entries) != 1 or not 0 < entries[0].file_size <= 65536:
                raise ValueError(
                    f"missing, duplicate, or oversized wheel metadata: {name}"
                )
            metadata = BytesParser().parsebytes(
                wheel.read(entries[0]), headersonly=True
            )
            if metadata.get_all("Name") != ["datamitsu"] or metadata.get_all(
                "Version"
            ) != [wheel_version]:
                raise ValueError(
                    f"wheel metadata does not match approved release: {name}"
                )
            binaries = [
                entry for entry in wheel.infolist() if entry.filename == binary_name
            ]
            if (
                len(binaries) != 1
                or not 0 < binaries[0].file_size == expected.stat().st_size
            ):
                raise ValueError(
                    f"missing, duplicate, or wrong-size wheel executable: {name}"
                )
            with wheel.open(binaries[0]) as actual, expected.open("rb") as source:
                if (
                    stream_digest(actual)
                    != hashlib.file_digest(source, "sha256").digest()
                ):
                    raise ValueError(
                        f"wheel executable differs from prepared binary: {name}"
                    )


def verify_tagged_distributions(dist, version):
    verify_tagged_wheels(dist, version)
    if "-rc." not in version:
        verify_distribution_hashes(
            dist / "setup-action", ["action.yml", "dist/index.mjs", "README.md"]
        )


def stage(output, artifact_id, digest, version):
    if not re.fullmatch(r"[1-9][0-9]*", artifact_id) or not re.fullmatch(
        r"(?:sha256:)?[0-9a-f]{64}", digest
    ):
        raise ValueError("Invalid release bundle identity")
    expected = "sha256:" + digest.removeprefix("sha256:")
    repo = os.environ["GITHUB_REPOSITORY"]
    api = f"repos/{repo}/actions/artifacts/{artifact_id}"
    record = json.loads(subprocess.check_output(["gh", "api", api]))
    if (
        str(record["id"]) != artifact_id
        or str(record["workflow_run"]["id"]) != os.environ["GITHUB_RUN_ID"]
        or record["workflow_run"]["head_sha"] != os.environ["GITHUB_SHA"]
        or record["name"] != "release-bundle-" + os.environ["GITHUB_RUN_ATTEMPT"]
        or record["digest"] != expected
        or record["expired"] is not False
    ):
        raise ValueError("Bundle does not match the current release run")
    output.mkdir(exist_ok=False)
    with tempfile.TemporaryFile(dir=output.parent) as archive:
        subprocess.run(["gh", "api", api + "/zip"], stdout=archive, check=True)
        archive.seek(0)
        if "sha256:" + hashlib.file_digest(archive, "sha256").hexdigest() != expected:
            raise ValueError("Downloaded release bundle differs from its digest")
        archive.seek(0)
        unpack(archive, output)
    dist = output / "dist"
    if {entry.name for entry in output.iterdir()} != {"dist"}:
        raise ValueError("Expected a single distribution directory")
    verify_npm_packages(dist / "npm", version)
    verify_distribution_hashes(dist / "ruby", ["datamitsu.gem"])
    verify_gem_payload(dist)
    for name in (
        "datamitsu-debian.oci.tar",
        "datamitsu-alpine.oci.tar",
        "parsers-oci.json",
        "parsers-oci-manifest.json",
    ):
        if not (dist / name).is_file() or not (dist / name).stat().st_size:
            raise ValueError(f"Missing release payload: {name}")
    if version.startswith(("0.0.0-unstable.", "0.0.0-preview.")):
        if any(dist.glob("*.vsix")):
            raise ValueError("Manual releases do not deliver an editor extension")
    else:
        subprocess.run(
            [
                sys.executable,
                "-I",
                str(Path(__file__).with_name("publish-prepared-vsix.py")),
                "check",
                str(dist / f"datamitsu-{version}.vsix"),
                version,
            ],
            check=True,
        )
        verify_tagged_distributions(dist, version)


if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "--check-gem-layout":
        verify_gem_payload(Path(sys.argv[2]))
    else:
        stage(Path(os.environ["RUNNER_TEMP"]) / "release-payload", *sys.argv[1:])
