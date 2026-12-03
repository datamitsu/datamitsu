import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPTS = Path(__file__).resolve().parent


class GemPackageTest(unittest.TestCase):
    def test_native_version_and_eight_executables(self):
        version = "0.0.0.1.preview.202612011200.123.1"
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for subdir in ("dist/binaries", "dist/ruby", "bin"):
                (root / subdir).mkdir(parents=True)
            (root / "bin/datamitsu").write_text("#!/usr/bin/env ruby\n")
            (root / "bin/datamitsu").chmod(0o755)
            for system in ("linux", "darwin", "freebsd", "windows"):
                suffix = ".exe" if system == "windows" else ""
                for arch in ("arm64", "amd64"):
                    name = f"datamitsu-{system}_{arch}{suffix}"
                    data = name.encode()
                    (root / "dist/binaries" / name).write_bytes(data)
                    gem_arch = "x64" if arch == "amd64" else arch
                    binary = (
                        root
                        / f"libexec/datamitsu-{system}-{gem_arch}/datamitsu{suffix}"
                    )
                    binary.parent.mkdir(parents=True)
                    binary.write_bytes(data)
                    binary.chmod(0o755)
            (root / "datamitsu.gemspec").write_text(f"""Gem::Specification.new do |s|
  s.name = 'datamitsu'; s.version = '{version}'; s.summary = 'CLI fixture'; s.authors = ['Fixture']
  s.executables = ['datamitsu']; s.files = ['bin/datamitsu'] + Dir['libexec/**/*'].select {{ |f| File.file?(f) }}
end
""")
            gem = "dist/ruby/datamitsu.gem"
            build = ["gem", "build", "datamitsu.gemspec", "--output", gem]
            check_version = ["ruby", str(SCRIPTS / "check-release-gem.rb"), gem]
            check_files = [
                sys.executable,
                "-I",
                str(SCRIPTS / "stage-release-payloads.py"),
                "--check-gem-layout",
                "dist",
            ]
            subprocess.run(build, cwd=root, capture_output=True, check=True)
            subprocess.run(
                [*check_version, version], cwd=root, capture_output=True, check=True
            )
            subprocess.run(check_files, cwd=root, capture_output=True, check=True)
            wrong = subprocess.run(
                [*check_version, "1.0.0"], cwd=root, capture_output=True, check=False
            )
            self.assertNotEqual(wrong.returncode, 0)
            self.assertIn(b"Gem specification", wrong.stderr)
            (root / "libexec/datamitsu-windows-arm64/datamitsu.exe").unlink()
            subprocess.run(build, cwd=root, capture_output=True, check=True)
            incomplete = subprocess.run(
                check_files, cwd=root, capture_output=True, check=False
            )
            self.assertNotEqual(incomplete.returncode, 0)
            self.assertIn(b"incomplete gem executable inventory", incomplete.stderr)


if __name__ == "__main__":
    unittest.main()
