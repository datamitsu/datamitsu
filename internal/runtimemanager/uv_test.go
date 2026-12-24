package runtimemanager

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/datamitsu/datamitsu/internal/binmanager"
	"github.com/datamitsu/datamitsu/internal/config"
)

func TestGetUVEnvVars(t *testing.T) {
	runtimeDataPath := "/cache/store/.runtime-data/uv/identity"
	vars := getUVEnvVars(runtimeDataPath)

	expected := map[string]string{
		"UV_CACHE_DIR":          filepath.Join(runtimeDataPath, "uv-cache"),
		"UV_PYTHON_INSTALL_DIR": filepath.Join(runtimeDataPath, "python"),
	}

	for key, want := range expected {
		got, ok := vars[key]
		if !ok {
			t.Errorf("missing key %q", key)
			continue
		}
		if got != want {
			t.Errorf("vars[%q] = %q, want %q", key, got, want)
		}
	}

	if len(vars) != len(expected) {
		t.Errorf("vars has %d entries, want %d", len(vars), len(expected))
	}
}

func TestInstallTimeEnvIncludesPythonInstallDir(t *testing.T) {
	envVars := getUVEnvVars("/runtime-data/uv/identity")
	result := buildEnvWithOverrides(os.Environ(), envVars)

	wantPrefix := "UV_PYTHON_INSTALL_DIR=" + filepath.Join("/runtime-data/uv/identity", "python")
	found := slices.Contains(result, wantPrefix)
	if !found {
		t.Errorf("install-time env missing %q", wantPrefix)
	}
}

func TestGetUVBinaryPath(t *testing.T) {
	t.Run("simple package name", func(t *testing.T) {
		path := getUVBinaryPath("/cache/.apps/uv/yamllint/abc123", "yamllint")
		want := filepath.Join("/cache/.apps/uv/yamllint/abc123", ".venv", "bin", "yamllint")
		if runtime.GOOS == "windows" {
			want = filepath.Join("/cache/.apps/uv/yamllint/abc123", ".venv", "Scripts", "yamllint.exe")
		}
		if path != want {
			t.Errorf("path = %q, want %q", path, want)
		}
	})

	t.Run("different package name", func(t *testing.T) {
		path := getUVBinaryPath("/cache/.apps/uv/ruff/def456", "ruff")
		want := filepath.Join("/cache/.apps/uv/ruff/def456", ".venv", "bin", "ruff")
		if runtime.GOOS == "windows" {
			want = filepath.Join("/cache/.apps/uv/ruff/def456", ".venv", "Scripts", "ruff.exe")
		}
		if path != want {
			t.Errorf("path = %q, want %q", path, want)
		}
	})
}

func TestBuildEnvWithOverrides(t *testing.T) {
	t.Run("adds new variables", func(t *testing.T) {
		base := []string{"PATH=/usr/bin", "HOME=/home/user"}
		overrides := map[string]string{
			"UV_TOOL_DIR": "/tmp/tools",
		}

		result := buildEnvWithOverrides(base, overrides)

		found := slices.Contains(result, "UV_TOOL_DIR=/tmp/tools")
		if !found {
			t.Error("UV_TOOL_DIR not found in result")
		}
	})

	t.Run("overrides existing variables", func(t *testing.T) {
		base := []string{"UV_TOOL_DIR=/old/path", "HOME=/home/user"}
		overrides := map[string]string{
			"UV_TOOL_DIR": "/new/path",
		}

		result := buildEnvWithOverrides(base, overrides)

		count := 0
		for _, e := range result {
			if e == "UV_TOOL_DIR=/new/path" {
				count++
			}
			if e == "UV_TOOL_DIR=/old/path" {
				t.Error("old value should be replaced")
			}
		}
		if count != 1 {
			t.Errorf("expected exactly 1 UV_TOOL_DIR entry, got %d", count)
		}
	})

	t.Run("does not modify base slice", func(t *testing.T) {
		base := []string{"PATH=/usr/bin"}
		overrides := map[string]string{"NEW_VAR": "value"}

		buildEnvWithOverrides(base, overrides)

		if len(base) != 1 {
			t.Error("base slice was modified")
		}
	})

	t.Run("multiple overrides", func(t *testing.T) {
		base := []string{"A=1", "B=2", "C=3"}
		overrides := map[string]string{
			"A": "10",
			"D": "4",
		}

		result := buildEnvWithOverrides(base, overrides)

		expectedEntries := map[string]bool{
			"A=10": false,
			"B=2":  false,
			"C=3":  false,
			"D=4":  false,
		}
		for _, e := range result {
			if _, ok := expectedEntries[e]; ok {
				expectedEntries[e] = true
			}
		}
		for entry, found := range expectedEntries {
			if !found {
				t.Errorf("expected entry %q not found in result", entry)
			}
		}
	})
}

