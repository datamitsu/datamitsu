"""Smoke-test a local wheel or gem, or a fresh native package-manager install."""

# cspell:ignore SYSTEMROOT WINDIR NOSYSTEM
import argparse
import datetime
import json
import os
import runpy
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

CONFIG = """globalThis.getMinVersion = () => "0.0.0";
const { binaryCommand, binaryPath, env } = facts();
if (env.LAUNCHER_PROBE && binaryCommand !== "datamitsu") {
  throw new Error("Expected the default launcher while forwarding tool arguments");
}
globalThis.getConfig = input => ({
  ...input,
  sharedStorage: { ...input.sharedStorage, "launcher-probe-binary": binaryPath },
  apps: { ...input.apps, "launcher-probe-echo": { shell: { name: "echo" } } },
  managedConfigs: { "launcher.txt": { scope: "git-root", content: () => binaryCommand } },
});
"""
FLAGS = ("--no-auto-config", "--config", "launcher.config.js")


def run(cwd, env, *args, capture=True):
    executable = shutil.which(args[0], path=env["PATH"])
    if executable is None:
        raise FileNotFoundError(f"Executable not found: {args[0]}")
    return subprocess.run(
        (executable, *args[1:]),
        cwd=cwd,
        env=env,
        check=True,
        stdout=subprocess.PIPE if capture else None,
        encoding="utf-8" if capture else None,
        timeout=120,
    ).stdout


def powershell_path(cwd, env, command):
    return run(
        cwd,
        env,
        "powershell.exe",
        "-NoProfile",
        "-NonInteractive",
        "-Command",
        "[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false); "
        "$ErrorActionPreference = 'Stop'; " + command,
    ).strip()


def native_manifest(channel, spec, root):
    renderer = runpy.run_path(
        str(
            Path(__file__).resolve().parents[1]
            / ".github/scripts/publish-release-manifests.py"
        )
    )
    inputs = json.loads(spec.read_text(encoding="utf-8"))
    version = inputs["version"]
    if not renderer["VERSION_RE"].fullmatch(version):
        raise ValueError("Expected a stable release version")
    repository = "datamitsu/datamitsu"
    platforms = (
        ("darwin_arm64", "darwin_amd64", "linux_arm64", "linux_amd64")
        if channel == "homebrew"
        else ("windows_amd64", "windows_arm64")
    )
    assets = {}
    snapshot = root / "archives"
    snapshot.mkdir()
    for platform in platforms:
        extension = ".tar.gz" if channel == "homebrew" else ".zip"
        name = f"datamitsu_{version}_{platform}{extension}"
        pin = inputs["sha256"].get(name, "")
        if not pin.startswith("sha256:") or not renderer["SHA256_RE"].fullmatch(
            pin[7:]
        ):
            raise ValueError(f"Missing or invalid SHA-256 pin for {name}")
        archive = snapshot / name
        shutil.copyfile(spec.parent / name, archive)
        if renderer["digest"](archive) != pin[7:]:
            raise ValueError(f"SHA-256 mismatch for {name}")
        assets[name] = archive
    if channel == "winget":
        target = root / "manifests"
        target.mkdir()
        for path, content in renderer["winget_files"](
            version, repository, assets, datetime.date.today().isoformat()
        ).items():
            (target / Path(path).name).write_bytes(content)
    else:
        target = root / ("datamitsu.rb" if channel == "homebrew" else "datamitsu.json")
        target.write_bytes(renderer[channel](version, repository, assets))
    return target, version


