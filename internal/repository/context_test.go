package repository

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// cspell:words hgrc
func isolatedVCSHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	configHome := filepath.Join(home, ".config")
	if err := os.MkdirAll(filepath.Join(configHome, "jj"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitConfig := filepath.Join(home, "gitconfig")
	hgrc := filepath.Join(home, "hgrc")
	jjConfig := filepath.Join(configHome, "jj", "config.toml")
	for _, path := range []string{gitConfig, hgrc, jjConfig} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("GIT_CONFIG_GLOBAL", gitConfig)
	// cspell:words NOSYSTEM HGRCPATH
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HGRCPATH", hgrc)
	t.Setenv("JJ_CONFIG", jjConfig)
}

func runVCS(t *testing.T, dir, binary string, args ...string) string {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v: %s", binary, args, err, out)
	}
	return string(out)
}

func gitRootResolver(ctx context.Context, cwd string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", cwd, "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	return filepath.Clean(stringTrimSpace(out)), err
}

func TestResolvePrefersNearestIndependentRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	if _, err := exec.LookPath("hg"); err != nil {
		t.Skip("hg is not available")
	}
	isolatedVCSHome(t)
	outer := t.TempDir()
	runVCS(t, outer, "git", "init", "-q")
	inner := filepath.Join(outer, "nested")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	runVCS(t, inner, "hg", "init")
	ctx, err := Resolve(context.Background(), inner, gitRootResolver)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Kind != KindHg || ctx.Root != inner || ctx.GitRoot != "" {
		t.Fatalf("Resolve() = %+v, want nearest Mercurial workspace at %s", ctx, inner)
	}
}

func TestResolveDoesNotProbeOuterHgForInnerGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	isolatedVCSHome(t)
	outer := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outer, ".hg"), 0o755); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(outer, "nested")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	runVCS(t, inner, "git", "init", "-q")
	ctx, err := Resolve(context.Background(), inner, gitRootResolver)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Kind != KindGit || ctx.Root != inner {
		t.Fatalf("Resolve() = %+v, want Git root %s", ctx, inner)
	}
}

func TestResolveJujutsuBackends(t *testing.T) {
	if _, err := exec.LookPath("jj"); err != nil {
		t.Skip("jj is not available")
	}
	isolatedVCSHome(t)
	for _, test := range []struct {
		name      string
		args      []string
		gitBacked bool
	}{
		{name: "colocated", args: nil, gitBacked: true},
		{name: "non-colocated", args: []string{"--no-colocate"}, gitBacked: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			runVCS(t, root, "jj", append([]string{"git", "init"}, test.args...)...)
			ctx, err := Resolve(context.Background(), root, gitRootResolver)
			if err != nil {
				t.Fatal(err)
			}
			if ctx.Kind != KindJJ || ctx.Root != root || ctx.GitBackendRoot == "" {
				t.Fatalf("Resolve() = %+v, want Git-backed JJ root %s", ctx, root)
			}
			if test.name == "colocated" && ctx.GitWorktreeRoot != root {
				t.Fatalf("GitWorktreeRoot = %q, want %q", ctx.GitWorktreeRoot, root)
			}
			if test.name == "non-colocated" && ctx.GitWorktreeRoot != "" {
				t.Fatalf("non-colocated GitWorktreeRoot = %q, want empty", ctx.GitWorktreeRoot)
			}
		})
	}
}

func TestResolveMercurialShareRoot(t *testing.T) {
	if _, err := exec.LookPath("hg"); err != nil {
		t.Skip("hg is not available")
	}
	isolatedVCSHome(t)
	source := t.TempDir()
	runVCS(t, source, "hg", "init")
	shared := filepath.Join(t.TempDir(), "shared")
	runVCS(t, source, "hg", "--config", "extensions.share=", "share", source, shared)
	ctx, err := Resolve(context.Background(), shared, gitRootResolver)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Kind != KindHg || ctx.Root != shared || ctx.StatePath != filepath.Join(shared, ".hg", "branch") {
		t.Fatalf("Resolve() = %+v, want shared working-copy root %s", ctx, shared)
	}
}

func stringTrimSpace(value []byte) string {
	return strings.TrimSpace(string(value))
}