func TestGetUVCommandInfo(t *testing.T) {
	runtimes := makeTestRuntimes()
	rm := New(runtimes)

	t.Run("returns correct command info", func(t *testing.T) {
		appConfig := &binmanager.AppConfigUV{
			Dependencies:   nil,
			LockFile:       "",
			RequiresPython: "",
			PackageName:    "yamllint",
			Version:        "1.37.0",
			Runtime:        "uv",
		}

		info, err := rm.GetUVCommandInfo("yamllint", appConfig, nil, nil)
		if err != nil {
			t.Fatalf("GetUVCommandInfo() error = %v", err)
		}

		if info.Type != "uv" {
			t.Errorf("Type = %q, want %q", info.Type, "uv")
		}

		if info.Command == "" {
			t.Error("Command is empty")
		}

		if info.Env == nil {
			t.Error("Env is nil")
		}

		if _, ok := info.Env["UV_CACHE_DIR"]; !ok {
			t.Error("missing env key UV_CACHE_DIR")
		}
		if _, ok := info.Env["UV_PYTHON_INSTALL_DIR"]; !ok {
			t.Error("missing env key UV_PYTHON_INSTALL_DIR")
		}
		if len(info.Env) != 2 {
			t.Errorf("expected 2 env keys, got %d", len(info.Env))
		}
	})

	// The venv interpreter is the second half of uvVenvHealthy, and reporting it
	// as required is what keeps the side-effect-free resolve (and the source-mode
	// farm built from it) in step with the installer: a wrapper whose interpreter
	// symlink dangles after a store restore is not installed.
	t.Run("requires the venv interpreter", func(t *testing.T) {
		appConfig := &binmanager.AppConfigUV{
			Dependencies:   nil,
			LockFile:       "",
			RequiresPython: "",
			PackageName:    "yamllint",
			Version:        "1.37.0",
			Runtime:        "uv",
		}

		info, err := rm.GetUVCommandInfo("yamllint", appConfig, nil, nil)
		if err != nil {
			t.Fatalf("GetUVCommandInfo() error = %v", err)
		}

		appEnvPath := filepath.Dir(filepath.Dir(filepath.Dir(info.Command))) // .venv/bin/<pkg>
		want := []string{getUVInterpreterPath(appEnvPath), filepath.Join(appEnvPath, appReadyMarker)}
		if !slices.Equal(info.RequiredPaths, want) {
			t.Errorf("RequiredPaths = %v, want %v", info.RequiredPaths, want)
		}
	})

	t.Run("explicit runtime ref", func(t *testing.T) {
		appConfig := &binmanager.AppConfigUV{
			Dependencies:   nil,
			LockFile:       "",
			RequiresPython: "",
			PackageName:    "yamllint",
			Version:        "1.37.0",
			Runtime:        "uv",
		}

		info, err := rm.GetUVCommandInfo("yamllint", appConfig, nil, nil)
		if err != nil {
			t.Fatalf("GetUVCommandInfo() error = %v", err)
		}

		if info.Type != "uv" {
			t.Errorf("Type = %q, want %q", info.Type, "uv")
		}
	})

	t.Run("invalid runtime returns error", func(t *testing.T) {
		appConfig := &binmanager.AppConfigUV{
			Dependencies:   nil,
			LockFile:       "",
			RequiresPython: "",
			PackageName:    "yamllint",
			Version:        "1.37.0",
			Runtime:        "nonexistent",
		}

		_, err := rm.GetUVCommandInfo("yamllint", appConfig, nil, nil)
		if err == nil {
			t.Error("expected error for nonexistent runtime, got nil")
		}
	})

	t.Run("deterministic paths", func(t *testing.T) {
		appConfig := &binmanager.AppConfigUV{
			Dependencies:   nil,
			LockFile:       "",
			RequiresPython: "",
			PackageName:    "yamllint",
			Version:        "1.37.0",
			Runtime:        "uv",
		}

		info1, err := rm.GetUVCommandInfo("yamllint", appConfig, nil, nil)
		if err != nil {
			t.Fatalf("first call error = %v", err)
		}

		info2, err := rm.GetUVCommandInfo("yamllint", appConfig, nil, nil)
		if err != nil {
			t.Fatalf("second call error = %v", err)
		}

		if info1.Command != info2.Command {
			t.Errorf("paths not deterministic: %q != %q", info1.Command, info2.Command)
		}
	})

	t.Run("different versions produce different paths", func(t *testing.T) {
		config1 := &binmanager.AppConfigUV{
			Dependencies:   nil,
			LockFile:       "",
			RequiresPython: "",
			PackageName:    "yamllint",
			Version:        "1.37.0",
			Runtime:        "uv",
		}
		config2 := &binmanager.AppConfigUV{
			Dependencies:   nil,
			LockFile:       "",
			RequiresPython: "",
			PackageName:    "yamllint",
			Version:        "1.38.0",
			Runtime:        "uv",
		}

		info1, err := rm.GetUVCommandInfo("yamllint", config1, nil, nil)
		if err != nil {
			t.Fatalf("first call error = %v", err)
		}
		info2, err := rm.GetUVCommandInfo("yamllint", config2, nil, nil)
		if err != nil {
			t.Fatalf("second call error = %v", err)
		}

		if info1.Command == info2.Command {
			t.Error("different versions should produce different paths")
		}
	})
}

