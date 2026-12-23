package runtimemanager

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/datamitsu/datamitsu/internal/binmanager"
	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/env"
	"github.com/datamitsu/datamitsu/internal/httpx"
	"github.com/datamitsu/datamitsu/internal/trace"
	"github.com/datamitsu/datamitsu/internal/ui"
	"go.uber.org/zap"
)

func getUVEnvVars(runtimeDataPath string) map[string]string {
	return map[string]string{
		"UV_CACHE_DIR":          filepath.Join(runtimeDataPath, "uv-cache"),
		"UV_PYTHON_INSTALL_DIR": filepath.Join(runtimeDataPath, "python"),
	}
}

func ensureUVRuntimeDataDirectories(envVars map[string]string) error {
	for _, key := range []string{"UV_CACHE_DIR", "UV_PYTHON_INSTALL_DIR"} {
		dir := envVars[key]
		if dir == "" {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("failed to create directory %q: %w", dir, err)
		}
	}
	return nil
}

func getUVBinaryPath(appEnvPath string, packageName string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(appEnvPath, ".venv", "Scripts", packageName+".exe")
	}
	return filepath.Join(appEnvPath, ".venv", "bin", packageName)
}

// getUVInterpreterPath returns the path to the venv's Python interpreter.
func getUVInterpreterPath(appEnvPath string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(appEnvPath, ".venv", "Scripts", "python.exe")
	}
	return filepath.Join(appEnvPath, ".venv", "bin", "python")
}

// uvVenvHealthy reports whether a UV app is fully installed: both the wrapper
// binary and the venv's Python interpreter must resolve. The interpreter is a
// symlink into UV_PYTHON_INSTALL_DIR; after a store cache restore onto a fresh
// runner it can dangle even though the wrapper script still exists. os.Stat
// follows symlinks, so a dangling interpreter symlink returns an error here and
// the app is treated as not installed (triggering a rebuild).
func uvVenvHealthy(appEnvPath, binPath string) bool {
	if !appReady(appEnvPath) {
		return false
	}
	if _, err := os.Stat(binPath); err != nil {
		return false
	}
	if _, err := os.Stat(getUVInterpreterPath(appEnvPath)); err != nil {
		return false
	}
	return true
}

// InstallUVApp installs a UV app if not already cached.
// If files is non-empty, writes them to the app directory before running uv.
// Safe for concurrent use from multiple goroutines.
func (rm *RuntimeManager) InstallUVApp(ctx context.Context, appName string, appConfig *binmanager.AppConfigUV, customEnv map[string]string, files map[string]string, archives map[string]*binmanager.ArchiveSpec) error {
	ctx, cancel, timeoutSec := newInstallContext(ctx)
	defer cancel()
	handled, dispatchErr := rm.dispatchAppInstall(ctx, appName, binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, RuntimeEnv: nil, Caches: nil, Links: nil, Prepare: nil, Uv: appConfig, Env: customEnv, Files: files, Archives: archives})
	if handled || dispatchErr != nil {
		return wrapInstallTimeout(dispatchErr, timeoutSec)
	}
	return wrapInstallTimeout(withRuntimeStoreLease(ctx, "UV app "+appName, func(storeCtx context.Context) error {
		return rm.installUVAppOnce(storeCtx, appName, appConfig, customEnv, files, archives)
	}), timeoutSec)
}

