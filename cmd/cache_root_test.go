package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveProjectRootContextSelectsGitRoot(t *testing.T) {
	root := initGitRepo(t)
	nested := filepath.Join(root, "packages", "app")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := resolveProjectRootContext(context.Background(), nested)
	if err != nil {
		t.Fatalf("resolveProjectRootContext() error = %v", err)
	}
	if got != root {
		t.Fatalf("resolveProjectRootContext() = %q, want %q", got, root)
	}
}

func TestResolveProjectRootContextFallsBackOutsideRepository(t *testing.T) {
	cwd := t.TempDir()
	got, err := resolveProjectRootContext(context.Background(), cwd)
	if err != nil {
		t.Fatalf("resolveProjectRootContext() error = %v", err)
	}
	if got != cwd {
		t.Fatalf("resolveProjectRootContext() = %q, want cwd %q", got, cwd)
	}
}

func TestResolveProjectRootContextReportsGitFailure(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("not a git directory pointer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveProjectRootContext(context.Background(), root); err == nil || !strings.Contains(err.Error(), "failed to determine git root") {
		t.Fatalf("resolveProjectRootContext() error = %v; want Git resolution failure", err)
	}
}

func TestResolveProjectRootContextReportsRepositoryFailure(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".hg"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveProjectRootContext(context.Background(), root); err == nil || !strings.Contains(err.Error(), "failed to determine repository root") {
		t.Fatalf("resolveProjectRootContext() error = %v; want repository resolution failure", err)
	}
}