func TestGetUVCommandInfo_LockFileAffectsPath(t *testing.T) {
	runtimes := makeTestRuntimes()
	rm := New(runtimes)

	configNoLock := &binmanager.AppConfigUV{
		Dependencies:   nil,
		LockFile:       "",
		RequiresPython: "",
		PackageName:    "yamllint",
		Version:        "1.37.0",
		Runtime:        "uv",
	}
	configWithLock := &binmanager.AppConfigUV{
		Dependencies:   nil,
		RequiresPython: "",
		PackageName:    "yamllint",
		Version:        "1.37.0",
		Runtime:        "uv",
		LockFile:       "version = 1\nrequires-python = \">=3.8\"",
	}

	infoNoLock, err := rm.GetUVCommandInfo("yamllint", configNoLock, nil, nil)
	if err != nil {
		t.Fatalf("GetUVCommandInfo() without lock error = %v", err)
	}
	infoWithLock, err := rm.GetUVCommandInfo("yamllint", configWithLock, nil, nil)
	if err != nil {
		t.Fatalf("GetUVCommandInfo() with lock error = %v", err)
	}

	if infoNoLock.Command == infoWithLock.Command {
		t.Error("lockFile should produce a different cache path")
	}
}

func TestGetUVCommandInfo_DifferentLockFilesProduceDifferentPaths(t *testing.T) {
	runtimes := makeTestRuntimes()
	rm := New(runtimes)

	config1 := &binmanager.AppConfigUV{
		Dependencies:   nil,
		RequiresPython: "",
		PackageName:    "yamllint",
		Version:        "1.37.0",
		Runtime:        "uv",
		LockFile:       "lockfile-content-v1",
	}
	config2 := &binmanager.AppConfigUV{
		Dependencies:   nil,
		RequiresPython: "",
		PackageName:    "yamllint",
		Version:        "1.37.0",
		Runtime:        "uv",
		LockFile:       "lockfile-content-v2",
	}

	info1, err := rm.GetUVCommandInfo("yamllint", config1, nil, nil)
	if err != nil {
		t.Fatalf("first call error = %v", err)
	}
	info2, err := rm.GetUVCommandInfo("yamllint", config2, nil, nil)
	if err != nil {
		t.Fatalf("second call error = %v", err)
	}

	if info1.Command == info2.Command {
		t.Error("different lockFile contents should produce different paths")
	}
}

