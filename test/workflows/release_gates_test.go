// Package workflows_test guards structural invariants of the release workflow
// that no linter checks and no run ever reports. A release job that silently
// never executes looks exactly like a release job with nothing to do.
package workflows_test

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

const preflightWorkflowPath = "../../.github/workflows/release-preflight.yml"

func TestReleasePreflightJobsHaveRunnersAndExposeOutputs(t *testing.T) {
	raw, err := os.ReadFile(preflightWorkflowPath)
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			RunsOn  string            `yaml:"runs-on"`
			Outputs map[string]string `yaml:"outputs"`
			Steps   []struct {
				ID  string `yaml:"id"`
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	for name, job := range wf.Jobs {
		if len(job.Steps) > 0 && job.RunsOn == "" {
			t.Errorf("preflight job %q has steps but no runs-on", name)
		}
	}
	preflight, ok := wf.Jobs["preflight"]
	if !ok {
		t.Fatal("Release Preflight has no preflight job")
	}
	stepRuns := make(map[string]string, len(preflight.Steps))
	for _, step := range preflight.Steps {
		stepRuns[step.ID] = step.Run
	}

	consumed := regexp.MustCompile(`needs\.preflight\.outputs\.([A-Za-z_][A-Za-z0-9_]*)`)
	for _, match := range consumed.FindAllSubmatch(raw, -1) {
		name := string(match[1])
		mapping, ok := preflight.Outputs[name]
		if !ok {
			t.Errorf("consumer references needs.preflight.outputs.%s, but the job does not expose it", name)
			continue
		}
		source := regexp.MustCompile(`^\$\{\{\s*steps\.([A-Za-z_][A-Za-z0-9_]*)\.outputs\.([A-Za-z_][A-Za-z0-9_]*)\s*\}\}$`)
		parts := source.FindStringSubmatch(mapping)
		if len(parts) != 3 {
			t.Errorf("preflight output %s must map directly to a producing step output, got %q", name, mapping)
			continue
		}
		if _, ok := stepRuns[parts[1]]; !ok || !strings.Contains(string(raw), parts[2]+"=") || !strings.Contains(string(raw), "GITHUB_OUTPUT") {
			t.Errorf("preflight output %s maps to %s.%s without a matching output write", name, parts[1], parts[2])
		}
	}
}

const releaseWorkflowPath = "../../.github/workflows/release.yml"

type workflowJob struct {
	If          string            `yaml:"if"`
	Needs       any               `yaml:"needs"`
	Permissions map[string]string `yaml:"permissions"`
	Env         map[string]string `yaml:"env"`
	Steps       []struct {
		Name string            `yaml:"name"`
		ID   string            `yaml:"id"`
		If   string            `yaml:"if"`
		Run  string            `yaml:"run"`
		Uses string            `yaml:"uses"`
		With map[string]string `yaml:"with"`
		Env  map[string]string `yaml:"env"`
	} `yaml:"steps"`
}

type workflowFile struct {
	Jobs        map[string]workflowJob `yaml:"jobs"`
	Permissions map[string]string      `yaml:"permissions"`
	Env         map[string]string      `yaml:"env"`
}

// needsList normalizes the `needs:` key, which YAML allows as either a bare
// string or a sequence.
func (j workflowJob) needsList(t *testing.T, name string) []string {
	t.Helper()
	switch v := j.Needs.(type) {
	case nil:
		return nil
	case string:
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				t.Fatalf("job %q: needs entry %v is not a string", name, item)
			}
			out = append(out, s)
		}
		return out
	default:
		t.Fatalf("job %q: unexpected needs type %T", name, j.Needs)
		return nil
	}
}

func loadReleaseWorkflow(t *testing.T) workflowFile {
	t.Helper()
	raw, err := os.ReadFile(releaseWorkflowPath)
	if err != nil {
		t.Fatalf("read %s: %v", releaseWorkflowPath, err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse %s: %v", releaseWorkflowPath, err)
	}
	if len(wf.Jobs) == 0 {
		t.Fatalf("%s declares no jobs — the guard would pass vacuously", releaseWorkflowPath)
	}
	return wf
}

func TestBuildVerificationRunsForProtectedPushes(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/pr-checks.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	job, ok := wf.Jobs["build-verify"]
	if !ok || !strings.Contains(job.If, "github.event_name == 'push'") {
		t.Fatalf("required Build Verification does not run for protected pushes: %q", job.If)
	}
	inputs := map[string]bool{
		"DATAMITSU_PARSERS_VERSION": false,
		"GORELEASER_CURRENT_TAG":    false,
		"npm package version":       false,
	}
	for _, step := range job.Steps {
		for name := range inputs {
			if strings.Contains(step.Env[name], "github.run_number") {
				inputs[name] = true
			}
		}
		if strings.Contains(step.Run, "github.run_number") {
			inputs["npm package version"] = true
		}
	}
	for name, present := range inputs {
		if !present {
			t.Errorf("push build verification does not set a unique %s", name)
		}
	}
}

// TestReleaseJobsDownstreamOfAConditionalJobOptOutOfSkipPropagation pins the
// single rule that made "Publish to GitHub Releases" unreachable on every
// unstable dispatch: GitHub propagates a skipped job down the WHOLE dependency
// chain, and only a job whose own `if` says "continue anyway" — always() or
// !cancelled() — escapes it. Its `if` never even gets consulted otherwise.
//
// This workflow is structurally guaranteed to skip something on every single
// run: validate-stable and generate-unstable-version are mutually exclusive, so
// exactly one of them is always skipped, and build (which needs both) is
// therefore always downstream of a skip. Any job depending on a conditional job
// and lacking the preamble is dead code that reports itself as "skipped", which
// reads like a deliberate no-op rather than a bug.
func TestReleaseJobsDownstreamOfAConditionalJobOptOutOfSkipPropagation(t *testing.T) {
	wf := loadReleaseWorkflow(t)

	// A job with a condition is a job that can be skipped. Skip-ness is
	// transitive, but so is this property — a job needing always() has an `if`
	// itself — so checking direct parents covers the whole chain.
	conditional := make(map[string]bool, len(wf.Jobs))
	for name, job := range wf.Jobs {
		conditional[name] = strings.TrimSpace(job.If) != ""
	}

	names := make([]string, 0, len(wf.Jobs))
	for name := range wf.Jobs {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		job := wf.Jobs[name]
		for _, parent := range job.needsList(t, name) {
			if _, ok := wf.Jobs[parent]; !ok {
				t.Errorf("job %q needs %q, which is not a job in this workflow", name, parent)
				continue
			}
			if !conditional[parent] {
				continue
			}
			if strings.Contains(job.If, "always()") || strings.Contains(job.If, "!cancelled()") {
				continue
			}
			t.Errorf("job %q needs the conditional job %q but its `if` contains neither always() nor "+
				"!cancelled(), so GitHub skips it whenever %q is skipped — regardless of what its own "+
				"condition evaluates to. Add the `always() && !cancelled() && needs.<job>.result == 'success'` "+
				"preamble the other jobs use.\n  if: %s", name, parent, parent, job.If)
		}
	}
}

func TestReleaseTagTriggerExcludesGeneratedPrereleases(t *testing.T) {
	raw, err := os.ReadFile(releaseWorkflowPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `- "!auto-prerelease/**"`) {
		t.Error("release trigger must exclude generated prerelease tags")
	}
}

func TestWebsiteDeployAcceptsOnlyStableReleaseTags(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/deploy-website.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	var condition, stepRun string
	for _, candidate := range wf.Jobs["build"].Steps {
		if candidate.Name == "Validate stable release tag" {
			condition = candidate.If
			stepRun = candidate.Run
		}
	}
	if !strings.Contains(condition, "github.event_name == 'push'") || stepRun == "" {
		t.Fatal("tag validation does not run on release pushes")
	}
	for _, tc := range []struct {
		tag string
		ok  bool
	}{
		{"v1.2.3", true},
		{"v0.0.0", true},
		{"v1.2.3-rc.1", false},
		{"v01.2.3", false},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-c", stepRun)
			cmd.Env = append(os.Environ(), "RELEASE_TAG="+tc.tag)
			if _, err := cmd.CombinedOutput(); (err == nil) != tc.ok {
				t.Fatalf("stable tag validation accepted %q: %v", tc.tag, err)
			}
		})
	}
}

