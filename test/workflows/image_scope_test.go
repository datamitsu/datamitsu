package workflows_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

func TestImageRegistryJobsAndPromotionReport(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Environment string
			Permissions map[string]string
			Env         map[string]string
			Needs       any
			Steps       []struct {
				Uses, Run string
				With      map[string]string
			}
		}
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	if job := wf.Jobs["npm"]; job.Environment != "npm" || job.Permissions["id-token"] != "write" {
		t.Fatal("npm must use the npm environment with OIDC permission")
	}

	for _, tc := range []struct{ job, env, registry, host, user, password string }{
		{"images", "release", "ghcr", "ghcr.io", "${{ github.actor }}", "${{ github.token }}"},
		{"promote-images", "release", "ghcr", "ghcr.io", "${{ github.actor }}", "${{ github.token }}"},
		{"images-dockerhub", "dockerhub", "dockerhub", "docker.io", "${{ secrets.DOCKERHUB_USERNAME }}", "${{ secrets.DOCKERHUB_TOKEN }}"},
		{"promote-images-dockerhub", "dockerhub", "dockerhub", "docker.io", "${{ secrets.DOCKERHUB_USERNAME }}", "${{ secrets.DOCKERHUB_TOKEN }}"},
	} {
		j := wf.Jobs[tc.job]
		if j.Environment != tc.env || j.Env["REGISTRY"] != tc.registry || (j.Permissions["packages"] == "write") != (tc.registry == "ghcr") {
			t.Fatalf("%s: environment, destination and write permission disagree", tc.job)
		}
		logins := 0
		for _, s := range j.Steps {
			if strings.HasPrefix(s.Uses, "docker/login-action@") {
				logins++
				if s.With["registry"] != tc.host || s.With["username"] != tc.user || s.With["password"] != tc.password {
					t.Fatalf("%s: wrong registry login", tc.job)
				}
			}
		}
		if logins != 1 {
			t.Fatalf("%s: expected one registry login", tc.job)
		}
	}
	for _, id := range []string{"npm", "github-release", "delivered", "summary"} {
		needs, ok := wf.Jobs[id].Needs.([]any)
		if !ok || !slices.Contains(needs, any("images-dockerhub")) {
			t.Fatalf("%s ignores Docker Hub result", id)
		}
	}
	summary := wf.Jobs["summary"].Steps[0].Run
	for _, mode := range []string{"verify", "unstable", "prerelease", "rc", "stable"} {
		for _, hub := range []string{"success", "skipped", "failure", "missing", "extra"} {
			t.Run(mode+"/"+hub, func(t *testing.T) {
				results := resultMap(mode)
				for _, job := range []string{"promote-github", "promote-images", "promote-parser"} {
					outcome := "success"
					if mode == "verify" || job == "promote-github" && mode != "stable" {
						outcome = "skipped"
					}
					results[job] = map[string]string{"result": outcome}
				}
				if hub != "missing" {
					results["promote-images-dockerhub"] = map[string]string{"result": hub}
				}
				if hub == "extra" {
					results["promote-unexpected"] = map[string]string{"result": "success"}
					outcome := "skipped"
					if mode == "rc" || mode == "stable" {
						outcome = "success"
					}
					results["promote-images-dockerhub"] = map[string]string{"result": outcome}
				}
				data, err := json.Marshal(results)
				if err != nil {
					t.Fatal(err)
				}
				cmd := exec.CommandContext(t.Context(), "bash", "-eu", "-o", "pipefail", "-c", summary)
				cmd.Env = append(os.Environ(), "MODE="+mode, "RESULTS="+string(data), "DELIVERED=success", "NPM=success", "VERSION=1.2.3", "GITHUB_RUN_ATTEMPT=1", "WINGET_RECEIPT=upstream", "GITHUB_STEP_SUMMARY="+filepath.Join(t.TempDir(), "report"))
				want := "skipped"
				if mode == "stable" || mode == "rc" {
					want = "success"
				}
				if output, err := cmd.CombinedOutput(); (err == nil) != (hub == want) {
					t.Fatalf("summary exit: %v: %s", err, output)
				}
			})
		}
	}
}