func TestInstallUVAppAlreadyInstalled(t *testing.T) {
	t.Setenv("DATAMITSU_CACHE_DIR", t.TempDir())
	runtimes := makeTestRuntimes()
	rm := New(runtimes)

	appConfig := &binmanager.AppConfigUV{
		Dependencies:   nil,
		LockFile:       "",
		RequiresPython: "",
		PackageName:    "yamllint",
		Version:        "1.37.0",
		Runtime:        "uv",
	}

	appEnvPath, err := rm.GetAppPath("yamllint", config.RuntimeKindUV, uvVersionForHash("1.37.0", ""), nil, "", nil, nil, "uv")
	if err != nil {
		t.Fatalf("GetAppPath() error = %v", err)
	}

	binPath := getUVBinaryPath(appEnvPath, "yamllint")
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\necho ok"), 0o755); err != nil {
		t.Fatalf("failed to write fake binary: %v", err)
	}
	// A resolvable interpreter makes the venv healthy so the install gate skips.
	if err := os.WriteFile(getUVInterpreterPath(appEnvPath), []byte("python"), 0o755); err != nil {
		t.Fatalf("failed to write fake interpreter: %v", err)
	}
	if err := markAppReady(appEnvPath); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(appEnvPath) }()

	err = rm.InstallUVApp(context.Background(), "yamllint", appConfig, nil, nil, nil)
	if err != nil {
		t.Errorf("InstallUVApp() error = %v, expected nil for already installed app", err)
	}
}

func TestUVVenvHealthy(t *testing.T) {
	t.Run("healthy: binary and interpreter both resolve", func(t *testing.T) {
		dir := t.TempDir()
		binPath := getUVBinaryPath(dir, "yamllint")
		if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(getUVInterpreterPath(dir), []byte("python"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := markAppReady(dir); err != nil {
			t.Fatal(err)
		}
		if !uvVenvHealthy(dir, binPath) {
			t.Error("expected healthy venv to be reported as healthy")
		}
	})

	t.Run("dangling interpreter symlink is unhealthy", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink semantics differ on windows")
		}
		dir := t.TempDir()
		binPath := getUVBinaryPath(dir, "yamllint")
		if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		// Symlink pointing at a non-existent interpreter (cache restored onto fresh runner).
		if err := os.Symlink(filepath.Join(dir, "does", "not", "exist", "python"), getUVInterpreterPath(dir)); err != nil {
			t.Fatal(err)
		}
		if uvVenvHealthy(dir, binPath) {
			t.Error("expected dangling interpreter to be reported as unhealthy")
		}
	})

	t.Run("missing binary is unhealthy even if interpreter resolves", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, ".venv", "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(getUVInterpreterPath(dir), []byte("python"), 0o755); err != nil {
			t.Fatal(err)
		}
		binPath := getUVBinaryPath(dir, "yamllint")
		if uvVenvHealthy(dir, binPath) {
			t.Error("expected missing binary to be reported as unhealthy")
		}
	})
}