func TestPreflightRequiresProtectedPrereleaseTagRule(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/release-preflight.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	var condition, script string
	for _, step := range wf.Jobs["preflight"].Steps {
		if step.Name == "Verify generated prerelease tag protection" {
			condition = step.If
			script = step.Run
		}
	}
	if !strings.Contains(condition, "requires_source_tag == 'true'") || script == "" {
		t.Fatal("missing protected prerelease tag gate")
	}
	mock := `curl() {
	[[ "$1 $2 $3" == "--fail --silent --show-error" ]] || return 2
	case "$4" in
		"https://api.github.com/repos/datamitsu/datamitsu/rulesets?includes_parents=true&per_page=100") printf '%s\n' "$RULESET_LIST" ;;
		"https://api.github.com/repos/datamitsu/datamitsu/rulesets/14967921") printf '%s\n' "$RULESET_DETAIL" ;;
		"https://api.github.com/repos/datamitsu/datamitsu/rulesets/14967922") printf '%s\n' "$MUTATION_DETAIL" ;;
		*) return 2 ;;
	esac
}
`
	rulesetList := `[{"id":14967921,"enforcement":"active","target":"tag"},{"id":14967922,"enforcement":"active","target":"tag"},{"id":16787243,"enforcement":"active","target":"branch"}]`
	const tagPattern = "refs/tags/auto-prerelease/datamitsu/*"
	const scope = `"conditions":{"ref_name":{"exclude":[],"include":["` + tagPattern + `"]}}`
	const creation = `{"id":14967921,"enforcement":"active","target":"tag",` + scope + `,"rules":[{"type":"creation"}]}`
	const mutation = `{"id":14967922,"enforcement":"active","target":"tag",` + scope + `,"rules":[{"type":"update"},{"type":"deletion"},{"type":"non_fast_forward"}]}`
	const missing = "separate active creation and mutation rulesets"
	for _, tc := range []struct {
		name, detail, wantError string
	}{
		{"separate anonymous rulesets", mutation, ""},
		{"wrong ref scope", strings.ReplaceAll(mutation, tagPattern, "refs/tags/v*.*.*"), missing},
		{"parent wildcard misses generated tag depth", strings.ReplaceAll(mutation, tagPattern, "refs/tags/auto-prerelease/**"), missing},
		{"missing deletion protection", strings.ReplaceAll(mutation, `{"type":"deletion"},`, ""), missing},
		{"combined with creation", strings.ReplaceAll(mutation, `{"type":"update"}`, `{"type":"creation"},{"type":"update"}`), missing},
		{"excluded generated namespace", strings.ReplaceAll(mutation, `"exclude":[]`, `"exclude":["`+tagPattern+`"]`), missing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-o", "pipefail", "-c", mock+script)
			cmd.Env = append(os.Environ(), "GITHUB_REPOSITORY=datamitsu/datamitsu", "RULESET_LIST="+rulesetList, "RULESET_DETAIL="+creation, "MUTATION_DETAIL="+tc.detail)
			log, err := cmd.CombinedOutput()
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("valid tag protection was rejected: %v: %s", err, log)
				}
			} else if _, ok := errors.AsType[*exec.ExitError](err); !ok || !strings.Contains(string(log), tc.wantError) {
				t.Fatalf("expected %q, got %v: %s", tc.wantError, err, log)
			}
		})
	}
}