func (rm *RuntimeManager) installUVAppOnce(ctx context.Context, appName string, appConfig *binmanager.AppConfigUV, customEnv map[string]string, files map[string]string, archives map[string]*binmanager.ArchiveSpec) error {
	defer trace.Start(trace.CatInstall, "uv.installApp").EndWith(trace.A("app", appName))

	runtimeName, rc, err := rm.ResolveRuntime(appConfig.Runtime, config.RuntimeKindUV)
	if err != nil {
		return fmt.Errorf("failed to resolve runtime for %q: %w", appName, err)
	}

	appEnvPath, err := rm.GetAppPath(appName, config.RuntimeKindUV, uvVersionForHash(appConfig.Version, appConfig.RequiresPython), appConfig.Dependencies, lockFileHash(appConfig.LockFile), files, archives, runtimeName)
	if err != nil {
		return fmt.Errorf("failed to get app path: %w", err)
	}
	appEnvPath = lockWorkspaceDestination(ctx, appEnvPath)

	binPath := getUVBinaryPath(appEnvPath, appConfig.PackageName)

	_, releaseCheck, err := lockAppTarget(ctx, appEnvPath)
	if err != nil {
		return err
	}
	ready := uvVenvHealthy(appEnvPath, binPath)
	releaseCheck()
	if ready {
		log.Debug("UV app already installed", zap.String("app", appName), zap.String("path", binPath))
		return nil
	}

	// uv sync spawns a child process whose network cannot be cut; refuse
	// before touching the stale dir or starting the install.
	if err := httpx.GuardOffline("uv app install of " + appName); err != nil {
		return err
	}

	uvPath, err := rm.getRuntimePath(ctx, runtimeName)
	if err != nil {
		return fmt.Errorf("failed to get runtime path: %w", err)
	}
	pythonPath, err := rm.EnsurePython(ctx, runtimeName)
	if err != nil {
		return fmt.Errorf("ensure pinned Python for %q: %w", appName, err)
	}
	leaseCtx, releaseApp, err := lockAppTarget(ctx, appEnvPath)
	if err != nil {
		return err
	}
	defer releaseApp()
	ctx = leaseCtx
	if uvVenvHealthy(appEnvPath, binPath) {
		return nil
	}
	if _, err := os.Stat(appEnvPath); err == nil {
		if err := ForceRemoveAll(appEnvPath); err != nil {
			return fmt.Errorf("failed to remove stale app directory for %q: %w", appName, err)
		}
	}

	if err := os.MkdirAll(appEnvPath, 0o755); err != nil {
		return fmt.Errorf("failed to create app directory: %w", err)
	}

	cleanupOnError := true
	defer func() {
		if cleanupOnError {
			_ = os.RemoveAll(appEnvPath)
		}
	}()

	_, reservedEnv, err := rm.RuntimeOwnedEnvironment(runtimeName, rc, appEnvPath)
	if err != nil {
		return err
	}
	envVars := maps.Clone(mergeInstallEnv(reservedEnv, customEnv, appEnvPath))
	for key := range envVars {
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "UV_PYTHON") && key != "UV_PYTHON_INSTALL_DIR" || upper == "UV_CONFIG_FILE" || upper == "VIRTUAL_ENV" || upper == "CONDA_PREFIX" {
			delete(envVars, key)
		}
	}
	envVars["UV_PYTHON_DOWNLOADS"] = "never"
	if err := ensureUVRuntimeDataDirectories(reservedEnv); err != nil {
		return err
	}

	if len(files) > 0 || len(archives) > 0 {
		if err := binmanager.WriteAppFiles(ctx, appEnvPath, files, archives); err != nil {
			return fmt.Errorf("failed to write app files/archives for %q: %w", appName, err)
		}
	}

	reqPython := resolveRequiresPython(appConfig.RequiresPython)
	pyprojectTOML := buildPyprojectTOML(appConfig.PackageName, appConfig.Version, reqPython, appConfig.Dependencies)
	if err := os.WriteFile(filepath.Join(appEnvPath, "pyproject.toml"), []byte(pyprojectTOML), 0o644); err != nil {
		return fmt.Errorf("failed to write pyproject.toml for %q: %w", appName, err)
	}

	configPath, err := uvAppConfigPath(appEnvPath)
	if err != nil {
		return fmt.Errorf("app %q: %w", appName, err)
	}

	var window uvWindow
	if appConfig.LockFile != "" {
		lockContent, decErr := DecompressLockFile(appConfig.LockFile)
		if decErr != nil {
			return fmt.Errorf("failed to decompress lock file for %q: %w", appName, decErr)
		}
		lockFilePath := filepath.Join(appEnvPath, "uv.lock")
		if err := os.WriteFile(lockFilePath, []byte(lockContent), 0o644); err != nil {
			return fmt.Errorf("failed to write uv.lock for %q: %w", appName, err)
		}
		window, err = uvLockWindow(lockContent)
	} else {
		window, err = uvResolveWindow(configPath)
	}
	if err != nil {
		return fmt.Errorf("app %q: %w", appName, err)
	}

	args := append(buildUVInstallArgs(appConfig.LockFile, configPath, window), "--python", pythonPath)

	// Capture uv's combined output instead of inheriting the terminal so its
	// reporter never corrupts an active progress bar; surface it only on failure.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), uvPath, args...) //nolint:gosec // G204: uvPath comes from the trusted managed runtime store and args are built from validated config
	cmd.Dir = appEnvPath
	cmd.Env = buildEnvWithOverrides(withoutEnv(os.Environ(), uvAppInheritedOverride), envVars)

	packageSpec := appConfig.PackageName
	if appConfig.Version != "" {
		packageSpec += "==" + appConfig.Version
	}

	log.Debug("installing UV app",
		zap.String("app", appName),
		zap.String("package", packageSpec),
		zap.String("uv_path", uvPath),
	)

	// uv has no streaming progress format: its per-phase lines (Resolved/Prepared/
	// Installed N) go to stderr and feed a live spinner label, while the final
	// installed-package count is read from the --output-format=json summary on
	// stdout. On failure stderr (or the stdout summary) carries the error.
	sp := ui.Current().Spinner("Installing " + appName)
	rep := &uvReporter{resolved: 0, prepared: 0, sp: sp}
	stdout, stderr, err := runInstallCmdStreamingStderr(ctx, cmd, rep.line)
	if err != nil {
		sp.Fail()
		if stderr == "" {
			stderr = stdout
		}
		ui.Current().Errorln(stderr)
		if appConfig.LockFile == "" {
			if hint := uvReleaseAgeHint(stderr, window); hint != "" {
				return fmt.Errorf("failed to install UV app %q: %w\n%s", appName, err, hint)
			}
		}
		return fmt.Errorf("failed to install UV app %q: %w", appName, err)
	}

	if n := uvInstalledCount(stdout); n > 0 {
		sp.Done(fmt.Sprintf("Installed %s (%d packages)", appName, n))
	} else {
		sp.Done("Installed " + appName)
	}

	if err := markAppReady(appEnvPath); err != nil {
		return err
	}
	cleanupOnError = false
	return nil
}

