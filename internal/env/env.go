// Package env centralizes typed access to datamitsu's environment variables and
// derived cache, store, and runtime paths.
package env

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/datamitsu/datamitsu/internal/ldflags"

	"go.uber.org/zap/zapcore"
)

// Path retains the caller's executable search path when adding runtime-owned entries.
func Path() string { return os.Getenv("PATH") }

// GitDiscoveryAcrossFilesystem reports whether Git may discover a working tree above a mount point.
func GitDiscoveryAcrossFilesystem() bool {
	raw := os.Getenv("GIT_DISCOVERY_ACROSS_FILESYSTEM")
	switch strings.ToLower(raw) {
	case "true", "yes", "on":
		return true
	default:
		n, err := strconv.ParseInt(raw, 0, 32)
		return err == nil && n != 0
	}
}

func getBasePath() string {
	var base string
	if dir := os.Getenv(cacheDir.Name); dir != "" {
		base = dir
	} else if dir := os.Getenv("XDG_CACHE_HOME"); dir != "" {
		base = filepath.Join(dir, ldflags.PackageName)
	} else if homeDir, err := os.UserHomeDir(); err == nil {
		base = filepath.Join(homeDir, ".cache", ldflags.PackageName)
	} else if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
		base = filepath.Join(dir, ldflags.PackageName)
	} else {
		base = filepath.Join(os.TempDir(), ldflags.PackageName+"-cache")
	}
	absolute, err := filepath.Abs(base)
	if err != nil {
		return base
	}
	return absolute
}

// ConfigHome returns the XDG base directory for user configuration:
// $XDG_CONFIG_HOME when set, otherwise ~/.config. It is "" when neither is
// known.
func ConfigHome() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return dir
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(homeDir, ".config")
}

// GetCacheBaseDir returns the cache base directory itself ({base}) — the
// parent of both cache/ and store/. A child process that must see the same
// store as this one (a prepare step launching a nested datamitsu) gets this
// value, not GetCachePath(): DATAMITSU_CACHE_DIR names the base.
func GetCacheBaseDir() string {
	return getBasePath()
}

// BindCacheBase sets the cache base for this process and its children.
func BindCacheBase(base string) error {
	if err := os.Setenv(cacheDir.Name, base); err != nil {
		return fmt.Errorf("bind cache base: %w", err)
	}
	return nil
}

// GetCachePath returns the cache directory ({base}/cache) for ephemeral data.
func GetCachePath() string {
	return filepath.Join(getBasePath(), "cache")
}

// GetStorePath returns the store directory ({base}/store) for downloaded artifacts.
func GetStorePath() string {
	return filepath.Join(getBasePath(), "store")
}

// GetBinPath returns the directory holding managed binary symlinks ({store}/.bin).
func GetBinPath() string {
	return filepath.Join(GetStorePath(), ".bin")
}

// GetDependencyPathRoot returns the directory holding the per-app PATH directories that expose
// an app's binary dependencies under their app names ({store}/.dependency-path).
func GetDependencyPathRoot() string {
	return filepath.Join(GetStorePath(), ".dependency-path")
}

// GetParsersPath returns the directory holding downloaded WASM parser modules
// ({store}/.parsers), or the DATAMITSU_PARSERS_DIR override when set.
func GetParsersPath() string {
	if dir := os.Getenv(parsersDir.Name); dir != "" {
		return dir
	}
	return filepath.Join(GetStorePath(), ".parsers")
}

// GetLogLevel returns log level from environment variable
// Returns WarnLevel on parse error (matching the default)
func GetLogLevel() zapcore.Level {
	levelStr := logLevel.DefaultValue
	if envLevel := os.Getenv(logLevel.Name); envLevel != "" {
		levelStr = envLevel
	}

	var level zapcore.Level
	if err := level.UnmarshalText([]byte(levelStr)); err != nil {
		return zapcore.WarnLevel
	}
	return level
}

// GetLogFormat returns the status output format ("console" or "jsonl").
// Unknown values fall back to the default ("console") rather than erroring, so a
// stray value never breaks output or the byte-stable CLI golden contract.
func GetLogFormat() string {
	value := logFormat.DefaultValue
	if envValue := os.Getenv(logFormat.Name); envValue != "" {
		value = strings.ToLower(strings.TrimSpace(envValue))
	}
	switch value {
	case "console", "jsonl":
		return value
	default:
		return logFormat.DefaultValue
	}
}

