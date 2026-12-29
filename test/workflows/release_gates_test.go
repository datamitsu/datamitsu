// cspell:ignore NOSYSTEM Fheads Ffeature Fproduct Fmissing
package workflows_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

const (
	releasePlan   = "../../.github/scripts/release-plan.py"
	releaseResult = "../../.github/scripts/release-result.py"
)

// Hooks export repository paths. A fixture and all of its Git children must
// use only the repository in their own working directory.
func fixtureEnv() []string {
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "GIT_") {
			env = append(env, entry)
		}
	}
	return append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
}

func runPython(t *testing.T, dir, script string, env map[string]string, args ...string) ([]byte, error) {
	t.Helper()
	absolute, err := filepath.Abs(script)
	if err != nil {
		t.Fatal(err)
	}
	argv := append([]string{absolute}, args...)
	cmd := exec.CommandContext(t.Context(), "python3", argv...)
	cmd.Dir = dir
	cmd.Env = fixtureEnv()
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	return cmd.CombinedOutput()
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = fixtureEnv()
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func releaseRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	git(t, dir, "config", "user.name", "workflow-test")
	git(t, dir, "config", "user.email", "workflow@example.invalid")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.invalid/datamitsu\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "go.mod")
	git(t, dir, "commit", "-qm", "source")
	sha := git(t, dir, "rev-parse", "HEAD")
	git(t, dir, "update-ref", "refs/remotes/origin/main", sha)
	return dir, sha
}

func planEnv(sha, output string) map[string]string {
	return map[string]string{
		"GITHUB_REPOSITORY": "datamitsu/datamitsu", "DEFAULT_BRANCH": "main",
		"GITHUB_SHA": sha, "GITHUB_WORKFLOW_SHA": sha, "GITHUB_REF": "refs/heads/main",
		"GITHUB_REF_PROTECTED": "true", "GITHUB_EVENT_NAME": "workflow_dispatch",
		"GITHUB_RUN_ID": "381", "GITHUB_RUN_ATTEMPT": "1", "RELEASE_MODE": "unstable",
		"PRODUCT_REF": "", "GITHUB_OUTPUT": output,
	}
}

func fakeGH(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "gh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestReleasePlanRoutesDispatchAndResolvesProductRef(t *testing.T) {
	dir, sha := releaseRepo(t)
	ghDir := fakeGH(t, `case "$*" in
  "api repos/datamitsu/datamitsu/commits/refs%2Fheads%2Ffeature%2Fproduct --jq .sha") printf '%s\n' "$PRODUCT_SHA" ;;
  "api repos/datamitsu/datamitsu/actions/workflows/release.yml --jq .id") printf '7654321\n' ;;
  *) exit 9 ;;
esac`)
	for _, tc := range []struct{ mode, productRef, tagPrefix, sourceRef string }{
		{"verify", "", "", "refs/heads/main"},
		{"unstable", "feature/product", "unstable-", "refs/heads/feature/product"},
		{"prerelease", "", "preview-", "refs/heads/main"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "output")
			env := planEnv(sha, out)
			env["RELEASE_MODE"], env["PRODUCT_REF"], env["PRODUCT_SHA"] = tc.mode, tc.productRef, sha
			env["PATH"] = ghDir + string(os.PathListSeparator) + os.Getenv("PATH")
			if data, err := runPython(t, dir, releasePlan, env); err != nil {
				t.Fatalf("release plan: %v: %s", err, data)
			}
			got, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			text := string(got)
			for _, want := range []string{"mode=" + tc.mode + "\n", "workflow_id=7654321\n", "sha=" + sha + "\n", "source_ref=" + tc.sourceRef + "\n"} {
				if !strings.Contains(text, want) {
					t.Errorf("outputs lack %q: %s", want, text)
				}
			}
			if tc.tagPrefix != "" && !strings.Contains(text, "tag="+tc.tagPrefix) {
				t.Errorf("tag lacks %q: %s", tc.tagPrefix, text)
			}
		})
	}
}