func TestReleaseRouting(t *testing.T) {
	wf := loadReleaseWorkflow(t)
	var script string
	for _, step := range wf.Jobs["determine-release-type"].Steps {
		if step.ID == "detect" {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("release routing step missing")
	}
	sha := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, event, ref, mode, protected, attempt, wantMode, wantVerify, wantIsUnstable, wantAutoUnstable, wantPrerelease string
	}{
		{"verify from protected source", "workflow_dispatch", "refs/heads/main", "verify", "true", "1", "verify", "true", "true", "false", "false"},
		{"verify from feature source", "workflow_dispatch", "refs/heads/feature", "verify", "false", "1", "verify", "true", "true", "false", "false"},
		{"prerelease from protected source", "workflow_dispatch", "refs/heads/main", "prerelease", "true", "1", "prerelease", "false", "true", "false", "true"},
		{"unstable from protected source", "workflow_dispatch", "refs/heads/main", "unstable", "true", "1", "unstable", "false", "true", "true", "false"},
		{"unstable from unprotected source", "workflow_dispatch", "refs/heads/main", "unstable", "false", "1", "unstable", "false", "true", "false", "false"},
		{"unstable rerun", "workflow_dispatch", "refs/heads/main", "unstable", "true", "2", "unstable", "false", "true", "false", "false"},
		{"unstable from feature source", "workflow_dispatch", "refs/heads/feature", "unstable", "true", "1", "unstable", "false", "true", "false", "false"},
		{"workflow-run is not a native release dispatch", "workflow_run", "refs/heads/main", "unstable", "true", "1", "", "", "", "", ""},
		{"stable tag", "push", "refs/tags/v1.2.3", "", "true", "1", "tag", "false", "false", "false", "false"},
		{"candidate tag", "push", "refs/tags/v1.2.3-rc.1", "", "true", "1", "tag", "false", "false", "false", "false"},
		{"invalid tag", "push", "refs/tags/v01.2.3", "", "true", "1", "", "", "", "", ""},
		{"unsupported mode", "workflow_dispatch", "refs/heads/main", "stable", "true", "1", "", "", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "output")
			cmd := exec.CommandContext(t.Context(), "bash", "-ec", script)
			cmd.Env = append(os.Environ(), "GITHUB_SHA="+sha, "GITHUB_OUTPUT="+output,
				"GITHUB_EVENT_NAME="+tc.event, "GITHUB_REF="+tc.ref,
				"RELEASE_MODE="+tc.mode, "GITHUB_REPOSITORY=datamitsu/datamitsu", "DEFAULT_BRANCH=main",
				"PROTECTED_REF="+tc.protected, "GITHUB_WORKFLOW_SHA="+sha, "GITHUB_RUN_ATTEMPT="+tc.attempt)
			log, err := cmd.CombinedOutput()
			if tc.wantMode == "" {
				if _, ok := errors.AsType[*exec.ExitError](err); !ok {
					t.Fatalf("expected release rejection, got %v: %s", err, log)
				}
				return
			}
			if err != nil {
				t.Fatalf("release routing failed: %v: %s", err, log)
			}
			got, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			fields := string(got)
			for _, want := range []string{"checkout_ref=" + sha + "\n", "mode=" + tc.wantMode + "\n", "is_unstable=" + tc.wantIsUnstable + "\n"} {
				if !strings.Contains(fields, want) {
					t.Errorf("routing output %q does not contain %q", fields, want)
				}
			}
			verifyEnabled := strings.Contains(fields, "verify=true\n")
			if verifyEnabled != (tc.wantVerify == "true") {
				t.Errorf("verification routing = %v, want %s; output: %q", verifyEnabled, tc.wantVerify, fields)
			}
			for key, want := range map[string]string{"auto_unstable": tc.wantAutoUnstable, "auto_prerelease": tc.wantPrerelease} {
				present := strings.Contains(fields, key+"=true\n")
				if present != (want == "true") {
					t.Errorf("%s handoff = %v, want %s; output: %q", key, present, want, fields)
				}
			}
		})
	}
}

func TestUnstableVersionIdentityUsesRunTimestampAndAttempt(t *testing.T) {
	job := loadReleaseWorkflow(t).Jobs["generate-unstable-version"]
	var script string
	for _, step := range job.Steps {
		if step.ID == "version" {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("unstable version generation step missing")
	}
	for _, tc := range []struct{ mode, kind string }{{"verify", "preview"}, {"prerelease", "preview"}, {"unstable", "unstable"}} {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.CommandContext(t.Context(), "bash", "-ec", script)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "MODE="+tc.mode, "GITHUB_RUN_ID=12345", "GITHUB_RUN_ATTEMPT=7", "GITHUB_OUTPUT="+filepath.Join(dir, "output"))
			// The production step reads the checked-out commit. A temporary repository
			// makes its source-derived identity deterministic without pinning the clock.
			for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=workflow-test", "-c", "user.email=workflow@example.invalid", "commit", "--allow-empty", "-qm", "source"}} {
				git := exec.CommandContext(t.Context(), "git", args...)
				git.Dir = dir
				if output, err := git.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v: %s", args, err, output)
				}
			}
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("version generation failed: %v: %s", err, output)
			}
			values, err := os.ReadFile(filepath.Join(dir, "output"))
			if err != nil {
				t.Fatal(err)
			}
			version := regexp.MustCompile(`(?m)^version=(0\.0\.0-` + tc.kind + `\.[0-9]{12}\.12345\.7)$`).FindStringSubmatch(string(values))
			if len(version) != 2 {
				t.Fatalf("generated version lacks timestamp/run/attempt identity: %s", values)
			}
			tag := regexp.MustCompile(`(?m)^tag_name=(` + tc.kind + `-[0-9]{12}-12345-7)$`).FindStringSubmatch(string(values))
			if len(tag) != 2 {
				t.Fatalf("generated tag lacks timestamp/run/attempt identity: %s", values)
			}
		})
	}
}

var (
	actionExpression = regexp.MustCompile(`(?s)\$\{\{((?:'(?:[^']|'')*'|[^'}]|}[^}])*)\}\}`)
	actionString     = regexp.MustCompile(`'(?:[^']|'')*'`)
	secretContext    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_.\s-])\s*secrets(?:$|[^a-z0-9_-])`)
)

func referencesReleaseSecrets(t *testing.T, fields map[string]any, job bool) bool {
	t.Helper()
	lookup := func(mapping map[string]any, name string) (any, bool) {
		for key, value := range mapping {
			if strings.EqualFold(key, name) {
				return value, true
			}
		}
		return nil, false
	}
	if _, forwards := lookup(fields, "secrets"); job && forwards {
		return true
	}
	hasCredentials := func(value any) bool {
		container, _ := value.(map[string]any)
		_, exists := lookup(container, "credentials")
		return exists
	}
	if container, _ := lookup(fields, "container"); job && hasCredentials(container) {
		return true
	}
	servicesValue, _ := lookup(fields, "services")
	services, _ := servicesValue.(map[string]any)
	for _, service := range services {
		if job && hasCredentials(service) {
			return true
		}
	}
	return hasSecretExpression(fields)
}

func hasSecretExpression(value any) bool {
	switch value := value.(type) {
	case string:
		for _, match := range actionExpression.FindAllStringSubmatch(value, -1) {
			if secretContext.MatchString(actionString.ReplaceAllString(match[1], "")) {
				return true
			}
		}
	case map[string]any:
		for key, child := range value {
			if hasSecretExpression(key) || hasSecretExpression(child) {
				return true
			}
		}
	case []any:
		if slices.ContainsFunc(value, hasSecretExpression) {
			return true
		}
	}
	return false
}

func TestDetectReleaseRegistryCredentials(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"service credentials", "services:\n  registry:\n    credentials:\n      password: ${{ secrets['REGISTRY_TOKEN'] }}\n", true},
		{"reusable forwarding", "secrets: inherit\n", true},
		{"literal container credentials", "container:\n  credentials:\n    password: fixture\n", true},
		{"mixed-case container credentials", "Container:\n  Credentials:\n    password: fixture\n", true},
		{"quoted brace before secret", `run: "${{ format('}', secrets.REGISTRY_TOKEN) }}"`, true},
		{"YAML single quoted expression", `run: '${{ format(''}}: '', secrets.REGISTRY_TOKEN) }}'`, true},
		{"quoted expression text", `run: "${{ 'No release secrets required' }}"`, false},
		{"plain diagnostic", "steps:\n  - run: echo 'No release secrets required'\n", false},
		{"variable property", `run: "${{ vars.RELEASE-SECRETS }} ${{ vars.secrets }}"`, false},
		{"expression in env key", "steps:\n  - env:\n      '${{ secrets.REGISTRY_TOKEN }}': fixture\n", true},
		{"literal env key", "steps:\n  - env:\n      secrets: fixture\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var job map[string]any
			if err := yaml.Unmarshal([]byte(tc.body), &job); err != nil {
				t.Fatal(err)
			}
			if got := referencesReleaseSecrets(t, job, true); got != tc.want {
				t.Errorf("credential detection = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDetectAliasedReleaseRegistryCredentials(t *testing.T) {
	const fixture = `jobs:
  held:
    if: ${{ false }}
    container: &registry
      credentials:
        password: fixture
  build:
    services:
      registry: *registry