func TestInstallUVAppHealthyVenvSkips(t *testing.T) {
	t.Setenv("DATAMITSU_CACHE_DIR", t.TempDir())
	runtimes := makeTestRuntimes()
	rm := New(runtimes)

	appConfig := &binmanager.AppConfigUV{
		Dependencies:   nil,
		LockFile:       "",
		RequiresPython: "",
		PackageName:    "yamllint",
		Version:        "1.37.0",
		Runtime:        "uv",
	}

	appEnvPath, err := rm.GetAppPath("yamllint", config.RuntimeKindUV, uvVersionForHash("1.37.0", ""), nil, "", nil, nil, "uv")
	if err != nil {
		t.Fatalf("GetAppPath() error = %v", err)
	}
	defer func() { _ = os.RemoveAll(appEnvPath) }()

	binPath := getUVBinaryPath(appEnvPath, "yamllint")
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\necho ok"), 0o755); err != nil {
		t.Fatalf("failed to write fake binary: %v", err)
	}
	// A resolvable interpreter → healthy venv → install must be a no-op (no uv invocation).
	if err := os.WriteFile(getUVInterpreterPath(appEnvPath), []byte("python"), 0o755); err != nil {
		t.Fatalf("failed to write fake interpreter: %v", err)
	}

	if err := markAppReady(appEnvPath); err != nil {
		t.Fatal(err)
	}
	if err := rm.InstallUVApp(context.Background(), "yamllint", appConfig, nil, nil, nil); err != nil {
		t.Errorf("InstallUVApp() error = %v, expected nil for healthy venv", err)
	}

	// The fake binary must be untouched (no rebuild attempted).
	if _, err := os.Stat(binPath); err != nil {
		t.Errorf("expected binary to remain after skip, stat error = %v", err)
	}
}

func TestUVAppInheritedOverrideRemovesPythonSelectors(t *testing.T) {
	for _, key := range []string{"UV_PYTHON_DOWNLOADS_JSON_URL", "uv_python_preference", "UV_CONFIG_FILE", "VIRTUAL_ENV", "CONDA_PREFIX", "UV_CACHE_DIR", "PATH"} {
		want := strings.HasPrefix(strings.ToUpper(key), "UV_PYTHON") || uvInheritedOverride(key)
		if got := uvAppInheritedOverride(key); got != want {
			t.Errorf("uvAppInheritedOverride(%q)=%v, want %v", key, got, want)
		}
	}
}

func TestInstallUVAppMissingRuntimeLeavesStaleVenvUntouched(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink semantics differ on windows")
	}
	t.Setenv("DATAMITSU_CACHE_DIR", t.TempDir())
	runtimes := makeTestRuntimes()
	rm := New(runtimes)

	appConfig := &binmanager.AppConfigUV{
		Dependencies:   nil,
		LockFile:       "",
		RequiresPython: "",
		PackageName:    "yamllint",
		Version:        "1.37.0",
		Runtime:        "uv",
	}

	appEnvPath, err := rm.GetAppPath("yamllint", config.RuntimeKindUV, uvVersionForHash("1.37.0", ""), nil, "", nil, nil, "uv")
	if err != nil {
		t.Fatalf("GetAppPath() error = %v", err)
	}
	defer func() { _ = os.RemoveAll(appEnvPath) }()

	binPath := getUVBinaryPath(appEnvPath, "yamllint")
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\necho ok"), 0o755); err != nil {
		t.Fatalf("failed to write fake binary: %v", err)
	}
	// Dangling interpreter symlink: the wrapper exists but the venv is broken.
	if err := os.Symlink(filepath.Join(appEnvPath, "missing", "python"), getUVInterpreterPath(appEnvPath)); err != nil {
		t.Fatalf("failed to create dangling symlink: %v", err)
	}

	// A broken venv is not trusted; without its pinned uv runtime the operation
	// fails before mutating the existing app target.
	err = rm.InstallUVApp(context.Background(), "yamllint", appConfig, nil, nil, nil)
	if err == nil {
		t.Fatal("expected missing uv runtime to fail")
	}
	if _, statErr := os.Stat(appEnvPath); statErr != nil {
		t.Errorf("stale app dir should remain, stat error = %v", statErr)
	}
	if appReady(appEnvPath) {
		t.Error("markerless stale app must remain unready")
	}
}

