package repository

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

func TestNearestMarkerSelectsClosestWorkspace(t *testing.T) {
	outer := t.TempDir()
	if err := os.Mkdir(filepath.Join(outer, ".hg"), 0o755); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(outer, "nested")
	if err := os.MkdirAll(filepath.Join(inner, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	selected, gitRoot, err := nearestMarker(inner)
	if err != nil {
		t.Fatal(err)
	}
	if selected.kind != KindGit || selected.root != inner || gitRoot != inner {
		t.Fatalf("nearestMarker() = %+v, %q, want inner Git root %s", selected, gitRoot, inner)
	}
}

func TestNearestMarkerUsesVCSPrecedenceAtSameRoot(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{".jj", ".hg", ".git"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	selected, gitRoot, err := nearestMarker(root)
	if err != nil {
		t.Fatal(err)
	}
	if selected.kind != KindJJ || selected.root != root || gitRoot != root {
		t.Fatalf("nearestMarker() = %+v, %q, want colocated JJ root %s", selected, gitRoot, root)
	}
}

func TestNearestMarkerReportsInaccessibleChild(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := nearestMarker(filepath.Join(blocker, "child")); err == nil {
		t.Fatal("nearestMarker() accepted an inaccessible child path")
	}
}

func TestResolveJujutsuWithFakeBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake jj command uses a POSIX shell")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".jj"), 0o755); err != nil {
		t.Fatal(err)
	}
	backend := filepath.Join(t.TempDir(), "backend")
	installFakeVCS(t, "jj", "if [ \"$3\" = root ]; then printf '%s\\n' \"$2\"; elif [ \"$3\" = git ]; then printf '%s\\n' \"$FAKE_JJ_BACKEND\"; else exit 2; fi")
	t.Setenv("FAKE_JJ_BACKEND", backend)
	ctx, err := Resolve(context.Background(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Kind != KindJJ || ctx.Root != root || ctx.GitBackendRoot != backend || ctx.GitWorktreeRoot != "" {
		t.Fatalf("Resolve() = %+v, want non-colocated Git-backed JJ context", ctx)
	}
}

func TestResolveMercurialWithFakeBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".hg"), 0o755); err != nil {
		t.Fatal(err)
	}
	installFakeVCS(t, "hg", "printf '%s\\n' \"$2\"")
	ctx, err := Resolve(context.Background(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Kind != KindHg || ctx.Root != root || ctx.StatePath != filepath.Join(root, ".hg", "branch") {
		t.Fatalf("Resolve() = %+v, want Mercurial context at %s", ctx, root)
	}
}

func installFakeVCS(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestResolveWithoutRepository(t *testing.T) {
	ctx, err := Resolve(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if ctx != (Context{Root: "", Kind: "", GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""}) {
		t.Fatalf("Resolve() = %+v, want zero context", ctx)
	}
}

func TestResolveGitRootFailureIsClassified(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve(context.Background(), root, func(context.Context, string) (string, error) {
		return "", os.ErrPermission
	})
	if !errors.Is(err, ErrGitRootResolution) {
		t.Fatalf("Resolve() error = %v, want ErrGitRootResolution", err)
	}
}

func TestResolveRejectsNonDirectoryJujutsuMarker(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".jj"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(context.Background(), root, nil); err == nil {
		t.Fatal("Resolve() accepted a non-directory .jj marker")
	}
}

func TestResolveRejectsUnsupportedJujutsuBackend(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake jj command uses a POSIX shell")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".jj"), 0o755); err != nil {
		t.Fatal(err)
	}
	installFakeVCS(t, "jj", "if [ \"$3\" = root ]; then printf '%s\\n' \"$2\"; else exit 1; fi")
	if _, err := Resolve(context.Background(), root, nil); err == nil || !strings.Contains(err.Error(), "unsupported Jujutsu backend") {
		t.Fatalf("Resolve() error = %v, want unsupported-backend error", err)
	}
}

func TestResolveGitRequiresResolver(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve(context.Background(), root, nil)
	if !errors.Is(err, ErrGitRootResolution) || !strings.Contains(err.Error(), "resolver is unavailable") {
		t.Fatalf("Resolve() error = %v; want missing Git resolver", err)
	}
}

func TestResolveMercurialRootFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".hg"), 0o755); err != nil {
		t.Fatal(err)
	}
	installFakeVCS(t, "hg", "exit 1")
	if _, err := Resolve(context.Background(), root, nil); err == nil || !strings.Contains(err.Error(), "resolve Mercurial working-copy root") {
		t.Fatalf("Resolve() error = %v; want Mercurial root failure", err)
	}
}

func TestRunRootRejectsEmptyOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake command uses a POSIX shell")
	}
	installFakeVCS(t, "empty-root", "exit 0")
	if _, err := runRoot(context.Background(), "empty-root"); err == nil || !strings.Contains(err.Error(), "returned an empty root") {
		t.Fatalf("runRoot() error = %v; want empty-root error", err)
	}
}