`
	var workflow struct {
		Jobs map[string]map[string]any `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(fixture), &workflow); err != nil {
		t.Fatal(err)
	}
	if !referencesReleaseSecrets(t, workflow.Jobs["build"], true) {
		t.Fatal("runnable job accepted registry credentials from a held job's alias")
	}
}

func TestReleasePreparationCannotPublish(t *testing.T) {
	wf := loadReleaseWorkflow(t)
	if len(wf.Permissions) != 1 || wf.Permissions["contents"] != "read" {
		t.Fatalf("release workflow must declare an explicit read-only default, got %v", wf.Permissions)
	}
	for resource, level := range wf.Permissions {
		if level != "read" && level != "none" {
			t.Errorf("release workflow default must not have %s: %s", resource, level)
		}
	}
	raw, err := os.ReadFile(releaseWorkflowPath)
	if err != nil {
		t.Fatal(err)
	}
	var complete struct {
		Jobs map[string]map[string]any `yaml:"jobs"`
		Env  map[string]any            `yaml:"env"`
	}
	if err := yaml.Unmarshal(raw, &complete); err != nil {
		t.Fatal(err)
	}
	checkSecrets := func(scope string, fields map[string]any) {
		t.Helper()
		if referencesReleaseSecrets(t, fields, scope != "workflow environment") {
			t.Errorf("%s must not reference or forward repository secrets", scope)
		}
	}
	checkSecrets("workflow environment", complete.Env)
	for _, name := range []string{"build", "verify"} {
		job := wf.Jobs[name]
		if !maps.Equal(job.Permissions, map[string]string{"actions": "read", "contents": "read"}) {
			t.Errorf("%s must have only read-only Actions and contents permissions, got %v", name, job.Permissions)
		}
		found := false
		for _, step := range job.Steps {
			if strings.HasPrefix(step.Uses, "goreleaser/goreleaser-action@") {
				found = true
				if !strings.Contains(step.With["args"], "}} --skip=sign,publish --clean") {
					t.Errorf("%s must disable GoReleaser signing and publication for both tag and manual builds", name)
				}
			}
		}
		if !found {
			t.Errorf("%s is missing GoReleaser preparation", name)
		}
	}
	for name, job := range wf.Jobs {
		switch name {
		case "build", "verify", "determine-release-type", "generate-unstable-version", "validate-stable":
			checkSecrets(name, complete.Jobs[name])
			permissions := job.Permissions
			if permissions == nil {
				permissions = wf.Permissions
			}
			want := map[string]string{"contents": "read"}
			if name == "build" || name == "verify" {
				want["actions"] = "read"
			}
			if !maps.Equal(permissions, want) {
				t.Errorf("%s permissions = %v, want %v", name, permissions, want)
			}
			continue
		case "verify-release-build-attestation-policy":
			checkSecrets(name, complete.Jobs[name])
			if !maps.Equal(job.Permissions, map[string]string{"actions": "read", "contents": "read"}) {
				t.Errorf("attestation policy validation must have read-only permissions, got %v", job.Permissions)
			}
			if _, ok := complete.Jobs[name]["environment"]; ok {
				t.Errorf("policy check must not reference and auto-create the protected environment")
			}
			continue
		case "report-preparation-failure":
			checkSecrets(name, complete.Jobs[name])
			if len(job.Permissions) != 0 {
				t.Errorf("preparation failure reporting must have no token permissions, got %v", job.Permissions)
			}
			var run string
			var runSb423 strings.Builder
			for _, step := range job.Steps {
				runSb423.WriteString(step.Run)
			}
			run += runSb423.String()
			for _, field := range []string{"Actual outcome", "What to install", "Next safe action"} {
				if !strings.Contains(run, field) {
					t.Errorf("preparation failure summary omits %q information", field)
				}
			}
			continue
		}
		checkSecrets(name, complete.Jobs[name])
		want := map[string]string{"actions": "read", "contents": "read", "id-token": "write", "attestations": "write"}
		if !maps.Equal(job.Permissions, want) || complete.Jobs[name]["environment"] != "release-build-attestation" {
			t.Errorf("%s must have isolated signing permissions and environment", name)
		}
		for _, guard := range []string{"github.event_name == 'push'", "github.ref_type == 'tag'", "github.ref_protected", "vars.RELEASE_BUILD_ATTESTATION_ENABLED == 'true'", "needs.build.result == 'success'", "needs.validate-stable.result == 'success'"} {
			if !strings.Contains(job.If, "&& "+guard) {
				t.Errorf("%s tagged attestation is missing %q", name, guard)
			}
		}
	}
}