func TestInstallUVAppRequiresPinnedPythonBeforeProvisioning(t *testing.T) {
	t.Setenv("DATAMITSU_CACHE_DIR", t.TempDir())
	runtimes := config.MapOfRuntimes{
		"uv": {
			Managed: nil,
			Bun:     nil,
			Node:    nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    config.RuntimeKindUV, Mode: config.RuntimeModeSystem,
			System: &config.RuntimeConfigSystem{Command: "go", SystemVersion: "test"},
			UV:     &config.RuntimeConfigUV{PythonDownloads: nil, PythonVersion: "3.12.0"},
		},
	}
	rm := New(runtimes)
	app := &binmanager.AppConfigUV{Dependencies: nil, LockFile: "", RequiresPython: "", PackageName: "yamllint", Version: "1.37.0", Runtime: "uv"}
	appPath, err := rm.GetAppPath("yamllint", config.RuntimeKindUV, uvVersionForHash(app.Version, ""), nil, "", nil, nil, "uv")
	if err != nil {
		t.Fatal(err)
	}
	err = rm.InstallUVApp(context.Background(), "yamllint", app, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "uv.pythonDownloads with SHA-256 pins is required") {
		t.Fatalf("InstallUVApp() missing Python pins error = %v", err)
	}
	if _, err := os.Stat(appPath); !os.IsNotExist(err) {
		t.Fatalf("UV app target changed before pinned Python prerequisite failure: %v", err)
	}
}

func TestResolveRequiresPython(t *testing.T) {
	t.Run("app-level value is used when set", func(t *testing.T) {
		got := resolveRequiresPython(">=3.10")
		if got != ">=3.10" {
			t.Errorf("got %q, want %q", got, ">=3.10")
		}
	})

	t.Run("falls back to >=3.12 when empty", func(t *testing.T) {
		got := resolveRequiresPython("")
		if got != ">=3.12" {
			t.Errorf("got %q, want %q", got, ">=3.12")
		}
	})

	t.Run("preserves exact constraint", func(t *testing.T) {
		got := resolveRequiresPython("==3.12.0")
		if got != "==3.12.0" {
			t.Errorf("got %q, want %q", got, "==3.12.0")
		}
	})

	t.Run("preserves complex constraint", func(t *testing.T) {
		got := resolveRequiresPython(">=3.8,<4")
		if got != ">=3.8,<4" {
			t.Errorf("got %q, want %q", got, ">=3.8,<4")
		}
	})
}

func TestUVVersionForHash(t *testing.T) {
	t.Run("includes requiresPython in hash key", func(t *testing.T) {
		v1 := uvVersionForHash("1.0.0", ">=3.10")
		v2 := uvVersionForHash("1.0.0", ">=3.12")
		if v1 == v2 {
			t.Error("different requiresPython values should produce different hash keys")
		}
	})

	t.Run("empty requiresPython uses default", func(t *testing.T) {
		v1 := uvVersionForHash("1.0.0", "")
		v2 := uvVersionForHash("1.0.0", ">=3.12")
		if v1 != v2 {
			t.Errorf("empty requiresPython should match default: got %q vs %q", v1, v2)
		}
	})
}