// uvReporter turns uv's per-phase stderr lines ("Resolved/Prepared/Installed N
// packages") into a live spinner label. uv has no streaming machine-readable
// progress, so these human lines are the only live signal; they are matched
// defensively (a format change just yields a plain spinner, never an error).
type uvReporter struct {
	sp       *ui.Spinner
	resolved int
	prepared int
}

var uvPhaseRe = regexp.MustCompile(`^\s*(Resolved|Prepared|Installed)\s+(\d+)\s+package`)

func (r *uvReporter) line(s string) {
	m := uvPhaseRe.FindStringSubmatch(s)
	if m == nil {
		return
	}
	n, err := strconv.Atoi(m[2])
	if err != nil {
		return
	}
	switch m[1] {
	case "Resolved":
		r.resolved = n
	case "Prepared":
		r.prepared = n
	}
	r.sp.SetDetail(fmt.Sprintf("resolved %4d, prepared %4d", r.resolved, r.prepared))
}

// uvInstalledCount reads the number of newly installed packages from uv's
// --output-format=json summary (sync.changes with action "installed"). Returns
// 0 if the summary is missing or cannot be parsed.
func uvInstalledCount(stdout string) int {
	var summary struct {
		Sync struct {
			Changes []struct {
				Action string `json:"action"`
			} `json:"changes"`
		} `json:"sync"`
	}
	if json.Unmarshal([]byte(stdout), &summary) != nil {
		return 0
	}
	count := 0
	for _, c := range summary.Sync.Changes {
		if c.Action == "installed" {
			count++
		}
	}
	return count
}

// buildUVInstallArgs constructs the arguments for `uv sync` invocations.
//
// When a lockfile is present, --no-build is added so uv only installs
// pre-built wheels. This eliminates arbitrary code execution from setup.py
// or PEP 517 build backends during install. Trade-off: if a dependency has
// no wheel for the current platform, install fails — intentional for supply
// chain security; users must pre-resolve to wheel-available versions in
// their lockfile.
//
// Only the app's own uv.toml (configPath) is read, never a user- or
// system-level one: those could inject resolver settings, such as an index or
// an exclude-newer, into an install that has to be the same on every machine.
func buildUVInstallArgs(lockFile, configPath string, window uvWindow) []string {
	// --output-format=json emits a final machine-readable summary on stdout
	// (parsed for the installed-package count). uv's per-phase progress lines
	// still go to stderr and are streamed for a live spinner label.
	args := []string{"sync", "--output-format=json", "--no-install-project"}

	if configPath != "" {
		args = append(args, "--config-file", configPath)
	} else {
		args = append(args, "--no-config")
	}

	if lockFile != "" {
		args = append(args, "--locked", "--no-build")
	}

	args = append(args, window.args()...)

	return args
}

func escapeTOMLString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	s = strings.ReplaceAll(s, "\r", `\r`)
	return s
}

func resolveRequiresPython(appRequiresPython string) string {
	if appRequiresPython != "" {
		return appRequiresPython
	}
	return ">=3.12"
}

func uvVersionForHash(version, requiresPython string) string {
	return version + "\x00" + resolveRequiresPython(requiresPython)
}