func TestReleaseBuildAttestationPolicyFailsClosed(t *testing.T) {
	wf := loadReleaseWorkflow(t)
	job := wf.Jobs["verify-release-build-attestation-policy"]
	var script strings.Builder
	for _, step := range job.Steps {
		script.WriteString(step.Run)
	}
	scriptText := script.String()
	const mock = `gh() {
	[[ "$#" == 2 && "$1" == api ]] || return 2
	case "$2" in
	  */environments/release-build-attestation)
	    [[ "$ENV_OK" == true ]] || return 1
	    printf '%s\n' "$ENV_RESPONSE"
	    ;;
	  */environments/release-build-attestation/deployment-branch-policies)
	    [[ "$POLICY_OK" == true ]] || return 1
	    printf '%s\n' "$POLICY_RESPONSE"
	    ;;
	  *) return 2 ;;
	esac
}
`
	validEnv := `{"name":"release-build-attestation","protection_rules":[{"type":"required_reviewers","reviewers":[{"type":"User","reviewer":{"id":7}}]}]}`
	validPolicy := `{"total_count":1,"branch_policies":[{"type":"tag","name":"v*"}]}`
	for _, tc := range []struct {
		name, environment, policy string
		wantError                 string
	}{
		{name: "review and tag scope present", environment: validEnv, policy: validPolicy, wantError: ""},
		{name: "missing environment", environment: "", policy: validPolicy, wantError: "missing or unreadable"},
		{name: "missing reviewer", environment: `{"name":"release-build-attestation","protection_rules":[]}`, policy: validPolicy, wantError: "at least one valid required reviewer"},
		{name: "branch-only scope", environment: validEnv, policy: `{"total_count":1,"branch_policies":[{"type":"branch","name":"main"}]}`, wantError: "scoped to the v* release-tag pattern"},
		{name: "wrong tag scope", environment: validEnv, policy: `{"total_count":1,"branch_policies":[{"type":"tag","name":"*"}]}`, wantError: "scoped to the v* release-tag pattern"},
		{name: "unreadable policy", environment: validEnv, policy: "", wantError: "Cannot read release-build-attestation deployment policy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-o", "pipefail", "-c", mock+scriptText)
			cmd.Env = append(os.Environ(), "GITHUB_REPOSITORY=datamitsu/datamitsu",
				"GH_TOKEN=fake", "ENV_OK="+strconv.FormatBool(tc.environment != ""),
				"POLICY_OK="+strconv.FormatBool(tc.policy != ""),
				"ENV_RESPONSE="+tc.environment, "POLICY_RESPONSE="+tc.policy)
			output, err := cmd.CombinedOutput()
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("valid policy rejected: %v: %s", err, output)
				}
				return
			}
			if err == nil || !strings.Contains(string(output), tc.wantError) {
				t.Fatalf("expected %q failure, got %v: %s", tc.wantError, err, output)
			}
		})
	}
}

func TestReleasePreflightRequiresProtectedCI(t *testing.T) {
	raw, err := os.ReadFile(preflightWorkflowPath)
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	var script, condition string
	for _, step := range wf.Jobs["preflight"].Steps {
		if step.Name == "Verify required CI checks for the product commit" {
			script = step.Run
			condition = step.If
		}
	}
	if script == "" {
		t.Fatal("missing protected-source CI check")
	}
	if !strings.Contains(condition, "mode == 'tag'") || !strings.Contains(condition, "mode == 'prerelease'") {
		t.Fatalf("only tagged and prerelease routes require protected-branch CI: %q", condition)
	}
	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const run = `[{"workflow_runs":[{"id":42,"run_attempt":2,"check_suite_id":73,"event":"push","path":".github/workflows/pr-checks.yml","head_branch":"main","head_sha":"` + sha + `","status":"completed","conclusion":"success","repository":{"full_name":"datamitsu/datamitsu"},"head_repository":{"full_name":"datamitsu/datamitsu"}}]}]`
	job := func(name, id, conclusion string) string {
		return `{"name":"` + name + `","run_id":42,"run_attempt":2,"head_sha":"` + sha + `","status":"completed","conclusion":"` + conclusion + `","check_run_url":"https://api.github.com/repos/datamitsu/datamitsu/check-runs/` + id + `"}`
	}
	check := func(name, id string) string {
		return `{"name":"` + name + `","id":` + id + `,"app":{"id":15368},"head_sha":"` + sha + `","status":"completed","conclusion":"success"}`
	}
	const failed = "Required CI checks are missing"
	jobRows := job("Lint", "1", "success") + `,` + job("Test", "2", "success") + `,` + job("Build Verification", "3", "success")
	checkRows := check("Lint", "1") + `,` + check("Test", "2") + `,` + check("Build Verification", "3")
	mock := `gh() {
	case "$*" in
	  *actions/workflows/pr-checks.yml/runs?event=push*) printf '%s\n' "$CI_RUN" ;;
	  *actions/runs/42/attempts/2/jobs*) printf '%s\n' "$CI_JOBS" ;;
	  *check-suites/73/check-runs*) printf '%s\n' "$CI_CHECKS" ;;
	  *) return 2 ;;
	esac
}
`
	for _, tc := range []struct {
		name, run, jobs, checks, wantError string
	}{
		{"canonical push checks succeeded", run, jobRows, checkRows, ""},
		{"PR suite is not push evidence", strings.ReplaceAll(run, `"event":"push"`, `"event":"pull_request"`), jobRows, checkRows, "Missing or ambiguous release CI push run"},
		{"required job missing", run, job("Lint", "1", "success"), checkRows, failed},
		{"wrong GitHub App", run, jobRows, strings.ReplaceAll(checkRows, "15368", "7"), failed},
		{"conflicting results in one attempt", run, jobRows + `,` + job("Lint", "4", "failure"), checkRows, failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-o", "pipefail", "-c", mock+script)
			cmd.Env = append(os.Environ(), "GITHUB_REPOSITORY=datamitsu/datamitsu", "DEFAULT_BRANCH=main", "PREPARATION_SHA="+sha,
				"CI_RUN="+tc.run, `CI_JOBS=[{"jobs":[`+tc.jobs+`]}]`, `CI_CHECKS=[{"check_runs":[`+tc.checks+`]}]`)
			log, err := cmd.CombinedOutput()
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("valid required CI was rejected: %v: %s", err, log)
				}
				return
			}
			if _, ok := errors.AsType[*exec.ExitError](err); !ok || !strings.Contains(string(log), tc.wantError) {
				t.Fatalf("expected %q, got %v: %s", tc.wantError, err, log)
			}
		})
	}
}