def install(channel, artifact, root, env, artifact_version=""):
    if channel == "wheel":
        venv = root / "venv"
        run(root, env, sys.executable, "-m", "venv", str(venv))
        bindir = venv / ("Scripts" if os.name == "nt" else "bin")
        python = bindir / ("python.exe" if os.name == "nt" else "python")
        env["PATH"] = str(bindir) + os.pathsep + env["PATH"]
        run(
            root,
            env,
            str(python),
            "-Im",
            "pip",
            "--isolated",
            "install",
            "--no-index",
            "--no-deps",
            str(artifact),
        )
        return venv
    if channel == "gem":
        gems, bindir = root / "gems", root / "bin"
        env.update(GEM_HOME=str(gems), GEM_PATH=str(gems))
        run(
            root,
            env,
            "gem",
            "install",
            "--local",
            "--no-document",
            "--bindir",
            str(bindir),
            str(artifact),
        )
        env["PATH"] = str(bindir) + os.pathsep + env["PATH"]
        return gems
    if channel == "homebrew":
        env.update(HOMEBREW_NO_AUTO_UPDATE="1", HOMEBREW_NO_ANALYTICS="1")
        run(root, env, "brew", "install", "--cask", str(artifact))
        return (
            Path(run(root, env, "brew", "--caskroom", "datamitsu").strip())
            / artifact_version
        )
    if channel == "scoop":
        scoop_script = next(
            (
                Path(p) / "scoop.ps1"
                for p in env["PATH"].split(os.pathsep)
                if (Path(p) / "scoop.ps1").is_file()
            ),
            None,
        )
        if scoop_script is None:
            raise SystemExit("Provision Scoop and put its shims directory on PATH")
        scoop_script = scoop_script.absolute()
        run(
            root,
            env,
            "powershell.exe",
            "-NoProfile",
            "-NonInteractive",
            "-File",
            str(scoop_script),
            "install",
            "--no-update-scoop",
            str(artifact),
            capture=False,
        )
        prefix = Path(
            powershell_path(
                root,
                dict(env, SCOOP_PROBE_SCRIPT=str(scoop_script)),
                "& $env:SCOOP_PROBE_SCRIPT prefix datamitsu",
            )
        )
        if not prefix.is_absolute():
            raise AssertionError(
                f"Scoop prefix must be an absolute path, got {str(prefix)!r}"
            )
        return prefix
    settings = json.loads(run(root, env, "winget.exe", "settings", "export"))
    if settings.get("adminSettings", {}).get("LocalManifestFiles") is not True:
        raise SystemExit(
            "Enable WinGet LocalManifestFiles on the disposable runner before testing"
        )
    destination = root / "winget"
    run(
        root,
        env,
        "winget.exe",
        "install",
        "--manifest",
        str(artifact),
        "--scope",
        "user",
        "--location",
        str(destination),
        "--disable-interactivity",
        "--accept-package-agreements",
        capture=False,
    )
    links = Path(env["LOCALAPPDATA"]) / "Microsoft" / "WinGet" / "Links"
    if not (links / "datamitsu.exe").is_file():
        raise AssertionError(
            "WinGet did not register datamitsu.exe in its portable links directory"
        )
    registered_path = powershell_path(
        root,
        env,
        "$parts = foreach ($scope in 'Machine', 'User') { [Environment]::GetEnvironmentVariable('Path', $scope) }; "
        "[Environment]::ExpandEnvironmentVariables(($parts -join ';'))",
    )
    launcher = shutil.which("datamitsu", path=registered_path)
    if launcher is None or Path(launcher).absolute() != links / "datamitsu.exe":
        raise AssertionError(
            "Datamitsu is not discoverable through the registered WinGet PATH"
        )
    env["PATH"] = registered_path
    return destination