func TestReleasePlanRejectsWrongWorkflowAndUntrustedInputs(t *testing.T) {
	dir, sha := releaseRepo(t)
	for _, tc := range []struct {
		name   string
		mutate func(map[string]string)
	}{
		{"unknown mode", func(e map[string]string) { e["RELEASE_MODE"] = "stable" }},
		{"wrong workflow sha", func(e map[string]string) { e["GITHUB_WORKFLOW_SHA"] = strings.Repeat("c", 40) }},
		{"unprotected ref", func(e map[string]string) { e["GITHUB_REF_PROTECTED"] = "false" }},
		{"wrong workflow branch", func(e map[string]string) { e["GITHUB_REF"] = "refs/heads/feature" }},
		{"product cannot override prerelease", func(e map[string]string) { e["PRODUCT_REF"] = "feature/product"; e["RELEASE_MODE"] = "prerelease" }},
		{"rerun cannot publish", func(e map[string]string) { e["GITHUB_RUN_ATTEMPT"] = "2" }},
		{"verify needs a new dispatch", func(e map[string]string) { e["RELEASE_MODE"] = "verify"; e["GITHUB_RUN_ATTEMPT"] = "2" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "output")
			env := planEnv(sha, out)
			tc.mutate(env)
			if data, err := runPython(t, dir, releasePlan, env); err == nil {
				t.Fatalf("accepted invalid input: %s", data)
			}
			if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rejected plan wrote outputs: %v", err)
			}
		})
	}
}

func TestReleasePlanRequiresProductBranchAndTagTarget(t *testing.T) {
	dir, sha := releaseRepo(t)
	ghDir := fakeGH(t, `case "$*" in
  "api repos/datamitsu/datamitsu/commits/refs%2Fheads%2Fmissing --jq .sha") printf 'invalid\n' ;;
  "api repos/datamitsu/datamitsu/actions/workflows/release.yml --jq .id") printf '7654321\n' ;;
  *) exit 9 ;;
esac`)
	env := planEnv(sha, filepath.Join(t.TempDir(), "out"))
	env["PRODUCT_REF"] = "missing"
	env["PATH"] = ghDir + string(os.PathListSeparator) + os.Getenv("PATH")
	if data, err := runPython(t, dir, releasePlan, env); err == nil {
		t.Fatalf("accepted unresolved branch: %s", data)
	}
	git(t, dir, "tag", "v1.2.3", sha)
	env = planEnv(sha, filepath.Join(t.TempDir(), "out"))
	env["GITHUB_EVENT_NAME"], env["GITHUB_REF"] = "push", "refs/tags/v1.2.3"
	env["PATH"] = ghDir + string(os.PathListSeparator) + os.Getenv("PATH")
	if data, err := runPython(t, dir, releasePlan, env); err != nil {
		t.Fatalf("valid reachable stable tag rejected: %v: %s", err, data)
	}
}

func resultMap(mode string) map[string]map[string]string {
	all := []string{"npm", "images", "images-dockerhub", "parser", "github-release", "pypi", "rubygems", "setup-action", "install-manifests", "editor"}
	results := make(map[string]map[string]string, len(all)+3)
	for _, name := range all {
		results[name] = map[string]string{"result": "skipped"}
	}
	results["plan"], results["build"] = map[string]string{"result": "success"}, map[string]string{"result": "success"}
	results["admit"] = map[string]string{"result": "success"}
	selected := map[string][]string{
		"verify": {}, "unstable": {"npm", "images", "parser"},
		"prerelease": {"npm", "images", "parser", "github-release"},
		"rc":         {"npm", "images", "images-dockerhub", "parser", "github-release", "pypi", "rubygems"},
		"stable":     all,
	}[mode]
	for _, name := range selected {
		results[name]["result"] = "success"
	}
	return results
}

func TestReleaseResultRequiresCompleteRouteOutcomes(t *testing.T) {
	for _, mode := range []string{"verify", "unstable", "prerelease", "rc", "stable"} {
		t.Run(mode, func(t *testing.T) {
			encoded, err := json.Marshal(resultMap(mode))
			if err != nil {
				t.Fatal(err)
			}
			if data, err := runPython(t, ".", releaseResult, map[string]string{"RESULTS": string(encoded)}, mode); err != nil {
				t.Fatalf("complete route rejected: %v: %s", err, data)
			}
		})
	}
}

