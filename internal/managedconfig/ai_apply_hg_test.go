package managedconfig

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/datamitsu/datamitsu/internal/repository"
)

// cspell:words hgrc HGRCPATH
func TestAIProtectsMercurialTrackedProfile(t *testing.T) {
	if _, err := exec.LookPath("hg"); err != nil {
		t.Skip("hg is not available")
	}
	root := t.TempDir()
	hgrc := filepath.Join(root, ".hg", "hgrc")
	t.Setenv("HGRCPATH", hgrc)
	if out, err := exec.Command("hg", "init", root).CombinedOutput(); err != nil {
		t.Fatalf("hg init: %v: %s", err, out)
	}
	if err := os.WriteFile(hgrc, []byte("[ui]\nverbose = true\nusername = test user\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const path = ".codex/agents/dm-review.toml"
	profile := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(profile), 0o755); err != nil {
		t.Fatal(err)
	}
	original := []byte("user-owned Mercurial profile\n")
	if err := os.WriteFile(profile, original, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", path}, {"commit", "-u", "test user", "-m", "track profile"}} {
		cmd := exec.Command("hg", append([]string{"--cwd", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("hg %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}

	repoContext := repository.Context{Root: root, Kind: repository.KindHg, GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""}
	changed, err := applyAI(context.Background(), repoContext, map[string]aiArtifact{
		path: {path: path, data: []byte("generated profile\n"), files: nil},
	}, nil, nil)
	if changed || err == nil || !strings.Contains(err.Error(), "refusing to replace tracked AI artifact "+path) {
		t.Fatalf("applyAI() = %v, %v; want tracked-path refusal", changed, err)
	}
	got, err := os.ReadFile(profile)
	if err != nil || string(got) != string(original) {
		t.Fatalf("tracked profile = %q, %v; want original bytes", got, err)
	}
}

func TestAIProtectsMercurialTrackedProfileWithFakeHg(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := t.TempDir()
	const path = ".codex/agents/dm-review.toml"
	installFakeVCSCommand(t, "hg", "printf '%s\\000' '"+path+"'")
	profile := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(profile), 0o755); err != nil {
		t.Fatal(err)
	}
	original := []byte("user-owned Mercurial profile\n")
	if err := os.WriteFile(profile, original, 0o644); err != nil {
		t.Fatal(err)
	}
	repoContext := repository.Context{Root: root, Kind: repository.KindHg, GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""}
	changed, err := applyAI(context.Background(), repoContext, map[string]aiArtifact{
		path: {path: path, data: []byte("generated profile\n"), files: nil},
	}, nil, nil)
	if changed || err == nil || !strings.Contains(err.Error(), "refusing to replace tracked AI artifact "+path) {
		t.Fatalf("applyAI() = %v, %v; want tracked-path refusal", changed, err)
	}
	got, err := os.ReadFile(profile)
	if err != nil || string(got) != string(original) {
		t.Fatalf("tracked profile = %q, %v; want original bytes", got, err)
	}
}

func installFakeVCSCommand(t *testing.T, name, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	dir := t.TempDir()
	name = filepath.Join(dir, name)
	content := []byte("#!/bin/sh\n" + script + "\n")
	if err := os.WriteFile(name, content, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestAIProtectsJJTrackedProfileWithFakeJj(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake jj command uses a POSIX shell")
	}
	root := t.TempDir()
	const path = ".codex/agents/dm-review.toml"
	installFakeVCSCommand(t, "jj", "printf '%s\\000' '"+path+"'")
	profile := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(profile), 0o755); err != nil {
		t.Fatal(err)
	}
	original := []byte("user-owned Jujutsu profile\n")
	if err := os.WriteFile(profile, original, 0o644); err != nil {
		t.Fatal(err)
	}
	repoContext := repository.Context{Root: root, Kind: repository.KindJJ, GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: root, StatePath: ""}
	changed, err := applyAI(context.Background(), repoContext, map[string]aiArtifact{
		path: {path: path, data: []byte("generated profile\n"), files: nil},
	}, nil, nil)
	if changed || err == nil || !strings.Contains(err.Error(), "refusing to replace tracked AI artifact "+path) {
		t.Fatalf("applyAI() = %v, %v; want tracked-path refusal", changed, err)
	}
	got, err := os.ReadFile(profile)
	if err != nil || string(got) != string(original) {
		t.Fatalf("tracked profile = %q, %v; want original bytes", got, err)
	}
}

func TestTrackedPathsRejectsNonemptyHgFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := t.TempDir()
	installFakeVCSCommand(t, "hg", "printf 'partial\\000'; exit 1")
	ctx := repository.Context{Root: root, Kind: repository.KindHg, GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""}
	if _, err := trackedPaths(context.Background(), ctx); err == nil {
		t.Fatal("trackedPaths() accepted Hg exit 1 with non-empty output")
	}
}

func TestAIProtectsGitIndexedProfileWhenHgHasNoFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	root := t.TempDir()
	installFakeVCSCommand(t, "hg", "exit 1")
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	const path = ".codex/agents/dm-review.toml"
	profile := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(profile), 0o755); err != nil {
		t.Fatal(err)
	}
	original := []byte("staged Git AI profile\n")
	if err := os.WriteFile(profile, original, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "add", "--", path).CombinedOutput(); err != nil {
		t.Fatalf("git add: %v: %s", err, out)
	}
	repoContext := repository.Context{Root: root, Kind: repository.KindHg, GitRoot: root, GitWorktreeRoot: root, GitBackendRoot: "", StatePath: ""}
	changed, err := applyAI(context.Background(), repoContext, map[string]aiArtifact{
		path: {path: path, data: []byte("generated profile\n"), files: nil},
	}, nil, nil)
	if changed || err == nil || !strings.Contains(err.Error(), "refusing to replace tracked AI artifact "+path) {
		t.Fatalf("applyAI() = %v, %v; want staged Git path refusal", changed, err)
	}
	got, err := os.ReadFile(profile)
	if err != nil || string(got) != string(original) {
		t.Fatalf("staged profile = %q, %v; want original bytes", got, err)
	}
}
