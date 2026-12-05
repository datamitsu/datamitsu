package cmd

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSourceProjectRootUsesMercurialWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".hg"), 0o755); err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	hg := filepath.Join(binDir, "hg")
	script := "#!/bin/sh\nprintf '%s\\n' \"$2\"\n"
	if err := os.WriteFile(hg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	configPath := filepath.Join(root, "datamitsu.config.ts")
	if err := os.WriteFile(configPath, []byte("export default {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	previous := NoAutoConfig
	NoAutoConfig = false
	t.Cleanup(func() { NoAutoConfig = previous })
	got, err := sourceProjectRoot(context.Background())
	if err != nil {
		t.Fatalf("sourceProjectRoot() error = %v", err)
	}
	if got != root {
		t.Fatalf("sourceProjectRoot() = %q, want %q", got, root)
	}
}