func TestBuildUVInstallArgs(t *testing.T) {
	base := []string{"sync", "--output-format=json", "--no-install-project", "--no-config"}
	withBase := func(extra ...string) []string { return append(slices.Clone(base), extra...) }
	noWindow := uvWindow{excludeNewer: "", packages: nil}
	if got, want := buildUVInstallArgs("", "", noWindow), withBase(); !equalStringSlices(got, want) {
		t.Fatalf("no-lock args = %v, want %v", got, want)
	}
	if got, want := buildUVInstallArgs("version = 1\n", "", noWindow), withBase("--locked", "--no-build"); !equalStringSlices(got, want) {
		t.Fatalf("locked args = %v, want %v", got, want)
	}
	if got := buildUVInstallArgs("version = 1\n", "", noWindow); slices.Contains(got, "--python") {
		t.Fatalf("runtime-version selector must not be emitted: %v", got)
	}
	if got := buildUVInstallArgs("", "", noWindow); slices.Contains(got, "--no-build") {
		t.Fatalf("--no-build must not be present without a lockfile: %v", got)
	}
	if got := buildUVInstallArgs("version = 1\n", "", noWindow); !slices.Contains(got, "--no-build") {
		t.Fatalf("--no-build must be present with a lockfile: %v", got)
	}
	if got, want := buildUVInstallArgs("version = 1\n", "", uvWindow{packages: nil, excludeNewer: "P7D"}), withBase("--locked", "--no-build", "--exclude-newer", "P7D"); !equalStringSlices(got, want) {
		t.Fatalf("span window args = %v, want %v", got, want)
	}
	w := uvWindow{excludeNewer: "2026-09-01T00:00:00Z", packages: []string{"certifi=P1D", "idna=false"}}
	want := withBase("--locked", "--no-build", "--exclude-newer", "2026-09-01T00:00:00Z", "--exclude-newer-package", "certifi=P1D", "--exclude-newer-package", "idna=false")
	if got := buildUVInstallArgs("version = 1\n", "", w); !equalStringSlices(got, want) {
		t.Fatalf("package cutoff args = %v, want %v", got, want)
	}
	configArgs := []string{"sync", "--output-format=json", "--no-install-project", "--config-file", "/store/app/uv.toml", "--exclude-newer", "P7D"}
	if got := buildUVInstallArgs("", "/store/app/uv.toml", uvWindow{packages: nil, excludeNewer: "P7D"}); !equalStringSlices(got, configArgs) {
		t.Fatalf("config args = %v, want %v", got, configArgs)
	}
}

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestBuildPyprojectTOML(t *testing.T) {
	t.Run("with version", func(t *testing.T) {
		result := buildPyprojectTOML("yamllint", "1.38.0", ">=3.12", nil)
		if !strings.Contains(result, `name = "datamitsu-yamllint"`) {
			t.Error("missing project name")
		}
		if !strings.Contains(result, `"yamllint==1.38.0"`) {
			t.Error("missing versioned dependency")
		}
		if !strings.Contains(result, `requires-python = ">=3.12"`) {
			t.Error("missing requires-python")
		}
	})

	t.Run("without version", func(t *testing.T) {
		result := buildPyprojectTOML("ruff", "", ">=3.12", nil)
		if !strings.Contains(result, `"ruff"`) {
			t.Error("missing unversioned dependency")
		}
		if strings.Contains(result, "==") {
			t.Error("should not have version constraint")
		}
	})

	t.Run("scoped package name", func(t *testing.T) {
		result := buildPyprojectTOML("@scope/pkg", "1.0.0", ">=3.12", nil)
		if !strings.Contains(result, `name = "datamitsu-scope-pkg"`) {
			t.Errorf("@ should be removed, / replaced with -: got %s", result)
		}
		if !strings.Contains(result, `"@scope/pkg==1.0.0"`) {
			t.Error("dependency should keep original package name")
		}
	})

	t.Run("newlines in values are escaped", func(t *testing.T) {
		result := buildPyprojectTOML("pkg\ninjected", "1.0\r\nevil", ">=3.12", nil)
		if strings.Contains(result, "\ninjected") || strings.Contains(result, "\r\nevil") {
			t.Errorf("newlines should be escaped in TOML output: got %s", result)
		}
	})

	t.Run("custom requires-python", func(t *testing.T) {
		result := buildPyprojectTOML("yamllint", "1.38.0", ">=3.10", nil)
		if !strings.Contains(result, `requires-python = ">=3.10"`) {
			t.Errorf("expected requires-python = \">=3.10\", got %s", result)
		}
	})
}