// GetLspFormatWidenTo returns the editor's format-on-save widening policy.
// Editors that send no initializationOptions — which is every shipped client
// today — fall back to this.
func GetLspFormatWidenTo() string {
	if v := os.Getenv(lspFormatWidenTo.Name); v != "" {
		return v
	}
	return lspFormatWidenTo.DefaultValue
}

// MaxLspFormatTimeoutMs is the longest format-on-save watchdog a time.Duration
// holds: past it the limit wraps to a negative or near-zero duration.
const MaxLspFormatTimeoutMs = int64(math.MaxInt64 / time.Millisecond)

// GetLspFormatTimeoutMs returns the format-on-save watchdog in milliseconds.
// Zero disables it. Returns the default on parse error, a negative value or one
// above MaxLspFormatTimeoutMs.
func GetLspFormatTimeoutMs() int {
	valueStr := lspFormatTimeoutMs.DefaultValue
	if envValue := os.Getenv(lspFormatTimeoutMs.Name); envValue != "" {
		valueStr = envValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil || value < 0 || int64(value) > MaxLspFormatTimeoutMs {
		defaultValue, _ := strconv.Atoi(lspFormatTimeoutMs.DefaultValue)
		return defaultValue
	}
	return value
}

// GetUnitCacheTTLMinutes returns how long a unit-level verdict stays trusted.
// Zero disables the verdict cache. Returns the default on parse error.
func GetUnitCacheTTLMinutes() int {
	valueStr := unitCacheTTLMinutes.DefaultValue
	if envValue := os.Getenv(unitCacheTTLMinutes.Name); envValue != "" {
		valueStr = envValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil || value < 0 {
		defaultValue, _ := strconv.Atoi(unitCacheTTLMinutes.DefaultValue)
		return defaultValue
	}
	return value
}

// GetMaxCommandLength returns maximum command line length for batching
// Returns default value on parse error
func GetMaxCommandLength() int {
	valueStr := maxCmdLength.DefaultValue
	if envValue := os.Getenv(maxCmdLength.Name); envValue != "" {
		valueStr = envValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil || value <= 0 {
		defaultValue, _ := strconv.Atoi(maxCmdLength.DefaultValue)
		return defaultValue
	}
	return value
}

// GetMaxErrorCommandDisplay returns maximum command length for error display
// Returns default value on parse error
func GetMaxErrorCommandDisplay() int {
	valueStr := maxErrorCommandDisplay.DefaultValue
	if envValue := os.Getenv(maxErrorCommandDisplay.Name); envValue != "" {
		valueStr = envValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil || value <= 0 {
		defaultValue, _ := strconv.Atoi(maxErrorCommandDisplay.DefaultValue)
		return defaultValue
	}
	return value
}

// GetMaxParallelWorkers returns maximum number of parallel workers
// Returns default value on parse error
func GetMaxParallelWorkers() int {
	valueStr := maxParallelWorkers.DefaultValue
	if envValue := os.Getenv(maxParallelWorkers.Name); envValue != "" {
		valueStr = envValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil || value <= 0 {
		defaultValue, _ := strconv.Atoi(maxParallelWorkers.DefaultValue)
		return defaultValue
	}
	return value
}

// IsTimingsEnabled returns true if detailed timing display mode is enabled
func IsTimingsEnabled() bool {
	valueStr := timings.DefaultValue
	if envValue := os.Getenv(timings.Name); envValue != "" {
		valueStr = envValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil {
		return false
	}
	return value == 1
}

// IsStartupTimingsEnabled returns true if per-phase startup instrumentation
// (config load, engine construction, type stripping, git-root lookup) should be
// recorded and reported. It is separate from IsTimingsEnabled, which covers the
// planner/runner stages: startup phases are measured before any command handler
// runs and are reported to stderr rather than the timing table.
func IsStartupTimingsEnabled() bool {
	valueStr := startupTimings.DefaultValue
	if envValue := os.Getenv(startupTimings.Name); envValue != "" {
		valueStr = envValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil {
		return false
	}
	return value == 1
}

// IsTraceEnabled returns true if the full execution trace should be recorded.
//
// It is the deepest of the three instrumentation switches: IsTimingsEnabled
// reports a fixed set of planner/runner stages, IsStartupTimingsEnabled reports
// aggregated config-load phases, and this one records every span and counter the
// code declares, writes them to a file and prints a summary. Independent of both
// — any combination may be on.
func IsTraceEnabled() bool {
	valueStr := trace.DefaultValue
	if envValue := os.Getenv(trace.Name); envValue != "" {
		valueStr = envValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil {
		return false
	}
	return value == 1
}

// GetTracePath returns the directory execution traces are written to: the
// DATAMITSU_TRACE_DIR override, else {cache}/traces.
func GetTracePath() string {
	if dir := os.Getenv(traceDir.Name); dir != "" {
		return dir
	}
	return filepath.Join(GetCachePath(), "traces")
}

// IsForceGitSubprocessEnabled returns true if git-root discovery must go
// through the git subprocess instead of the pure-Go filesystem walk. It is the
// documented escape hatch for a repository layout the walk refuses to answer
// for incorrectly rather than not at all — the walk already falls back on
// anything it does not recognise.
func IsForceGitSubprocessEnabled() bool {
	valueStr := forceGitSubprocess.DefaultValue
	if envValue := os.Getenv(forceGitSubprocess.Name); envValue != "" {
		valueStr = envValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil {
		return false
	}
	return value == 1
}

// GetConcurrency returns number of concurrent binary downloads
// Returns default value on parse error
func GetConcurrency() int {
	valueStr := concurrency.DefaultValue
	if envValue := os.Getenv(concurrency.Name); envValue != "" {
		valueStr = envValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil || value <= 0 {
		defaultValue, _ := strconv.Atoi(concurrency.DefaultValue)
		return defaultValue
	}
	return value
}

// InstallTimeoutSeconds returns the per-app install timeout in seconds.
// 0 is a valid value meaning "disabled" (no deadline).
// Negative or invalid values fall back to the default.
func InstallTimeoutSeconds() int {
	valueStr := installTimeout.DefaultValue
	if envValue := os.Getenv(installTimeout.Name); envValue != "" {
		valueStr = envValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil || value < 0 {
		defaultValue, _ := strconv.Atoi(installTimeout.DefaultValue)
		return defaultValue
	}
	return value
}

// MinimumReleaseAgeMinutes returns the minimum release age in minutes.
// 0 is a valid value meaning "disabled" (no age filtering).
// Negative or invalid values fall back to the default.
func MinimumReleaseAgeMinutes() int {
	valueStr := minimumReleaseAge.DefaultValue
	if envValue := os.Getenv(minimumReleaseAge.Name); envValue != "" {
		valueStr = envValue
	}

	value, err := strconv.Atoi(valueStr)
	if err != nil || value < 0 {
		defaultValue, _ := strconv.Atoi(minimumReleaseAge.DefaultValue)
		return defaultValue
	}
	return value
}

// InstallChild reports whether this process is an installer or prepare child.
func InstallChild() bool { return os.Getenv(installChild.Name) != "" }

// RejectInstallChild prevents installer/prepare subprocesses from recursively
// provisioning or clearing the store while their parent owns its lease.
func RejectInstallChild(_ string) error {
	if InstallChild() {
		return errors.New("datamitsu provisioning is not allowed inside an installer or prepare subprocess")
	}
	return nil
}

// WithInstallChild replaces any inherited install-child marker with the
// private marker used by installer and prepare subprocesses.
func WithInstallChild(values []string) []string {
	result := make([]string, 0, len(values)+1)
	for _, value := range values {
		name, _, _ := strings.Cut(value, "=")
		if name != installChild.Name {
			result = append(result, value)
		}
	}
	return append(result, installChild.Name+"=1")
}

// NoSponsor returns true if sponsor messages should be suppressed
func NoSponsor() bool {
	return os.Getenv(noSponsor.Name) != ""
}

// IsCI returns true if running in CI environment
// Checks for non-empty CI environment variable (standard across CI systems)
func IsCI() bool {
	return os.Getenv("CI") != ""
}

// GetBinaryCommandOverride returns custom binary command path override
// Returns empty string if not set
func GetBinaryCommandOverride() string {
	return os.Getenv(binaryCommandOverride.Name)
}

// GetOCIRegistry returns the OCI registry host used to resolve base image
// digests for generated Dockerfiles. Defaults to "ghcr.io" when unset.
func GetOCIRegistry() string {
	if value := os.Getenv(ociRegistry.Name); value != "" {
		return value
	}
	return ociRegistry.DefaultValue
}

// Offline returns true when all network access must be refused. Offline is
// orthogonal to OCI seeding: the store must be seeded separately while online.
func Offline() bool {
	return os.Getenv(offline.Name) != ""
}

// OfflineVarName returns the offline env var name for user-facing messages.
func OfflineVarName() string {
	return offline.Name
}

// NoOCI returns true if OCI bundle store seeding is disabled.
func NoOCI() bool {
	return os.Getenv(noOCI.Name) != ""
}

// ConfigCacheEnabled reports whether an evaluated config chain may be served
// from and written to the on-disk config-evaluation cache. It defaults to on;
// only an explicitly falsy value turns it off, so a typo degrades to caching
// rather than to a silent 30 ms tax on every invocation.
func ConfigCacheEnabled() bool {
	value := os.Getenv(configCache.Name)
	if value == "" {
		value = configCache.DefaultValue
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "0", "false", "off", "no":
		return false
	default:
		return true
	}
}

// FailFast reports whether a failing tool stops a fix, lint or check run, and
// whether DATAMITSU_FAIL_FAST decided it. The variable takes true or 1 and false
// or 0, case-insensitive; unset, empty or any other value yields the default
// with set false. CheckFailFast tells an invalid value apart from an unset one.
func FailFast() (value, set bool) {
	if v, ok := parseFailFast(os.Getenv(failFast.Name)); ok {
		return v, true
	}
	v, _ := parseFailFast(failFast.DefaultValue)
	return v, false
}

// CheckFailFast returns an error naming DATAMITSU_FAIL_FAST when it holds a
// value FailFast does not accept. The command layer turns it into a usage error;
// FailFast itself falls back to the default, as every getter here does.
func CheckFailFast() error {
	raw := os.Getenv(failFast.Name)
	if raw == "" {
		return nil
	}
	if _, ok := parseFailFast(raw); ok {
		return nil
	}
	return fmt.Errorf("invalid %s value: %q (must be true, false, 1 or 0)", failFast.Name, raw)
}

func parseFailFast(raw string) (value, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1":
		return true, true
	case "false", "0":
		return false, true
	}
	return false, false
}

// FailOn returns DATAMITSU_FAIL_ON exactly as set, "" when unset. It has no
// fallback: a mistyped threshold must be refused, never read as the default
// that gates less, so the command layer validates it and exits 2 on a value
// that is not a level.
func FailOn() string {
	return os.Getenv(failOn.Name)
}

// Report returns DATAMITSU_REPORT exactly as set, "" when unset: the reports a
// fix, lint or check run writes, as comma-separated format=path pairs. It has
// no fallback — a report asked for and silently not written is what the
// variable exists to prevent — so the command layer parses it and exits 2 on a
// value it cannot read.
func Report() string {
	return os.Getenv(report.Name)
}

// AllowPartial returns DATAMITSU_ALLOW_PARTIAL exactly as set, "" when unset.
// The command layer reads it as true, 1, false or 0 and exits 2 on anything
// else: a mistyped value must not decide silently whether a narrowed run's
// report is written.
func AllowPartial() string {
	return os.Getenv(allowPartial.Name)
}

// Events returns DATAMITSU_EVENTS exactly as set, "" when unset. The command
// layer accepts diagnostics=reported and diagnostics=all and exits 2 on
// anything else.
func Events() string {
	return os.Getenv(events.Name)
}

// Annotations returns DATAMITSU_ANNOTATIONS exactly as set, "" when unset. The
// command layer accepts auto, github and off and exits 2 on anything else: a
// mistyped mode must not silently print, or silently not print, annotations.
func Annotations() string {
	return os.Getenv(annotations.Name)
}

// Output returns DATAMITSU_OUTPUT exactly as set, "" when unset. The command
// layer accepts human and agent and exits 2 on anything else.
func Output() string {
	return os.Getenv(output.Name)
}

// ParseBool reads the boolean spelling datamitsu's variables accept: true or
// 1, false or 0, case-insensitive and trimmed.
func ParseBool(raw string) (value, ok bool) {
	return parseFailFast(raw)
}

// sourceDateEpoch is the reproducible-builds convention naming the time an
// artifact is stamped with.
const sourceDateEpoch = "SOURCE_DATE_EPOCH"

// SourceDateEpoch returns SOURCE_DATE_EPOCH as a UTC time, and whether it held
// a whole number of seconds since the Unix epoch. Unset or invalid leaves the
// clock to decide.
func SourceDateEpoch() (time.Time, bool) {
	raw := strings.TrimSpace(os.Getenv(sourceDateEpoch))
	if raw == "" {
		return time.Time{}, false
	}
	secs, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || secs < 0 {
		return time.Time{}, false
	}
	return time.Unix(secs, 0).UTC(), true
}

// NoParse reports whether a failure shows the tools' raw output instead of
// their parsed findings — the env twin of the --no-parse flag. Parsing itself
// still runs.
func NoParse() bool {
	return os.Getenv(noParse.Name) != ""
}

// MaxParseInputBytes is how many bytes of each output stream of one tool
// process a parser reads. It takes a positive integer; unset or any other
// value yields the default, and CheckParseCaps tells an invalid value apart.
func MaxParseInputBytes() int {
	return positiveInt(maxParseInputBytes)
}

// MaxFindingsPerProcess is how many findings are kept from the output of one
// tool process. It takes a positive integer; unset or any other value yields
// the default, and CheckParseCaps tells an invalid value apart.
func MaxFindingsPerProcess() int {
	return positiveInt(maxFindingsPerProcess)
}

// CheckParseCaps returns an error naming the first of
// DATAMITSU_MAX_PARSE_INPUT_BYTES and DATAMITSU_MAX_FINDINGS_PER_PROCESS that
// holds a value other than a positive integer. The command layer turns it into
// a usage error.
func CheckParseCaps() error {
	for _, v := range []envVar{maxParseInputBytes, maxFindingsPerProcess} {
		raw := os.Getenv(v.Name)
		if raw == "" {
			continue
		}
		if _, ok := parsePositiveInt(raw); !ok {
			return fmt.Errorf("invalid %s value: %q (must be a positive integer)", v.Name, raw)
		}
	}
	return nil
}

func positiveInt(v envVar) int {
	if n, ok := parsePositiveInt(os.Getenv(v.Name)); ok {
		return n
	}
	n, _ := parsePositiveInt(v.DefaultValue)
	return n
}

func parsePositiveInt(raw string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// LibcOverride returns the raw DATAMITSU_LIBC value ("" when unset). The
// target package validates it (glibc/musl) and applies it to host detection.
func LibcOverride() string {
	return os.Getenv(libcOverride.Name)
}

// SourceRootVarName returns the name of the variable an activated shell carries
// the source-mode git root in, so the shell renderer does not have to rebuild it
// from ldflags.PackageName.
func SourceRootVarName() string {
	return sourceRoot.Name
}

// SourceFarmVarName returns the name of the variable an activated shell carries
// the source-mode farm directory in.
func SourceFarmVarName() string {
	return sourceFarm.Name
}

// SourceFarmConfigVarName returns the name of the variable an activated shell
// carries the config chain of an explicit-config farm in. A farm with no git
// root has nothing to put in SourceRootVarName, and this is what names it
// instead.
func SourceFarmConfigVarName() string {
	return sourceFarmConfig.Name
}

// SourceQuietVarName names the private marker exported by source activation.
func SourceQuietVarName() string {
	return sourceQuiet.Name
}

// SourceQuietForFarm reports whether automatic refresh output is quiet for dir.
func SourceQuietForFarm(dir string) bool {
	value := os.Getenv(sourceQuiet.Name)
	return value != "" && filepath.Clean(value) == filepath.Clean(dir)
}