def smoke(channel, artifact, disposable):
    native = channel not in {"wheel", "gem"}
    if native and not disposable:
        raise SystemExit(
            "Native installers require --disposable-runner; use a throwaway VM with no Datamitsu installed."
        )
    if channel in {"scoop", "winget"} and os.name != "nt":
        raise SystemExit(f"{channel} requires Windows")
    with tempfile.TemporaryDirectory(prefix="datamitsu-install-") as temp:
        root = Path(temp).resolve()
        project = root / "consumer"
        project.mkdir()
        home = root / "home"
        home.mkdir()
        if native:
            env = {
                key: value
                for key, value in os.environ.items()
                if not key.upper().startswith(("DATAMITSU_", "GIT_"))
            }
            if shutil.which("datamitsu", path=env.get("PATH")):
                raise SystemExit("The disposable runner already has Datamitsu on PATH")
            manifest, version = native_manifest(channel, artifact, root)
            install_root = install(channel, manifest, root, env, version).resolve(
                strict=True
            )
            registered_path = env["PATH"]
        else:
            registered_path = os.environ["PATH"]
        env = {
            key: os.environ[key]
            for key in ("SYSTEMROOT", "WINDIR", "COMSPEC", "PATHEXT")
            if key in os.environ
        }
        env.update(
            PATH=registered_path,
            HOME=str(home),
            USERPROFILE=str(home),
            APPDATA=str(home / "appdata"),
            LOCALAPPDATA=str(home / "local"),
            XDG_CONFIG_HOME=str(home / ".config"),
        )
        env.update(
            DATAMITSU_OFFLINE="1",
            DATAMITSU_NO_OCI="1",
            DATAMITSU_CACHE_DIR=str(root / "cache"),
            GIT_CONFIG_NOSYSTEM="1",
            GIT_CONFIG_GLOBAL=os.devnull,
        )
        if not native:
            install_root = install(channel, artifact, root, env).resolve(strict=True)
        run(project, env, "git", "init", "-q")
        (project / "launcher.config.js").write_text(CONFIG, encoding="utf-8")
        run(project, env, "datamitsu", *FLAGS, "init")
        marker_path = project / ".datamitsu" / "launcher.json"

        def read_marker():
            return json.loads(marker_path.read_text(encoding="utf-8"))

        marker = read_marker()
        binary = Path(marker["binaryPath"]).resolve(strict=True)
        if not binary.is_relative_to(install_root):
            raise AssertionError(
                f"Launcher ran {binary}, outside the test installation {install_root}"
            )
        # Scoop's separate executable shim does not share the payload's file identity.
        expected = str(binary) if channel == "scoop" else "datamitsu"
        if marker["command"] != expected:
            raise AssertionError(
                f"Expected launcher {expected!r}, got {marker['command']!r}"
            )
        run(project, env, str(binary), *FLAGS, "config", "reconcile", "--skip-fix")
        if (project / "launcher.txt").read_text(encoding="utf-8") != marker["command"]:
            raise AssertionError(
                "Reconcile did not preserve the recorded launcher command"
            )

        def check_identity(child_env):
            resolved = json.loads(
                run(project, child_env, marker["command"], *FLAGS, "config", "show")
            )
            if (
                Path(resolved["sharedStorage"]["launcher-probe-binary"]).resolve(
                    strict=True
                )
                != binary
            ):
                raise AssertionError(
                    "The recorded launcher did not execute the installed binary"
                )

        check_identity(env)
        if channel == "wheel":
            wheel_launcher = shutil.which("datamitsu", path=env["PATH"])
            if wheel_launcher is None:
                raise AssertionError("Wheel console script is missing")
            shadow = root / "shadow"
            shadow.mkdir()
            shadow_executable = shadow / (
                "datamitsu.exe" if os.name == "nt" else "datamitsu"
            )
            shutil.copy2(binary, shadow_executable)
            shadow_env = dict(env, PATH=str(shadow) + os.pathsep + env["PATH"])

            def check_wheel_marker(expected_command):
                updated = read_marker()
                if updated["command"] != expected_command:
                    raise AssertionError(
                        f"Expected wheel launcher {expected_command!r}, got {updated['command']!r}"
                    )
                if Path(updated["binaryPath"]).resolve(strict=True) != binary:
                    raise AssertionError(
                        "Wheel invocation did not execute the installed binary"
                    )

            run(project, shadow_env, wheel_launcher, *FLAGS, "init")
            check_wheel_marker(str(binary))
            override_env = dict(env, DATAMITSU_BINARY_COMMAND="env-launcher")
            run(project, override_env, wheel_launcher, *FLAGS, "init")
            check_wheel_marker("env-launcher")
            for index, child_env in enumerate((env, override_env, shadow_env)):
                for joined in (False, True):
                    expected_override = f"custom-launcher-{index}-{int(joined)}"
                    override = (
                        (f"--binary-command={expected_override}",)
                        if joined
                        else ("--binary-command", expected_override)
                    )
                    run(project, child_env, wheel_launcher, *override, *FLAGS, "init")
                    check_wheel_marker(expected_override)
            if os.name != "nt":
                marker_path.unlink()
                token = "--binary-command=tool-argument"
                if (
                    run(
                        project,
                        dict(env, LAUNCHER_PROBE="1"),
                        "datamitsu",
                        *FLAGS,
                        "exec",
                        "launcher-probe-echo",
                        "--",
                        token,
                    ).strip()
                    != token
                ):
                    raise AssertionError("Wheel launcher changed the tool's arguments")
            run(project, env, "datamitsu", *FLAGS, "init")
            marker = read_marker()
            if (
                marker["command"] != expected
                or Path(marker["binaryPath"]).resolve(strict=True) != binary
            ):
                raise AssertionError(
                    "Default init did not restore the installed wheel launcher"
                )
        if os.name != "nt":
            activation = run(
                project,
                env,
                str(binary),
                "--no-auto-config",
                "source",
                "bash",
                "--config",
                "launcher.config.js",
            )
            active_env = json.loads(
                run(
                    project,
                    env,
                    "/bin/bash",
                    "-c",
                    'eval "$1" && exec "$2" -Ic \'import json, os; print(json.dumps(dict(os.environ)))\'',
                    "bash",
                    activation,
                    sys.executable,
                )
            )
            farm = Path(active_env["DATAMITSU_FARM"]).resolve(strict=True)
            if not farm.is_relative_to(root / "cache") or active_env["PATH"].split(
                os.pathsep
            )[0] != str(farm):
                raise AssertionError("Source did not activate the test farm")
            check_identity(active_env)
    print(f"{channel}: install, init, reconcile and launcher identity passed")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "channel", choices=("wheel", "gem", "homebrew", "scoop", "winget")
    )
    parser.add_argument(
        "artifact",
        type=Path,
        help="Local wheel/gem, or JSON with version and a sha256 map (sha256:<hex> per adjacent release archive); native installers fetch the pinned release payload",
    )
    parser.add_argument(
        "--disposable-runner",
        action="store_true",
        help="Allow native installation in a throwaway VM",
    )
    args = parser.parse_args()
    smoke(args.channel, args.artifact.resolve(strict=True), args.disposable_runner)


if __name__ == "__main__":
    main()
