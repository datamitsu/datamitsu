package workflows_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

func TestParserStepVerifiesFromReleasePayload(t *testing.T) {
	workflow, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	var release struct {
		Jobs map[string]struct {
			Steps []struct{ Name, Run string }
		}
	}
	if err := yaml.Unmarshal(workflow, &release); err != nil {
		t.Fatal(err)
	}
	var script string
	for _, step := range release.Jobs["parser"].Steps {
		if step.Name == "Publish and sign versioned WASM module" {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("parser publish step not found")
	}
	root := t.TempDir()
	workspace := filepath.Join(root, "control checkout")
	scripts := filepath.Join(workspace, ".github", "scripts")
	bin := filepath.Join(root, "bin")
	for _, dir := range []string{scripts, bin, filepath.Join(root, "release-payload", "dist")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{"bash", "jq", "python3"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	verifier, err := os.ReadFile("../../.github/scripts/verify-oci-signature.py")
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(scripts, "verify-oci-signature.py"), string(verifier))
	write(filepath.Join(bin, "node"), `#!/bin/sh
set -eu
[ "$PWD" = "$RUNNER_TEMP/release-payload" ]
printf '%s\n' '{"ref":"ghcr.io/example/parsers","digest":"sha256:abc","sha256":"abc"}' > dist/parsers-oci.json
`)
	write(filepath.Join(bin, "cosign"), `#!/bin/sh
printf '%s\n' "$1" >> "$TRACE"
case "$1" in sign) exit 0;; verify) exit "$VERIFY_EXIT";; *) exit 99;; esac
`)
	write(filepath.Join(scripts, "verify-parsers-anonymous.sh"), `echo anonymous >> "$TRACE"`)
	for _, tc := range []struct{ name, code, trace string }{
		{"verified", "0", strings.Join([]string{"sign", "verify", "anonymous"}, "\n")},
		{"rejected", "23", strings.Join([]string{"sign", "verify"}, "\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := filepath.Join(t.TempDir(), "calls")
			cmd := exec.Command(filepath.Join(bin, "bash"), "--noprofile", "--norc", "-eo", "pipefail", "-c", script)
			cmd.Dir = workspace
			cmd.Env = []string{
				"PATH=" + bin, "RUNNER_TEMP=" + root, "GITHUB_WORKSPACE=" + workspace, "TRACE=" + trace, "VERIFY_EXIT=" + tc.code,
				"GITHUB_SERVER_URL=https://example.invalid", "GITHUB_WORKFLOW_REF=release@test", "GITHUB_WORKFLOW_SHA=abc",
			}
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if (tc.code == "0" && err != nil) || (tc.code != "0" && (!errors.As(err, &exit) || exit.ExitCode() != 23)) {
				t.Fatalf("expected exit %s, got %v: %s", tc.code, err, output)
			}
			calls, err := os.ReadFile(trace)
			if err != nil || strings.TrimSpace(string(calls)) != tc.trace {
				t.Fatalf("unexpected publisher sequence: %q (%v)", calls, err)
			}
		})
	}
}