func TestPhysicalPathHandlesEmptyAndMissingPaths(t *testing.T) {
	if got := physicalPath(""); got != "" {
		t.Fatalf("physicalPath(empty) = %q, want empty", got)
	}
	want, err := filepath.Abs(filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatal(err)
	}
	if got := physicalPath(want); got != filepath.Clean(want) {
		t.Fatalf("physicalPath(missing) = %q, want %q", got, filepath.Clean(want))
	}
	cwd := t.TempDir()
	t.Chdir(cwd)
	if err := os.Remove(cwd); err != nil {
		t.Fatal(err)
	}
	if got := physicalPath("relative"); got != "relative" {
		t.Fatalf("physicalPath(relative) after cwd removal = %q, want relative", got)
	}
}

func TestKindOrderUnknown(t *testing.T) {
	if got := kindOrder(Kind("unknown")); got != 3 {
		t.Fatalf("kindOrder(unknown) = %d, want 3", got)
	}
}

func TestResolveColocatedJujutsuUsesGitResolver(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake jj command uses a POSIX shell")
	}
	root := t.TempDir()
	for _, marker := range []string{".jj", ".git"} {
		if err := os.Mkdir(filepath.Join(root, marker), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	backend := filepath.Join(t.TempDir(), "backend")
	installFakeVCS(t, "jj", "if [ \"$3\" = root ]; then printf '%s\\n' \"$2\"; elif [ \"$3\" = git ]; then printf '%s\\n' \"$FAKE_JJ_BACKEND\"; else exit 2; fi")
	t.Setenv("FAKE_JJ_BACKEND", backend)
	gitRoot := filepath.Join(root, "topmost")
	ctx, err := Resolve(context.Background(), root, func(context.Context, string) (string, error) {
		return gitRoot, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Kind != KindJJ || ctx.Root != root || ctx.GitRoot != gitRoot || ctx.GitWorktreeRoot != root || ctx.GitBackendRoot != backend {
		t.Fatalf("Resolve() = %+v, want colocated JJ/Git context", ctx)
	}
}

func TestResolveColocatedMercurialUsesGitResolver(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := t.TempDir()
	for _, marker := range []string{".hg", ".git"} {
		if err := os.Mkdir(filepath.Join(root, marker), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	installFakeVCS(t, "hg", "printf '%s\\n' \"$2\"")
	gitRoot := filepath.Join(root, "topmost")
	ctx, err := Resolve(context.Background(), root, func(context.Context, string) (string, error) {
		return gitRoot, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Kind != KindHg || ctx.Root != root || ctx.GitRoot != gitRoot || ctx.GitWorktreeRoot != root {
		t.Fatalf("Resolve() = %+v, want colocated Hg/Git context", ctx)
	}
}

func TestResolveReportsInaccessibleMarkerPath(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(context.Background(), filepath.Join(blocker, "child"), nil); err == nil {
		t.Fatal("Resolve() accepted a path below a non-directory")
	}
}

func TestResolveJujutsuRootCommandFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake jj command uses a POSIX shell")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".jj"), 0o755); err != nil {
		t.Fatal(err)
	}
	installFakeVCS(t, "jj", "exit 1")
	if _, err := Resolve(context.Background(), root, nil); err == nil || !strings.Contains(err.Error(), "resolve Jujutsu workspace root") {
		t.Fatalf("Resolve() error = %v; want Jujutsu root-command failure", err)
	}
}

func TestResolveColocatedJujutsuGitRootFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake jj command uses a POSIX shell")
	}
	root := t.TempDir()
	for _, marker := range []string{".jj", ".git"} {
		if err := os.Mkdir(filepath.Join(root, marker), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	backend := filepath.Join(t.TempDir(), "backend")
	installFakeVCS(t, "jj", "if [ \"$3\" = root ]; then printf '%s\\n' \"$2\"; elif [ \"$3\" = git ]; then printf '%s\\n' \"$FAKE_JJ_BACKEND\"; else exit 2; fi")
	t.Setenv("FAKE_JJ_BACKEND", backend)
	_, err := Resolve(context.Background(), root, func(context.Context, string) (string, error) {
		return "", os.ErrPermission
	})
	if err == nil || !strings.Contains(err.Error(), "resolve colocated Git root") {
		t.Fatalf("Resolve() error = %v; want colocated Git-root failure", err)
	}
}

func TestResolveColocatedMercurialGitRootFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := t.TempDir()
	for _, marker := range []string{".hg", ".git"} {
		if err := os.Mkdir(filepath.Join(root, marker), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	installFakeVCS(t, "hg", "printf '%s\\n' \"$2\"")
	_, err := Resolve(context.Background(), root, func(context.Context, string) (string, error) {
		return "", os.ErrPermission
	})
	if err == nil || !strings.Contains(err.Error(), "resolve Git root at Mercurial working copy") {
		t.Fatalf("Resolve() error = %v; want colocated Git-root failure", err)
	}
}

func TestResolveRejectsNonDirectoryMercurialMarker(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".hg"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(context.Background(), root, nil); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("Resolve() error = %v; want invalid Mercurial marker error", err)
	}
}

func TestResolveReportsWorkingDirectoryFailure(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(context.Background(), "relative", nil); err == nil || !strings.Contains(err.Error(), "resolve working directory") {
		t.Fatalf("Resolve() error = %v; want working-directory failure", err)
	}
}

func TestRequireDirectoryMarkerReportsMissingPath(t *testing.T) {
	if err := requireDirectoryMarker(t.TempDir(), ".jj"); err == nil {
		t.Fatal("requireDirectoryMarker() accepted a missing marker")
	}
}