func buildPyprojectTOML(packageName string, version string, requiresPython string, dependencies map[string]string) string {
	safeName := strings.ReplaceAll(strings.ReplaceAll(packageName, "@", ""), "/", "-")
	primary := packageName
	if version != "" {
		primary += "==" + version
	}
	pins := make([]string, 0, len(dependencies)+1)
	pins = append(pins, primary)
	for name, pin := range dependencies {
		pins = append(pins, name+"=="+pin)
	}
	slices.Sort(pins)
	var dependencyLines strings.Builder
	for i, pin := range pins {
		if i > 0 {
			dependencyLines.WriteString(",\n")
		}
		dependencyLines.WriteString("    \"")
		dependencyLines.WriteString(escapeTOMLString(pin))
		dependencyLines.WriteString("\"")
	}
	return fmt.Sprintf(`[project]
name = "datamitsu-%s"
version = "0.0.0"
requires-python = "%s"
dependencies = [
%s
]
`, escapeTOMLString(safeName), escapeTOMLString(requiresPython), dependencyLines.String())
}

// GetUVCommandInfo returns command info for running a uv-managed app.
func (rm *RuntimeManager) GetUVCommandInfo(appName string, appConfig *binmanager.AppConfigUV, files map[string]string, archives map[string]*binmanager.ArchiveSpec) (*binmanager.CommandInfo, error) {
	runtimeName, rc, err := rm.ResolveRuntime(appConfig.Runtime, config.RuntimeKindUV)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve runtime for %q: %w", appName, err)
	}

	appEnvPath, err := rm.GetAppPath(appName, config.RuntimeKindUV, uvVersionForHash(appConfig.Version, appConfig.RequiresPython), appConfig.Dependencies, lockFileHash(appConfig.LockFile), files, archives, runtimeName)
	if err != nil {
		return nil, fmt.Errorf("failed to get app path: %w", err)
	}

	binPath := getUVBinaryPath(appEnvPath, appConfig.PackageName)
	_, envVars, err := rm.RuntimeOwnedEnvironment(runtimeName, rc, appEnvPath)
	if err != nil {
		return nil, err
	}

	return &binmanager.CommandInfo{
		Args:           nil,
		Artifact:       "",
		ToolCacheDir:   "",
		ToolCacheSlots: nil,
		Type:           "uv",
		Command:        binPath,
		Env:            envVars,
		// The same pair uvVenvHealthy checks. The wrapper script alone survives a
		// store restore that lost the shared Python dir, and running it then fails
		// on a dangling `#!` line instead of reinstalling.
		RequiredPaths: []string{getUVInterpreterPath(appEnvPath), filepath.Join(appEnvPath, appReadyMarker)},
	}, nil
}

// mergeInstallEnv merges the app's user-defined env into the runtime's reserved
// env vars, expanding ${STORE}/${APP_DIR} placeholders in custom values against
// appDir. Reserved runtime keys take precedence — a user config can never
// override a key datamitsu sets (e.g. GOPATH, UV_CACHE_DIR, npm_config_*).
func mergeInstallEnv(reserved, custom map[string]string, appDir string) map[string]string {
	if len(custom) == 0 {
		return reserved
	}
	merged := make(map[string]string, len(reserved)+len(custom))
	for k, v := range custom {
		merged[k] = env.ExpandPlaceholders(v, appDir)
	}
	maps.Copy(merged, reserved)
	return merged
}

func withoutEnv(base []string, drop func(key string) bool) []string {
	kept := make([]string, 0, len(base))
	for _, e := range base {
		if key, _, _ := strings.Cut(e, "="); drop(key) {
			continue
		}
		kept = append(kept, e)
	}
	return kept
}

func buildEnvWithOverrides(base []string, overrides map[string]string) []string {
	env := make([]string, 0, len(base)+len(overrides))
	env = append(env, base...)

	keyToIdx := make(map[string]int, len(env))
	for i, e := range env {
		if j := strings.IndexByte(e, '='); j > 0 {
			keyToIdx[e[:j]] = i
		}
	}

	for key, value := range overrides {
		envVar := fmt.Sprintf("%s=%s", key, value)
		if idx, ok := keyToIdx[key]; ok {
			env[idx] = envVar
		} else {
			keyToIdx[key] = len(env)
			env = append(env, envVar)
		}
	}

	return env
}

func uvAppInheritedOverride(key string) bool {
	return uvInheritedOverride(key) || strings.HasPrefix(strings.ToUpper(key), "UV_PYTHON")
}
