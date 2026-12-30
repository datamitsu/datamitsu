package workflows_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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

func TestPreviewTagUsesDedicatedAppTokenBeforePublications(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	type step struct {
		Name string            `yaml:"name"`
		Uses string            `yaml:"uses"`
		With map[string]string `yaml:"with"`
		Env  map[string]string `yaml:"env"`
	}
	type job struct {
		Environment string            `yaml:"environment"`
		RunsOn      string            `yaml:"runs-on"`
		Permissions map[string]string `yaml:"permissions"`
		Needs       any               `yaml:"needs"`
		If          string            `yaml:"if"`
		Steps       []step            `yaml:"steps"`
	}
	var wf struct {
		Jobs map[string]job `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	preview := wf.Jobs["preview-tag"]
	if preview.RunsOn != "ubuntu-latest" || preview.Environment != "preview-tag" || len(preview.Permissions) != 0 {
		t.Fatalf("preview tag writer lacks a dedicated runner/environment or has GITHUB_TOKEN rights: %+v", preview)
	}
	if len(preview.Steps) != 2 {
		t.Fatalf("preview tag job has unexpected steps: %+v", preview.Steps)
	}
	app := preview.Steps[0]
	if pinned, _ := regexp.MatchString(`^actions/create-github-app-token@[0-9a-f]{40}$`, app.Uses); !pinned {
		t.Fatalf("preview tag job uses unexpected token action: %q", app.Uses)
	}
	for key, want := range map[string]string{
		"app-id":              "${{ vars.PREVIEW_TAG_APP_ID }}",
		"owner":               "datamitsu",
		"repositories":        "datamitsu",
		"permission-contents": "write",
		"private-key":         "${{ secrets.PREVIEW_TAG_PRIVATE_KEY }}",
	} {
		if app.With[key] != want {
			t.Errorf("App token input %s = %q, want %q", key, app.With[key], want)
		}
	}
	if preview.Steps[1].Env["GH_TOKEN"] != "${{ steps.app-token.outputs.token }}" {
		t.Fatal("tag creation does not use the installation token")
	}
	for _, name := range []string{"images", "parser"} {
		job := wf.Jobs[name]
		if !contains(job.Needs, "preview-tag") || !strings.Contains(job.If, "needs.preview-tag.result == 'success'") {
			t.Errorf("%s can publish without confirmed preview tag creation", name)
		}
		if !strings.Contains(job.If, "needs.preview-tag.result == 'skipped'") ||
			!strings.Contains(job.If, `"unstable","rc","stable"`) {
			t.Errorf("%s no longer admits non-prerelease routes without a preview tag: %s", name, job.If)
		}
	}
	for _, name := range []string{"npm", "github-release"} {
		job := wf.Jobs[name]
		if !contains(job.Needs, "images") || !contains(job.Needs, "parser") ||
			!strings.Contains(job.If, "needs.images.result == 'success'") ||
			!strings.Contains(job.If, "needs.parser.result == 'success'") {
			t.Errorf("%s is not still gated on completed image and parser publications", name)
		}
	}
	for name, job := range wf.Jobs {
		if name == "preview-tag" {
			continue
		}
		for _, step := range job.Steps {
			if strings.Contains(step.With["private-key"], "PREVIEW_TAG_PRIVATE_KEY") {
				t.Errorf("App private key is exposed to job %s", name)
			}
		}
	}
	if strings.Contains(wf.Jobs["preview-tag"].Steps[1].Env["GH_TOKEN"], "github.token") {
		t.Fatal("preview tag creation still uses GITHUB_TOKEN")
	}
}

func contains(values any, want string) bool {
	switch items := values.(type) {
	case string:
		return items == want
	case []string:
		if slices.Contains(items, want) {
			return true
		}
	case []any:
		for _, item := range items {
			if item == want {
				return true
			}
		}
	}
	return false
}