func TestPrereleaseSourceTagCreationIsIdempotentAndFailsClosed(t *testing.T) {
	raw, err := os.ReadFile(preflightWorkflowPath)
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	job := wf.Jobs["create-prerelease-tag"]
	if !strings.Contains(job.If, "outputs.requires_source_tag == 'true'") {
		t.Fatalf("source tag job must be limited to prerelease: %q", job.If)
	}
	if !maps.Equal(job.Permissions, map[string]string{"contents": "write"}) {
		t.Fatalf("source tag job permissions = %v, want only contents: write", job.Permissions)
	}
	var script string
	for _, step := range job.Steps {
		script = step.Run
	}
	if script == "" {
		t.Fatal("missing source tag creation step")
	}
	const version = "0.0.0-preview.202611291234.123.1"
	const sourceTag = "auto-prerelease/datamitsu/" + version
	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const mock = `gh() {
	case "$*" in
	  *matching-refs*) printf '%s\n' "$REF_PAGES" ;;
	  *git/refs*) printf 'write\n' >> "$WRITE_LOG" ;;
	  *) return 2 ;;
	esac
}
`
	for _, tc := range []struct {
		name, refs, tag string
		write           bool
	}{
		{"absent tag is created", `[]`, sourceTag, true},
		{"matching tag is retained", `[[{"ref":"refs/tags/` + sourceTag + `","object":{"type":"commit","sha":"` + sha + `"}}]]`, sourceTag, false},
		{"moved tag is rejected", `[[{"ref":"refs/tags/` + sourceTag + `","object":{"type":"commit","sha":"` + strings.Repeat("b", 40) + `"}}]]`, sourceTag, false},
		{"duplicate tag is rejected", `[[{"ref":"refs/tags/` + sourceTag + `","object":{"type":"commit","sha":"` + sha + `"}},{"ref":"refs/tags/` + sourceTag + `","object":{"type":"commit","sha":"` + sha + `"}}]]`, sourceTag, false},
		{"wrong version tag is rejected", `[]`, sourceTag + ".2", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeLog := filepath.Join(t.TempDir(), "writes")
			summary := filepath.Join(t.TempDir(), "summary")
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-o", "pipefail", "-c", mock+script)
			cmd.Env = append(os.Environ(), "GITHUB_REPOSITORY=datamitsu/datamitsu", "VERSION="+version,
				"SOURCE_TAG="+tc.tag, "PREPARATION_SHA="+sha, "REF_PAGES="+tc.refs, "WRITE_LOG="+writeLog,
				"GITHUB_STEP_SUMMARY="+summary)
			log, err := cmd.CombinedOutput()
			if strings.Contains(tc.name, "rejected") {
				if err == nil {
					t.Fatalf("invalid source tag state was accepted: %s", log)
				}
			} else if err != nil {
				t.Fatalf("source tag handoff failed: %v: %s", err, log)
			}
			got, readErr := os.ReadFile(writeLog)
			if tc.write {
				if readErr != nil || string(got) != "write\n" {
					t.Fatalf("tag creation writes = %q, %v", got, readErr)
				}
			} else if readErr == nil && len(got) != 0 {
				t.Fatalf("unexpected source tag mutation: %q", got)
			}
		})
	}
}

func TestReleasePreflightVerifyScriptParses(t *testing.T) {
	wfRaw, err := os.ReadFile(preflightWorkflowPath)
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(wfRaw, &wf); err != nil {
		t.Fatal(err)
	}
	var script string
	for _, step := range wf.Jobs["preflight"].Steps {
		if step.ID == "verify" {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("missing preflight verification script")
	}
	cmd := exec.CommandContext(t.Context(), "bash", "-n", "-c", script)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("preflight verification script does not parse: %v: %s", err, output)
	}
}

func TestReleasePreflightRequiresEnvironmentReviewers(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/release-preflight.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	var script string
	for _, step := range wf.Jobs["preflight"].Steps {
		if step.ID == "approvals" {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("missing publication approval step")
	}
	if strings.Contains(script, "release-publication") {
		t.Fatal("publication preflight must not require the former shared release-publication environment")
	}
	for _, destination := range []string{"pypi", "rubygems", "setup-action", "open-vsx", "vscode-marketplace", "homebrew", "scoop", "winget"} {
		if !strings.Contains(script, destination) {
			t.Errorf("publication preflight does not protect destination environment %q", destination)
		}
	}
	const mock = `gh() {
	[[ "$#" == 2 && "$1" == api && "$2" == repos/datamitsu/datamitsu/environments/* ]] || return 2
	if [[ "$2" == */npm-release/deployment-branch-policies ]]; then
		if [[ "$BLOCKED_ENVIRONMENT" == npm-release ]]; then
			[[ -n "$ENVIRONMENT_RESPONSE" ]] || return 1
			printf '%s\n' "$ENVIRONMENT_RESPONSE"
		else
			printf '%s\n' '{"total_count":1,"branch_policies":[{"type":"branch","name":"main"}]}'
		fi
		return
	fi
	local name=${2##*/}
	if [[ "$name" == "$BLOCKED_ENVIRONMENT" ]]; then
		if [[ -z "$ENVIRONMENT_RESPONSE" ]]; then return 1; fi
		printf '%s\n' "$ENVIRONMENT_RESPONSE"
	else
		printf '{"name":"%s","protection_rules":[{"type":"required_reviewers","reviewers":[{"type":"User","reviewer":{"id":1}}]}]}\n' "$name"
	fi
}
`
	for _, tc := range []struct{ name, mode, version, pypi, blocked, response, attempt string }{
		{"destination environments present", "unstable", "0.0.0-unstable.1.1", "false", "", "", "1"},
		{"rerun with protected destination environment", "unstable", "0.0.0-unstable.1.1", "false", "", "", "2"},
		{"missing npm environment", "unstable", "0.0.0-unstable.1.1", "false", "npm-release", "", "1"},
		{"npm environment includes other refs", "unstable", "0.0.0-unstable.1.1", "false", "npm-release", `{"total_count":2,"branch_policies":[{"type":"branch","name":"main"},{"type":"tag","name":"main"}]}`, "1"},
		{"missing selected PyPI environment", "tag", "1.2.0-rc.1", "true", "pypi", "", "1"},
		{"destination without reviewer protection", "tag", "1.2.0-rc.1", "true", "pypi", `{"name":"pypi","protection_rules":[{"type":"branch_policy"}]}`, "1"},
		{"destination with empty reviewers", "tag", "1.2.0-rc.1", "true", "pypi", `{"name":"pypi","protection_rules":[{"type":"required_reviewers","reviewers":[]}]}`, "1"},
		{"missing stable-only environment", "tag", "1.2.0", "false", "winget", "", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "outputs")
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-o", "pipefail", "-c", mock+script)
			cmd.Env = append(os.Environ(), "GITHUB_REPOSITORY=datamitsu/datamitsu", "MODE="+tc.mode,
				"VERSION="+tc.version, "PUBLISH_PYPI="+tc.pypi, "PUBLISH_RUBYGEMS=false",
				"GITHUB_RUN_ATTEMPT="+tc.attempt, "BLOCKED_ENVIRONMENT="+tc.blocked,
				"ENVIRONMENT_RESPONSE="+tc.response, "GITHUB_OUTPUT="+output)
			log, err := cmd.CombinedOutput()
			blocked := tc.attempt == "2" || tc.blocked != ""
			if blocked {
				if _, ok := errors.AsType[*exec.ExitError](err); !ok {
					t.Fatalf("expected a blocked release, got %v: %s", err, log)
				}
				if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("blocked release must not emit readiness: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("protected release did not become ready: %v: %s", err, log)
			}
			got, err := os.ReadFile(output)
			if err != nil || string(got) != "publication_attempt=1\n" {
				t.Fatalf("publication readiness = %q, %v", got, err)
			}
		})
	}
}

