package cmd

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	want, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("sourceProjectRoot() = %q, want %q", got, want)
	}
}

func TestSourceProjectRootRequiresSupportedRepository(t *testing.T) {
	previous := NoAutoConfig
	NoAutoConfig = false
	t.Cleanup(func() { NoAutoConfig = previous })
	t.Chdir(t.TempDir())
	if _, err := sourceProjectRoot(context.Background()); err == nil {
		t.Fatal("sourceProjectRoot() succeeded outside a supported repository")
	}
}

func TestSourceProjectRootRequiresDiscoveredConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := fakeMercurialProject(t, false)
	previous := NoAutoConfig
	NoAutoConfig = false
	t.Cleanup(func() { NoAutoConfig = previous })
	t.Chdir(root)
	if _, err := sourceProjectRoot(context.Background()); err == nil {
		t.Fatal("sourceProjectRoot() succeeded without a config at the repository root")
	}
}

func TestSourceProjectRootRejectsNoAutoConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := fakeMercurialProject(t, true)
	previous := NoAutoConfig
	NoAutoConfig = true
	t.Cleanup(func() { NoAutoConfig = previous })
	t.Chdir(root)
	if _, err := sourceProjectRoot(context.Background()); err == nil {
		t.Fatal("sourceProjectRoot() accepted --no-auto-config without an explicit chain")
	}
}

func fakeMercurialProject(t *testing.T, withConfig bool) string {
	t.Helper()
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
	if withConfig {
		configPath := filepath.Join(root, "datamitsu.config.ts")
		if err := os.WriteFile(configPath, []byte("export default {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestSourceProjectRootRejectsMultipleConfigs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := fakeMercurialProject(t, false)
	for _, name := range []string{"datamitsu.config.js", "datamitsu.config.ts"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("export default {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	previous := NoAutoConfig
	NoAutoConfig = false
	t.Cleanup(func() { NoAutoConfig = previous })
	t.Chdir(root)
	if _, err := sourceProjectRoot(context.Background()); err == nil || !strings.Contains(err.Error(), "multiple config files found") {
		t.Fatalf("sourceProjectRoot() error = %v; want multiple-config error", err)
	}
}
