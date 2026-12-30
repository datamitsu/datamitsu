package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/datamitsu/datamitsu/internal/clitest"
	"github.com/datamitsu/datamitsu/test/e2e"
)

func TestVendoredOCIConfigLoadsOffline(t *testing.T) {
	p := clitest.NewProject(t)
	cfg, err := filepath.Abs(filepath.Join("..", "e2e", e2e.VendoredConfigRelPath))
	if err != nil {
		t.Fatal(err)
	}
	res := clitest.Run(t, clitest.RunOptions{Dir: p.Dir, CacheDir: "", Stdin: "", Timeout: 0, Env: nil}, "--no-auto-config", "--config", cfg, "config", "show")
	if res.ExitCode != 0 {
		t.Fatalf("config show exited %d:\n%s", res.ExitCode, res.Stderr)
	}
	var shown struct {
		OCI struct {
			Digest string `json:"digest"`
		} `json:"oci"`
		Tools map[string]struct {
			Operations map[string]struct {
				DependsOn []string `json:"dependsOn"`
			} `json:"operations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(res.Stdout), &shown); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(shown.OCI.Digest, "sha256:") ||
		!slices.Equal(shown.Tools["golangci-lint-fmt"].Operations["fix"].DependsOn, []string{"golangci-lint"}) {
		t.Fatal("expected the pinned bundle and migrated formatter dependency")
	}
}

func TestLintRejectsInvalidToolDependencies(t *testing.T) {
	for _, tc := range []struct {
		name, a, b, message string
	}{
		{"missing tool", `dependsOn: ["missing"]`, "", `dependsOn "missing" has no lint operation`},
		{"cycle", `dependsOn: ["b"]`, `dependsOn: ["a"]`, `dependsOn cycle: a -> b -> a`},
		{"removed priority", `priority: 10`, "", `priority was removed; use dependsOn`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := clitest.NewProject(t)
			p.WriteFile("graph.marker", "fixture\n")
			cfg := p.WriteFile("tools.config.js", fmt.Sprintf(`globalThis.getMinVersion = () => "0.0.0";
globalThis.getConfig = () => ({
  version: "fixture",
  projectTypes: { fixture: { markers: ["graph.marker"] } },
  apps: { probe: { shell: { name: "sh" } } },
  tools: {
    a: { operations: { lint: { app: "probe", scope: "repository", args: ["-c", "touch started"], %s } } },
    b: { operations: { lint: { app: "probe", scope: "repository", args: ["-c", "touch started"], %s } } },
  },
});`, tc.a, tc.b))
			res := clitest.Run(t, clitest.RunOptions{Dir: p.Dir, CacheDir: "", Stdin: "", Timeout: 0, Env: nil}, "--no-auto-config", "--config", cfg, "lint")
			if res.ExitCode == 0 || !strings.Contains(res.Stderr, tc.message) {
				t.Fatalf("want %q, got exit %d\n%s\n%s", tc.message, res.ExitCode, res.Stdout, res.Stderr)
			}
			if _, err := os.Stat(filepath.Join(p.Dir, "started")); !os.IsNotExist(err) {
				t.Fatalf("invalid graph started a tool: %v", err)
			}
		})
	}
}

func TestLintToolDependencies(t *testing.T) {
	for _, tc := range []struct {
		name     string
		a, b     string
		wantExit int
		wantC    bool
	}{
		{
			name:     "dependent starts while unrelated task is waiting",
			a:        "for i in 1 2 3 4 5; do test ! -f b-started || { touch a-done; exit 0; }; sleep 1; done; exit 1",
			b:        "touch b-started; for i in 1 2 3 4 5; do test ! -f c-done || { touch b-done; exit 0; }; sleep 1; done; exit 1",
			wantExit: 0,
			wantC:    true,
		},
		{
			name:     "failed dependency blocks its branch only",
			a:        "exit 1",
			b:        "touch b-done",
			wantExit: 1,
			wantC:    false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := clitest.NewProject(t)
			p.WriteFile("graph.marker", "fixture\n")
			cfg := p.WriteFile("tools.config.js", fmt.Sprintf(`globalThis.getMinVersion = () => "0.0.0";
globalThis.getConfig = () => ({
  version: "fixture",
  projectTypes: { fixture: { markers: ["graph.marker"] } },
  apps: { probe: { shell: { name: "sh" } } },
  tools: {
    a: { operations: { lint: { app: "probe", scope: "repository", args: ["-c", %q] } } },
    b: { operations: { lint: { app: "probe", scope: "repository", args: ["-c", %q] } } },
    c: { operations: { lint: { app: "probe", scope: "repository", dependsOn: ["a"], args: ["-c", "touch c-started; test -f a-done && test -f b-started && test ! -f b-done && touch c-done"] } } },
  },
});`, tc.a, tc.b))
			opts := clitest.RunOptions{Dir: p.Dir, CacheDir: "", Stdin: "", Timeout: 12 * time.Second, Env: []string{"DATAMITSU_MAX_PARALLEL_WORKERS=2"}}
			explain := clitest.Run(t, opts, "--no-auto-config", "--config", cfg, "lint", "--explain=json")
			var plan struct {
				Tasks []struct {
					ID        int    `json:"id"`
					ToolName  string `json:"toolName"`
					DependsOn []int  `json:"dependsOn"`
				} `json:"tasks"`
			}
			if err := json.Unmarshal([]byte(explain.Stdout), &plan); explain.ExitCode != 0 || err != nil {
				t.Fatalf("explain exit = %d, JSON error = %v\n%s\n%s", explain.ExitCode, err, explain.Stdout, explain.Stderr)
			}
			if len(plan.Tasks) != 3 || plan.Tasks[0].ToolName != "a" || plan.Tasks[2].ToolName != "c" || !slices.Equal(plan.Tasks[2].DependsOn, []int{plan.Tasks[0].ID}) {
				t.Fatalf("expected c to depend only on a: %+v", plan.Tasks)
			}
			res := clitest.Run(t, opts, "--no-auto-config", "--config", cfg, "lint", "--fail-fast=false", "--report", "json=run.json")
			if res.ExitCode != tc.wantExit {
				t.Fatalf("exit = %d, want %d\n%s\n%s", res.ExitCode, tc.wantExit, res.Stdout, res.Stderr)
			}
			if _, err := os.Stat(filepath.Join(p.Dir, "b-done")); err != nil {
				t.Fatalf("unrelated task did not finish: %v", err)
			}
			if tc.wantC {
				if _, err := os.Stat(filepath.Join(p.Dir, "c-done")); err != nil {
					t.Fatalf("dependent task did not finish: %v", err)
				}
			} else {
				if _, err := os.Stat(filepath.Join(p.Dir, "c-started")); !os.IsNotExist(err) {
					t.Fatalf("dependent task must not start; stat error = %v", err)
				}
				report, err := os.ReadFile(filepath.Join(p.Dir, "run.json"))
				if err != nil || !strings.Contains(string(report), `"cause": "dependency-failed"`) {
					t.Fatalf("report must explain the blocked task: %v\n%s", err, report)
				}
			}
		})
	}
}

func TestFixCanWaitForFailedDependency(t *testing.T) {
	clitest.RequireShell(t, "fix dependency fixture")
	for _, failFast := range []bool{false, true} {
		t.Run(fmt.Sprintf("fail-fast=%t", failFast), func(t *testing.T) {
			p := clitest.NewProject(t)
			p.WriteFile("graph.marker", "fixture\n")
			p.WriteFile("workspace.json", "{}\n")
			p.WriteFile("note.md", "# before\n")
			p.WriteFile("other.yaml", "before: true\n")
			cfg := p.WriteFile("tools.config.js", `globalThis.getMinVersion = () => "0.0.0";
globalThis.getConfig = () => {
  const fix = (script, glob, options = {}) => ({ app: "probe", scope: "repository",
    globs: [glob], args: ["-c", script, "probe", "{files}"], ...options });
  return { version: "fixture",
    projectTypes: { fixture: { markers: ["graph.marker"] } },
    apps: { probe: { shell: { name: "sh" } } },
    tools: {
      sync: { operations: { fix: fix("touch sync-finished; exit 3", "**/workspace.json") } },
      format: { operations: { fix: fix("test -f sync-finished && echo formatted >> \"$1\"", "**/*.md",
        { scope: "per-project", dependsOn: ["sync"], allowFailedDependencies: true }) } },
      strict: { operations: { fix: fix("echo unexpected >> \"$1\"", "**/*.yaml",
        { dependsOn: ["sync"] }) } },
    },
  };
};`)
			res := clitest.Run(t, clitest.RunOptions{Dir: p.Dir, CacheDir: "", Stdin: "", Timeout: 0, Env: nil},
				"--no-auto-config", "--config", cfg, "fix", fmt.Sprintf("--fail-fast=%t", failFast))
			if res.ExitCode != 1 {
				t.Fatalf("fix exit = %d, want 1\n%s\n%s", res.ExitCode, res.Stdout, res.Stderr)
			}
			note := "# before\n"
			if !failFast {
				note += "formatted\n"
			}
			for name, want := range map[string]string{"note.md": note, "other.yaml": "before: true\n"} {
				got, err := os.ReadFile(filepath.Join(p.Dir, name))
				if err != nil || string(got) != want {
					t.Errorf("%s = %q, err = %v; want %q\n%s", name, got, err, want, res.Stdout)
				}
			}
		})
	}
}

func TestPerFileDependencyFailureDoesNotBlockSiblingFile(t *testing.T) {
	clitest.RequireShell(t, "per-file dependency fixture")
	p := clitest.NewProject(t)
	p.WriteFile("graph.marker", "fixture\n")
	p.WriteFile("a.txt", "a\n")
	p.WriteFile("b.txt", "b\n")
	cfg := p.WriteFile("tools.config.js", `globalThis.getMinVersion = () => "0.0.0";
globalThis.getConfig = () => {
  const fix = (script, dependsOn = []) => ({ app: "probe", scope: "per-file",
    globs: ["**/*.txt"], dependsOn, args: ["-c", script, "probe", "{file}"] });
  return { version: "fixture",
    projectTypes: { fixture: { markers: ["graph.marker"] } },
    apps: { probe: { shell: { name: "sh" } } },
    tools: {
      prepare: { operations: { fix: fix("case \"$1\" in *b.txt) exit 3;; esac; echo ready >> \"$1\"") } },
      format: { operations: { fix: fix("grep -q ready \"$1\" && echo done >> \"$1\"", ["prepare"]) } },
    },
  };
};`)
	res := clitest.Run(t, clitest.RunOptions{Dir: p.Dir, CacheDir: "", Stdin: "", Timeout: 0, Env: nil},
		"--no-auto-config", "--config", cfg, "fix", "--fail-fast=false")
	if res.ExitCode != 1 {
		t.Fatalf("fix exit = %d, want 1\n%s\n%s", res.ExitCode, res.Stdout, res.Stderr)
	}
	for name, want := range map[string]string{"a.txt": "a\nready\ndone\n", "b.txt": "b\n"} {
		got, err := os.ReadFile(filepath.Join(p.Dir, name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, err = %v; want %q", name, got, err, want)
		}
	}
}

func TestLintSharesProcessLimitWithShards(t *testing.T) {
	p := clitest.NewProject(t)
	p.WriteFile("graph.marker", "fixture\n")
	p.WriteFile("a.txt", "a\n")
	p.WriteFile("b.txt", "b\n")
	cfg := p.WriteFile("tools.config.js", `globalThis.getMinVersion = () => "0.0.0";
globalThis.getConfig = () => {
  const script = "set -e; if (set -C; : > slot1) 2>/dev/null; then slot=slot1; elif (set -C; : > slot2) 2>/dev/null; then slot=slot2; else exit 9; fi; sleep 1; touch \"seen-$0-$1\"; rm \"$slot\"";
  const operation = name => ({ app: "probe", scope: "repository", globs: ["**/*.txt"],
    args: ["-c", script, name, "{files}"] });
  return { version: "fixture",
    projectTypes: { fixture: { markers: ["graph.marker"] } },
    apps: { probe: { shell: { name: "sh" } } },
    tools: { a: { operations: { lint: operation("a") } }, b: { operations: { lint: operation("b") } } },
  };
};`)
	res := clitest.Run(t, clitest.RunOptions{
		Dir: p.Dir, CacheDir: "", Stdin: "", Timeout: 12 * time.Second,
		Env: []string{"DATAMITSU_MAX_PARALLEL_WORKERS=2", "DATAMITSU_MAX_CMD_LENGTH=1"},
	},
		"--no-auto-config", "--config", cfg, "lint", "--fail-fast=false")
	if res.ExitCode != 0 {
		t.Fatalf("lint exceeded process limit or lost a shard: exit %d\n%s\n%s", res.ExitCode, res.Stdout, res.Stderr)
	}
	for _, name := range []string{"seen-a-a.txt", "seen-a-b.txt", "seen-b-a.txt", "seen-b-b.txt"} {
		if _, err := os.Stat(filepath.Join(p.Dir, name)); err != nil {
			t.Errorf("missing shard result %s: %v", name, err)
		}
	}
}

func TestFixReportDoesNotWaitForDisjointWriter(t *testing.T) {
	p := clitest.NewProject(t)
	p.WriteFile("graph.marker", "fixture\n")
	p.WriteFile("a.txt", "a\n")
	p.WriteFile("b.txt", "b\n")
	cfg := p.WriteFile("tools.config.js", `globalThis.getMinVersion = () => "0.0.0";
globalThis.getConfig = () => {
  const fix = (file, script, dependsOn = []) => ({ app: "probe", scope: "per-file",
    globs: [file], dependsOn, args: ["-c", script, "probe", "{file}"] });
  return { version: "fixture",
    projectTypes: { fixture: { markers: ["graph.marker"] } },
    apps: { probe: { shell: { name: "sh" } } },
    tools: {
      a: { operations: { fix: fix("a.txt", "echo first >> \"$1\"") } },
      b: { operations: { fix: fix("b.txt", "for i in 1 2 3 4 5; do test ! -f c-done || { echo parallel >> \"$1\"; exit 0; }; sleep 1; done; exit 1") } },
      c: { operations: { fix: fix("a.txt", "grep -q first \"$1\" && echo second >> \"$1\" && touch c-done", ["a"]) } },
    },
  };
};`)
	res := clitest.Run(t, clitest.RunOptions{
		Dir: p.Dir, CacheDir: "", Stdin: "", Timeout: 12 * time.Second,
		Env: []string{"DATAMITSU_MAX_PARALLEL_WORKERS=2"},
	},
		"--no-auto-config", "--config", cfg, "fix", "--report", "json=run.json")
	if res.ExitCode != 0 {
		t.Fatalf("fix exit = %d\n%s\n%s", res.ExitCode, res.Stdout, res.Stderr)
	}
	for name, want := range map[string]string{"a.txt": "a\nfirst\nsecond\n", "b.txt": "b\nparallel\n"} {
		got, err := os.ReadFile(filepath.Join(p.Dir, name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, err = %v; want %q", name, got, err, want)
		}
	}
	var report struct {
		Operations []reportedOperation `json:"operations"`
	}
	data, err := os.ReadFile(filepath.Join(p.Dir, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Operations) != 1 || !report.Operations[0].ChangesObserved ||
		!slices.Equal(changesOf(report.Operations[0]), []string{"a a.txt modified no-patch", "b b.txt modified no-patch", "c a.txt modified no-patch"}) {
		t.Errorf("expected three attributed writes:\n%s", data)
	}
}

func TestFixSerializesConflictingWriters(t *testing.T) {
	p := clitest.NewProject(t)
	p.WriteFile("graph.marker", "fixture\n")
	path := p.WriteFile("shared.txt", "original\n")
	cfg := p.WriteFile("tools.config.js", `globalThis.getMinVersion = () => "0.0.0";
globalThis.getConfig = () => {
  const operation = { app: "probe", scope: "per-file", globs: ["**/*.txt"],
    args: ["-c", "mkdir writer-lock || exit 1; sleep 1; printf 'updated\\n' >> \"$1\"; rmdir writer-lock", "probe", "{file}"] };
  return {
    version: "fixture",
    projectTypes: { fixture: { markers: ["graph.marker"] } },
    apps: { probe: { shell: { name: "sh" } } },
    tools: { a: { operations: { fix: operation } }, b: { operations: { fix: operation } } },
  };
};`)
	res := clitest.Run(t, clitest.RunOptions{Dir: p.Dir, CacheDir: "", Stdin: "", Timeout: 12 * time.Second, Env: []string{"DATAMITSU_MAX_PARALLEL_WORKERS=2"}},
		"--no-auto-config", "--config", cfg, "fix")
	if res.ExitCode != 0 {
		t.Fatalf("fix exit = %d\n%s\n%s", res.ExitCode, res.Stdout, res.Stderr)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "original\n"+strings.Repeat("updated\n", 2) {
		t.Fatalf("shared file = %q, want both updates", got)
	}
}