func TestReleasePublicationSummaryDistinguishesWithheldPromotion(t *testing.T) {
	raw, err := os.ReadFile(preflightWorkflowPath)
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	const mock = `gh() {
	  [[ "$*" == 'api --paginate --slurp repos/datamitsu/datamitsu/actions/runs/42/attempts/1/jobs?per_page=100' ]] || return 2
	  printf '%s\n' "$MATRIX_JOBS"
	}
`
	for _, tc := range []struct {
		name, version, pypi, rubygems, failure string
		withheld                               bool
	}{
		{"stable with only RubyGems selected", "1.2.3", "false", "true", "", true},
		{"RC with only PyPI selected", "1.2.3-rc.1", "true", "false", "", true},
		{"selected publication failed", "1.2.3-rc.1", "true", "false", "publish-tagged-pypi: failure", true},
		{"expected promotion unexpectedly skipped", "1.2.3-rc.1", "true", "true", "promote-npm: skipped", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results := make(map[string]map[string]string)
			for _, name := range []string{"preflight", "verify-parser", "publisher-inputs", "finalize-parser", "finalize-github-assets", "publish-github", "publish-setup-action", "publish-tagged-pypi", "publish-tagged-rubygems", "promote-npm", "promote-stable", "promote-nonstable"} {
				results[name] = map[string]string{"result": "success"}
			}
			for name, enabled := range map[string]string{"publish-tagged-pypi": tc.pypi, "publish-tagged-rubygems": tc.rubygems} {
				if enabled == "false" {
					results[name]["result"] = "skipped"
				}
			}
			for _, name := range []string{"promote-npm", "promote-stable", "promote-nonstable"} {
				results[name]["result"] = "skipped"
			}
			if job, status, ok := strings.Cut(tc.failure, ": "); ok {
				results[job]["result"] = status
			}
			legs := []string{"publish-images (ghcr)", "publish-images (dockerhub)"}
			if !strings.Contains(tc.version, "-rc.") {
				legs = append(legs, "publish-editor-extension (open-vsx)", "publish-editor-extension (marketplace)",
					"publish-install-manifests (homebrew)", "publish-install-manifests (scoop)", "publish-install-manifests (winget)")
			}
			jobs := make([]map[string]any, 0, len(legs))
			for _, leg := range legs {
				jobs = append(jobs, map[string]any{"name": leg, "run_id": 42, "run_attempt": 1, "conclusion": "success"})
			}
			resultsJSON, err := json.Marshal(results)
			if err != nil {
				t.Fatal(err)
			}
			matrixJSON, err := json.Marshal([]map[string]any{{"jobs": jobs}})
			if err != nil {
				t.Fatal(err)
			}
			summaryPath := filepath.Join(t.TempDir(), "summary")
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-o", "pipefail", "-c", mock+wf.Jobs["report-publication"].Steps[0].Run)
			cmd.Env = append(os.Environ(), "MODE=tag", "VERSION="+tc.version, "TAG=v"+tc.version, "GIT_SOURCE_TAG=v"+tc.version,
				"REQUIRES_SOURCE_TAG=false", "GITHUB_RELEASE=true", "REUSE_PARSER=false", "OCI_ALIAS_POLICY=ordered-v2",
				"PYPI="+tc.pypi, "RUBYGEMS="+tc.rubygems, "RESULTS="+string(resultsJSON), "MATRIX_JOBS="+string(matrixJSON),
				"GITHUB_REPOSITORY=datamitsu/datamitsu", "GITHUB_RUN_ID=42", "GITHUB_RUN_ATTEMPT=1", "GITHUB_STEP_SUMMARY="+summaryPath)
			log, runErr := cmd.CombinedOutput()
			if (runErr != nil) != (tc.failure != "") {
				t.Fatalf("publication summary returned %v: %s", runErr, log)
			}
			content, err := os.ReadFile(summaryPath)
			if err != nil {
				t.Fatal(err)
			}
			summary := string(content)
			if strings.Contains(summary, "**Promotion withheld:** Reconcile PyPI and RubyGems.") != tc.withheld {
				t.Errorf("wrong promotion outcome:\n%s", summary)
			}
			if tc.failure == "" {
				if strings.Contains(summary, "Required jobs without verified success") || !strings.Contains(summary, "@datamitsu/datamitsu@"+tc.version) {
					t.Errorf("selected deliveries not reported as successful:\n%s", summary)
				}
			} else if !strings.Contains(summary, "Required jobs without verified success:\n\n- "+tc.failure+"\n") {
				t.Errorf("missing failure %q:\n%s", tc.failure, summary)
			}
		})
	}
}