func TestReleaseResultFailsClosedForMissingFailedExtraAndUnexpectedVerifyWriter(t *testing.T) {
	for _, tc := range []struct{ name, mode, job, value string }{
		{"missing publisher", "unstable", "parser", "missing"},
		{"failed publisher", "stable", "npm", "failure"},
		{"extra writer", "unstable", "setup-action", "success"},
		{"unexpected verify writer", "verify", "images", "success"},
		{"admission unexpectedly skipped", "unstable", "admit", "skipped"},
		{"failed Docker Hub RC", "rc", "images-dockerhub", "failure"},
		{"skipped Docker Hub stable", "stable", "images-dockerhub", "skipped"},
		{"missing Docker Hub result", "rc", "images-dockerhub", "missing"},
		{"unexpected Docker Hub preview", "prerelease", "images-dockerhub", "success"},
		{"skipped PyPI stable", "stable", "pypi", "skipped"},
		{"failed PyPI RC", "rc", "pypi", "failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results := resultMap(tc.mode)
			if tc.value == "missing" {
				delete(results, tc.job)
			} else {
				results[tc.job] = map[string]string{"result": tc.value}
			}
			encoded, err := json.Marshal(results)
			if err != nil {
				t.Fatal(err)
			}
			data, err := runPython(t, ".", releaseResult, map[string]string{"RESULTS": string(encoded)}, tc.mode)
			if err == nil || !strings.Contains(string(data), "Promotion held") {
				t.Fatalf("unsafe route accepted: %v: %s", err, data)
			}
		})
	}
	encoded, _ := json.Marshal(resultMap("verify"))
	if data, err := runPython(t, ".", releaseResult, map[string]string{"RESULTS": string(encoded)}, "invented"); err == nil {
		t.Fatalf("unknown mode accepted: %s", data)
	}
}

// Stable-only publishing jobs must escape the intentionally skipped preview branch,
// while still requiring every direct prerequisite to succeed.
func TestStableReleaseJobsIgnoreOnlySkippedPreviewBranch(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			If    string `yaml:"if"`
			Needs any    `yaml:"needs"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	const wantIf = "!cancelled() && needs.plan.result == 'success' && needs.build.result == 'success' && needs.admit.result == 'success' && needs.github-release.result == 'success' && needs.plan.outputs.mode == 'stable'"
	wantNeeds := "plan,build,admit,github-release"
	for _, name := range []string{"editor", "setup-action", "install-manifests", "install-winget"} {
		job := wf.Jobs[name]
		var needs []string
		switch value := job.Needs.(type) {
		case string:
			needs = []string{value}
		case []any:
			needs = make([]string, 0, len(value))
			for _, item := range value {
				need, ok := item.(string)
				if !ok {
					t.Fatalf("%s has non-string need %v", name, item)
				}
				needs = append(needs, need)
			}
		default:
			t.Fatalf("%s has unsupported needs value %T", name, job.Needs)
		}
		if strings.Join(needs, ",") != wantNeeds {
			t.Errorf("%s needs = %v, want %s", name, needs, wantNeeds)
		}
		if job.If != wantIf {
			t.Errorf("%s if = %q, want %q", name, job.If, wantIf)
		}
	}
}

func TestWebsiteDeployAcceptsOnlyStableReleaseTags(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/deploy-website.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct{ Name, If, Run string } `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	var script string
	for _, step := range wf.Jobs["build"].Steps {
		if step.Name == "Validate stable release tag" {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("stable tag validation entrypoint is missing")
	}
	for _, tc := range []struct {
		tag string
		ok  bool
	}{{"v1.2.3", true}, {"v0.0.0", true}, {"v1.2.3-rc.1", false}, {"v01.2.3", false}} {
		t.Run(tc.tag, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-c", script)
			cmd.Env = append(os.Environ(), "RELEASE_TAG="+tc.tag)
			if _, err := cmd.CombinedOutput(); (err == nil) != tc.ok {
				t.Fatalf("stable tag validation result for %q: %v", tc.tag, err)
			}
		})
	}
}
