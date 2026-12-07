package workflows_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

func TestPreviewTagRequiresSuccessfulCreationAndExactRead(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct{ Steps []struct{ Name, Run string } }
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	var script string
	for _, step := range wf.Jobs["preview-tag"].Steps {
		if step.Name == "Create and confirm the admitted preview tag" {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("preview tag step missing")
	}
	bin := t.TempDir()
	const api = `#!/bin/sh
set -eu
if [ "$2" = --method ]; then
  [ "$*" = "api --method POST repos/test/repo/git/refs -f ref=refs/tags/$SOURCE_TAG -f sha=$GITHUB_SHA" ] || exit 98
  echo POST >> "$TRACE"
  [ "$SCENARIO" != denied ] || exit 1
else
  [ "$*" = "api repos/test/repo/git/ref/tags/$SOURCE_TAG" ] || exit 98
  echo GET >> "$TRACE"
  case "$SCENARIO" in
    empty) exit 0 ;;
    wrong-sha) GITHUB_SHA=other ;;
    wrong-tag) SOURCE_TAG=other ;;
  esac
fi
printf '{"ref":"refs/tags/%s","object":{"sha":"%s","type":"commit"}}\n' "$SOURCE_TAG" "$GITHUB_SHA"
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(api), 0o700); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 40)
	for _, scenario := range []string{"created", "denied", "empty", "wrong-sha", "wrong-tag"} {
		t.Run(scenario, func(t *testing.T) {
			trace := filepath.Join(t.TempDir(), "calls")
			cmd := exec.CommandContext(t.Context(), "bash", "-eo", "pipefail", "-c", script)
			cmd.Env = []string{
				"PATH=" + bin + ":" + os.Getenv("PATH"), "SCENARIO=" + scenario, "TRACE=" + trace,
				"GITHUB_RUN_ATTEMPT=1", "GITHUB_REPOSITORY=test/repo", "GITHUB_SHA=" + sha, "PREPARATION_SHA=" + sha,
				"VERSION=0.0.0-preview.202612071200.1.1", "SOURCE_TAG=auto-prerelease/datamitsu/0.0.0-preview.202612071200.1.1",
			}
			output, err := cmd.CombinedOutput()
			if (err == nil) != (scenario == "created") {
				t.Fatalf("unexpected tag result: %v: %s", err, output)
			}
			want := "POST\nGET\n"
			if scenario == "denied" {
				want = "POST\n"
			}
			calls, err := os.ReadFile(trace)
			if err != nil || string(calls) != want {
				t.Fatalf("expected %q, got %q: %v", want, calls, err)
			}
		})
	}
}