func TestReleasePreflightPublicationBoundary(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/release-preflight.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	var complete struct {
		Jobs map[string]map[string]any `yaml:"jobs"`
		Env  map[string]any            `yaml:"env"`
	}
	if err := yaml.Unmarshal(raw, &complete); err != nil {
		t.Fatal(err)
	}
	if referencesReleaseSecrets(t, complete.Env, false) {
		t.Error("preflight workflow environment must not reference secrets")
	}
	if strings.Contains(string(raw), "release-publication") {
		t.Error("preflight and publisher jobs must not use the former shared release-publication environment")
	}
	const ready = "needs.preflight.outputs.publication_attempt == github.run_attempt"
	const stable = "needs.preflight.outputs.mode == 'tag' && !contains(needs.preflight.outputs.version, '-rc.')"
	guards := map[string][]string{
		"preflight":                 nil,
		"create-prerelease-tag":     {"preflight"},
		"verify-parser":             {"finalize-parser", "preflight"},
		"finalize-parser":           {"create-prerelease-tag", "preflight"},
		"publish-images":            {"create-prerelease-tag", "preflight"},
		"finalize-github-assets":    {"create-prerelease-tag", "preflight"},
		"publish-github":            {"create-prerelease-tag", "finalize-github-assets", "preflight", "verify-parser"},
		"publisher-inputs":          {"preflight", "publish-github", "publish-images", "verify-parser"},
		"publish-tagged-pypi":       {"preflight"},
		"publish-tagged-rubygems":   {"preflight"},
		"publish-setup-action":      {"preflight", "publish-github"},
		"publish-editor-extension":  {"preflight", "publish-github"},
		"publish-install-manifests": {"preflight", "publish-github"},
		"promote-stable":            {"finalize-github-assets", "preflight", "publish-editor-extension", "publish-github", "publish-images", "publish-install-manifests", "publish-setup-action", "publish-tagged-pypi", "publish-tagged-rubygems", "publisher-inputs", "verify-parser"},
		"promote-nonstable":         {"preflight", "publisher-inputs", "verify-parser", "publish-images", "publish-tagged-pypi", "publish-tagged-rubygems"},
		"promote-npm":               {"preflight", "publisher-inputs", "publish-tagged-pypi", "publish-tagged-rubygems", "publish-setup-action", "publish-editor-extension", "publish-install-manifests"},
		"report-publication":        {"create-prerelease-tag", "preflight", "finalize-parser", "publish-images", "finalize-github-assets", "verify-parser", "publish-github", "publisher-inputs", "publish-tagged-pypi", "publish-tagged-rubygems", "publish-setup-action", "publish-editor-extension", "publish-install-manifests", "promote-stable", "promote-nonstable", "promote-npm"},
	}
	var preflightScript, branchScript string
	for _, step := range wf.Jobs["preflight"].Steps {
		if step.ID == "verify" {
			preflightScript = step.Run
		}
		if step.Name == "Require the default branch" {
			branchScript = step.Run
		}
	}
	for _, contract := range []string{"workflow_run", "handoff_mode", "COMPLETED_ATTEMPT", "head_branch", "DEFAULT_BRANCH", "automatic_mode"} {
		if !strings.Contains(preflightScript, contract) {
			t.Errorf("preflight handoff does not enforce %q", contract)
		}
	}
	for _, contract := range []string{"refs/heads/$DEFAULT_BRANCH", "GITHUB_REPOSITORY"} {
		if !strings.Contains(branchScript+preflightScript, contract) {
			t.Errorf("preflight does not require canonical protected default-branch source: missing %q", contract)
		}
	}
	for _, contract := range []string{"datamitsu/datamitsu", "PROTECTED_REF", `"$PROTECTED_REF" == true`, `"$GITHUB_WORKFLOW_SHA" == "$GITHUB_SHA"`, `"$GITHUB_REPOSITORY" == datamitsu/datamitsu`, `"$GITHUB_REF" == "refs/heads/$DEFAULT_BRANCH"`} {
		if !strings.Contains(branchScript+preflightScript, contract) {
			t.Errorf("preflight source check is missing %q", contract)
		}
	}
	for name := range wf.Jobs {
		if _, known := guards[name]; !known {
			t.Errorf("unexpected preflight job %q", name)
		}
	}
	for name, guard := range guards {
		job, exists := wf.Jobs[name]
		if !exists {
			t.Errorf("missing preflight job %q", name)
			continue
		}
		condition := strings.TrimSpace(job.If)
		condition = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(condition, "${{"), "}}"))
		if name != "preflight" && name != "verify-parser" && name != "report-publication" {
			if !strings.Contains(condition, ready) {
				t.Errorf("%s can bypass preflight publication authorization: %q", name, condition)
			}
			destinationEnvironment := name == "publisher-inputs" || name == "promote-npm" || name == "publish-tagged-pypi" || name == "publish-tagged-rubygems" || name == "publish-setup-action" || name == "publish-editor-extension" || name == "publish-install-manifests"
			if (complete.Jobs[name]["environment"] != nil) != destinationEnvironment {
				t.Errorf("%s: unexpected destination environment policy", name)
			}
		}
		if name == "report-publication" {
			if !strings.Contains(condition, "always()") || !strings.Contains(condition, "!cancelled()") {
				t.Errorf("publication summary must run after success or failure, unless cancelled: %q", condition)
			}
		}
		if name == "promote-stable" || name == "promote-nonstable" || name == "promote-npm" {
			for _, dependency := range job.needsList(t, name) {
				if dependency == "preflight" {
					continue
				}
				if !strings.Contains(condition, "needs."+dependency+".result == 'success'") &&
					!strings.Contains(condition, "needs."+dependency+".result == 'skipped'") {
					t.Errorf("%s alias promotion does not gate on %s outcome", name, dependency)
				}
			}
		}
		if name == "promote-stable" && !strings.Contains(condition, stable) {
			t.Errorf("stable alias promotion must exclude RC and nonstable builds: %q", condition)
		}
		if name == "promote-nonstable" {
			strategy, _ := complete.Jobs[name]["strategy"].(map[string]any)
			matrix, _ := strategy["matrix"].(map[string]any)
			channels, _ := matrix["channel"].(string)
			if !strings.Contains(channels, `"parser"`) || !strings.Contains(channels, `"ghcr"`) || !strings.Contains(channels, `"dockerhub"`) {
				t.Errorf("nonstable promotion matrix omits a required registry channel: %q", channels)
			}
			if !strings.Contains(channels, "needs.preflight.outputs.mode == 'tag'") {
				t.Errorf("Docker Hub must only be an eligible nonstable alias for tagged RC publication: %q", channels)
			}
			if !strings.Contains(condition, "needs.preflight.outputs.mode == 'unstable'") ||
				!strings.Contains(condition, "startsWith(needs.preflight.outputs.release_tag, 'preview-')") {
				t.Errorf("nonstable alias promotion lacks preview/unstable routing: %q", condition)
			}
		}
		sort.Strings(guard)
		needs := job.needsList(t, name)
		sort.Strings(needs)
		if !slices.Equal(needs, guard) {
			t.Errorf("%s dependencies = %v, want %v", name, needs, guard)
		}
		if name == "preflight" || name == "verify-parser" {
			if referencesReleaseSecrets(t, complete.Jobs[name], true) {
				t.Errorf("%s must not receive registry credentials or repository secrets", name)
			}
			permissions := job.Permissions
			if permissions == nil {
				permissions = wf.Permissions
			}
			want := map[string]string{"actions": "read", "attestations": "read", "contents": "read"}
			if name == "preflight" {
				want["checks"] = "read"
			}
			if !maps.Equal(permissions, want) {
				t.Errorf("%s permissions = %v, want %v", name, permissions, want)
			}
		}
	}
}
