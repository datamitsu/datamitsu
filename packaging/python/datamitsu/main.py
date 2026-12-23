import os
import platform
import shutil
import sys

ISSUE_URL = "https://github.com/datamitsu/datamitsu/issues/new"
ARCH_MAPPING = {
  "amd64": "x86_64",
  "x86_64": "x86_64",
  "aarch64": "arm64",
  "arm64": "arm64",
}


def main():
  os_name = platform.system().lower()
  arch = platform.machine().lower()
  arch = ARCH_MAPPING.get(arch, arch)
  ext = ".exe" if os_name == "windows" else ""
  subfolder = f"datamitsu-{os_name}-{arch}"
  executable = os.path.join(os.path.dirname(__file__), "bin", subfolder, "datamitsu" + ext)
  if not os.path.isfile(executable):
    print(
      f"Couldn't find binary {executable}. Please create an issue: {ISSUE_URL}",
      file=sys.stderr,
    )
    return 1

  launcher = shutil.which("datamitsu")
  invoked = sys.argv[0]
  # pip's Windows entrypoint strips the executable suffix from argv[0].
  if os_name == "windows" and not invoked.lower().endswith(".exe"):
    invoked += ".exe"
  try:
    on_path = launcher is not None and os.path.samefile(launcher, invoked)
  except OSError:
    on_path = False

  args = sys.argv[1:]
  own_args = args[: args.index("--")] if "--" in args else args
  if (
    on_path
    and not os.environ.get("DATAMITSU_BINARY_COMMAND")
    and not any(
      arg == "--binary-command" or arg.startswith("--binary-command=") for arg in own_args
    )
  ):
    args = ["--binary-command", "datamitsu", *args]

  if os_name == "windows":
    import subprocess

    result = subprocess.run([executable, *args], check=False)
    sys.exit(result.returncode)
  else:
    try:
      os.execvp(executable, [executable, *args])
    except OSError as e:
      print(f"Failed to execute {executable}: {e}", file=sys.stderr)
      return 1
