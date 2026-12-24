package cmd

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	zerovalue_time "time"

	"github.com/datamitsu/datamitsu/internal/binmanager"
	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/syslist"
	"github.com/datamitsu/datamitsu/internal/verifycache"
)

func TestNormalizeVersion(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"2.7.2", "2.7.2"},
		{"v2.7.2", "2.7.2"},
		{"v1.0.0-rc1", "1.0.0"},
		{"v1.0.0-alpha", "1.0.0"},
		{"v1.0.0-alpha2", "1.0.0"},
		{"v1.0.0-beta", "1.0.0"},
		{"v1.0.0-beta3", "1.0.0"},
		{"1.2.3-rc", "1.2.3"},
		{"", ""},
		{"v", ""},
		{"1.0", "1.0"},
		{"1.0.0.1", "1.0.0.1"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := normalizeVersion(tt.input)
			if got != tt.expected {
				t.Errorf("normalizeVersion(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestExtractVersion(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "simple version",
			input:    "golangci-lint has version 2.7.2",
			expected: "2.7.2",
		},
		{
			name:     "version with v prefix in output",
			input:    "hadolint v2.12.0",
			expected: "2.12.0",
		},
		{
			name:     "version at start",
			input:    "1.38.0 installed from source",
			expected: "1.38.0",
		},
		{
			name:     "multiline output",
			input:    "cspell\nVersion: 9.7.0\nSome other info",
			expected: "9.7.0",
		},
		{
			name:     "no version found",
			input:    "no version info here",
			expected: "",
		},
		{
			name:     "version with four parts",
			input:    "tool version 1.2.3.4",
			expected: "1.2.3.4",
		},
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
		{
			name:     "version only two parts",
			input:    "version 1.0",
			expected: "1.0",
		},
		{
			name:     "version with trailing dot",
			input:    "version 1.2.3.",
			expected: "1.2.3",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractVersion(tt.input)
			if got != tt.expected {
				t.Errorf("extractVersion(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestEvaluateVersionCheck(t *testing.T) {
	tests := []struct {
		name       string
		expected   string
		output     string
		wantStatus string
		wantActual string
	}{
		// Release-tag prefixes/suffixes on the expected value must not mismatch
		// when the tool reports exactly the tagged version.
		{"jq tag prefix", "jq-1.8.2", "jq-1.8.2", "ok", "1.8.2"},
		{"lychee tag prefix", "lychee-v0.24.2", "lychee 0.24.2", "ok", "0.24.2"},
		{"tsgo dev suffix", "7.0.0-dev.20260421.2", "Version 7.0.0-dev.20260421.2", "ok", "7.0.0"},
		// Multi-line output whose first token is an unrelated toolchain version:
		// the expected version must be matched against any token.
		{"govulncheck scanner line", "v1.3.0", "Go: go1.26.4\nScanner: govulncheck@v1.3.0\nDB: https://vuln.go.dev", "ok", "1.3.0"},
		// Genuine mismatch: the tool reports a different version entirely.
		{"harper genuine mismatch", "v2.6.0", "harper-cli 0.1.0", "mismatch", "0.1.0"},
		// Existing behaviour preserved.
		{"clean match", "2.7.2", "golangci-lint has version 2.7.2", "ok", "2.7.2"},
		{"empty expected skips", "", "anything 9.9.9", "ok", "9.9.9"},
		{"no token in output", "1.2.3", "no version here", "parse_failed", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, actual := evaluateVersionCheck(tt.expected, tt.output)
			if status != tt.wantStatus || actual != tt.wantActual {
				t.Errorf("evaluateVersionCheck(%q, %q) = (%q, %q), want (%q, %q)",
					tt.expected, tt.output, status, actual, tt.wantStatus, tt.wantActual)
			}
		})
	}
}

func TestGetAppVersion(t *testing.T) {
	tests := []struct {
		name     string
		app      binmanager.App
		expected string
	}{
		{
			name:     "binary app",
			app:      binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Bun: nil, Uv: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Binary: &binmanager.AppConfigBinary{Binaries: nil, Version: "1.2.3"}},
			expected: "1.2.3",
		},
		{
			name:     "uv app",
			app:      binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Uv: &binmanager.AppConfigUV{Dependencies: nil, PackageName: "", Runtime: "", LockFile: "", RequiresPython: "", Version: "2.0.0"}},
			expected: "2.0.0",
		},
		{
			name:     "node app",
			app:      binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Node: &binmanager.AppConfigNode{PackageName: "", BinPath: "", Runtime: "", LockFile: "", Dependencies: nil, Version: "3.1.0"}},
			expected: "3.1.0",
		},
		{
			name:     "jvm app",
			app:      binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Node: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Jvm: &binmanager.AppConfigJVM{JarURL: "", JarHash: "", Runtime: "", MainClass: "", Version: "7.20.0"}},
			expected: "7.20.0",
		},
		{
			name:     "go app",
			app:      binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Node: nil, Jvm: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Go: &binmanager.AppConfigGo{PackageName: "", Runtime: "", LockFile: "", Version: "v1.3.0"}},
			expected: "v1.3.0",
		},
		{
			name:     "shell app",
			app:      binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Node: nil, Jvm: nil, Go: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Shell: &binmanager.AppConfigShell{Args: nil, Name: "echo"}},
			expected: "",
		},
		{
			name:     "empty app",
			app:      binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil},
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getAppVersion(tt.app)
			if got != tt.expected {
				t.Errorf("getAppVersion() = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestComputeSummary(t *testing.T) {
	tests := []struct {
		name              string
		binaryResults     []binaryVerifyResult
		runtimeResults    []runtimeVerifyResult
		runtimeAppResults []runtimeAppResult
		versionResults    []versionCheckResult
		expected          jsonSummary
	}{
		{
			binaryResults:     nil,
			runtimeResults:    nil,
			runtimeAppResults: nil,
			versionResults:    nil,
			name:              "empty inputs",
			expected:          jsonSummary{BinaryDownloads: jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0}, RuntimeDownloads: jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0}, RuntimeInstalls: jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0}, BundleInstalls: jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0}, VersionChecks: jsonCountVersionChecks{Ok: 0, Mismatch: 0, Skipped: 0, ExecFailed: 0, ParseFailed: 0, Cached: 0}},
		},
		{
			name: "all ok",
			binaryResults: []binaryVerifyResult{
				{Version: "", Os: "", Arch: "", Libc: "", ErrorMsg: "", AppName: "a", Status: "ok"},
				{Version: "", Os: "", Arch: "", Libc: "", ErrorMsg: "", AppName: "b", Status: "ok"},
			},
			runtimeResults: []runtimeVerifyResult{
				{Os: "", Arch: "", Libc: "", ErrorMsg: "", RuntimeName: "uv", Status: "ok"},
			},
			runtimeAppResults: []runtimeAppResult{
				{Kind: "", Version: "", ErrorMsg: "", AppName: "c", Status: "ok"},
			},
			versionResults: []versionCheckResult{
				{Args: nil, Expected: "", Actual: "", ErrorMsg: "", AppName: "a", Status: "ok"},
				{Args: nil, Expected: "", Actual: "", ErrorMsg: "", AppName: "b", Status: "ok"},
			},
			expected: jsonSummary{
				BundleInstalls:   jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0},
				BinaryDownloads:  jsonCountOkFailed{Failed: 0, Cached: 0, Ok: 2},
				RuntimeDownloads: jsonCountOkFailed{Failed: 0, Cached: 0, Ok: 1},
				RuntimeInstalls:  jsonCountOkFailed{Failed: 0, Cached: 0, Ok: 1},
				VersionChecks:    jsonCountVersionChecks{Mismatch: 0, Skipped: 0, ExecFailed: 0, ParseFailed: 0, Cached: 0, Ok: 2},
			},
		},
		{
			name: "mixed statuses",
			binaryResults: []binaryVerifyResult{
				{Version: "", Os: "", Arch: "", Libc: "", ErrorMsg: "", AppName: "a", Status: "ok"},
				{Version: "", Os: "", Arch: "", Libc: "", ErrorMsg: "", AppName: "b", Status: "failed"},
			},
			runtimeResults: []runtimeVerifyResult{
				{Os: "", Arch: "", Libc: "", ErrorMsg: "", RuntimeName: "uv", Status: "failed"},
			},
			runtimeAppResults: []runtimeAppResult{
				{Kind: "", Version: "", ErrorMsg: "", AppName: "c", Status: "ok"},
				{Kind: "", Version: "", ErrorMsg: "", AppName: "d", Status: "failed"},
			},
			versionResults: []versionCheckResult{
				{Args: nil, Expected: "", Actual: "", ErrorMsg: "", AppName: "a", Status: "ok"},
				{Args: nil, Expected: "", Actual: "", ErrorMsg: "", AppName: "b", Status: "mismatch"},
				{Args: nil, Expected: "", Actual: "", ErrorMsg: "", AppName: "c", Status: "skipped"},
				{Args: nil, Expected: "", Actual: "", ErrorMsg: "", AppName: "d", Status: "exec_failed"},
				{Args: nil, Expected: "", Actual: "", ErrorMsg: "", AppName: "e", Status: "parse_failed"},
			},
			expected: jsonSummary{
				BundleInstalls:   jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0},
				BinaryDownloads:  jsonCountOkFailed{Cached: 0, Ok: 1, Failed: 1},
				RuntimeDownloads: jsonCountOkFailed{Ok: 0, Cached: 0, Failed: 1},
				RuntimeInstalls:  jsonCountOkFailed{Cached: 0, Ok: 1, Failed: 1},
				VersionChecks:    jsonCountVersionChecks{Cached: 0, Ok: 1, Mismatch: 1, Skipped: 1, ExecFailed: 1, ParseFailed: 1},
			},
		},
		{
			runtimeResults:    nil,
			runtimeAppResults: nil,
			name:              "nil version results",
			binaryResults: []binaryVerifyResult{
				{Version: "", Os: "", Arch: "", Libc: "", ErrorMsg: "", AppName: "a", Status: "ok"},
			},
			versionResults: nil,
			expected: jsonSummary{
				RuntimeDownloads: jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0},
				RuntimeInstalls:  jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0},
				BundleInstalls:   jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0},
				VersionChecks:    jsonCountVersionChecks{Ok: 0, Mismatch: 0, Skipped: 0, ExecFailed: 0, ParseFailed: 0, Cached: 0},
				BinaryDownloads:  jsonCountOkFailed{Failed: 0, Cached: 0, Ok: 1},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := computeSummary(tt.binaryResults, tt.runtimeResults, tt.runtimeAppResults, nil, tt.versionResults)
			if got != tt.expected {
				t.Errorf("computeSummary() =\n  %+v\nwant\n  %+v", got, tt.expected)
			}
		})
	}
}

func TestBuildJSONOutput(t *testing.T) {
	binaryResults := []binaryVerifyResult{
		{Libc: "", ErrorMsg: "", AppName: "tool-b", Version: "1.0", Os: syslist.OsTypeLinux, Arch: syslist.ArchTypeAmd64, Status: "ok"},
		{Libc: "", ErrorMsg: "", AppName: "tool-a", Version: "2.0", Os: syslist.OsTypeLinux, Arch: syslist.ArchTypeAmd64, Status: "ok"},
		{Libc: "", AppName: "tool-a", Version: "2.0", Os: syslist.OsTypeDarwin, Arch: syslist.ArchTypeArm64, Status: "failed", ErrorMsg: "hash mismatch"},
	}
	runtimeResults := []runtimeVerifyResult{
		{Libc: "", ErrorMsg: "", RuntimeName: "uv", Os: syslist.OsTypeLinux, Arch: syslist.ArchTypeAmd64, Status: "ok"},
	}
	runtimeAppResults := []runtimeAppResult{
		{ErrorMsg: "", AppName: "yamllint", Kind: "uv", Version: "1.0", Status: "ok"},
	}
	versionResults := []versionCheckResult{
		{ErrorMsg: "", AppName: "tool-a", Args: []string{"--version"}, Expected: "2.0", Actual: "2.0", Status: "ok"},
	}
	summary := computeSummary(binaryResults, runtimeResults, runtimeAppResults, nil, versionResults)

	output := buildJSONOutput("linux", "amd64", binaryResults, runtimeResults, runtimeAppResults, nil, versionResults, summary, "failed")

	if output.CurrentPlatform.Os != "linux" || output.CurrentPlatform.Arch != "amd64" {
		t.Errorf("unexpected platform: %+v", output.CurrentPlatform)
	}
	if output.OverallStatus != "failed" {
		t.Errorf("expected overallStatus 'failed', got %q", output.OverallStatus)
	}
	if len(output.BinaryApps) != 2 {
		t.Fatalf("expected 2 binary apps, got %d", len(output.BinaryApps))
	}
	if output.BinaryApps[0].Name != "tool-a" {
		t.Errorf("expected first binary app 'tool-a', got %q", output.BinaryApps[0].Name)
	}
	if len(output.BinaryApps[0].Platforms) != 2 {
		t.Errorf("expected 2 platforms for tool-a, got %d", len(output.BinaryApps[0].Platforms))
	}
	if output.BinaryApps[1].Name != "tool-b" {
		t.Errorf("expected second binary app 'tool-b', got %q", output.BinaryApps[1].Name)
	}
	if len(output.ManagedRuntimes) != 1 {
		t.Errorf("expected 1 managed runtime, got %d", len(output.ManagedRuntimes))
	}
	if len(output.RuntimeApps) != 1 {
		t.Errorf("expected 1 runtime app, got %d", len(output.RuntimeApps))
	}
	if len(output.VersionChecks) != 1 {
		t.Errorf("expected 1 version check, got %d", len(output.VersionChecks))
	}
}

func TestFilterSkippedBinaryJobs(t *testing.T) {
	binaryPath := "bin/tool"
	jobs := []binaryVerifyJob{
		{
			libc:    "",
			appName: "tool-a",
			version: "1.0",
			os:      syslist.OsTypeLinux,
			arch:    syslist.ArchTypeAmd64,
			info:    binmanager.BinaryOsArchInfo{Auth: nil, ExtractDir: false, URL: "https://example.com/a", Hash: "abc", ContentType: "tar.gz", BinaryPath: &binaryPath},
		},
		{
			libc:    "",
			appName: "tool-b",
			version: "2.0",
			os:      syslist.OsTypeLinux,
			arch:    syslist.ArchTypeAmd64,
			info:    binmanager.BinaryOsArchInfo{Auth: nil, ExtractDir: false, URL: "https://example.com/b", Hash: "def", ContentType: "tar.gz", BinaryPath: &binaryPath},
		},
		{
			libc:    "",
			appName: "tool-c",
			version: "3.0",
			os:      syslist.OsTypeDarwin,
			arch:    syslist.ArchTypeArm64,
			info:    binmanager.BinaryOsArchInfo{Auth: nil, BinaryPath: nil, ExtractDir: false, URL: "https://example.com/c", Hash: "ghi", ContentType: "tar.gz"},
		},
	}

	aKey, aFP := binaryJobKeyAndFP(jobs[0])
	cKey, cFP := binaryJobKeyAndFP(jobs[2])

	sm := verifycache.NewStateManager(&verifycache.VerifyState{
		CWD:     "",
		LastRun: zerovalue_time.Time{},
		Version: 1,
		Entries: map[string]verifycache.VerifyEntry{
			aKey: {Timestamp: zerovalue_time.Time{}, Error: "", Fingerprint: aFP, Status: "ok"},
			cKey: {Timestamp: zerovalue_time.Time{}, Error: "", Fingerprint: cFP, Status: "ok"},
		},
	}, "")

	t.Run("partitions correctly", func(t *testing.T) {
		toRun, skipped := filterSkippedBinaryJobs(jobs, sm)
		if len(toRun) != 1 {
			t.Fatalf("expected 1 toRun, got %d", len(toRun))
		}
		if len(skipped) != 2 {
			t.Fatalf("expected 2 skipped, got %d", len(skipped))
		}
		if toRun[0].appName != "tool-b" {
			t.Errorf("expected toRun[0] to be tool-b, got %s", toRun[0].appName)
		}
	})

	t.Run("changed URL not skipped", func(t *testing.T) {
		modifiedJobs := []binaryVerifyJob{{
			libc:    "",
			appName: "tool-a",
			version: "1.0",
			os:      syslist.OsTypeLinux,
			arch:    syslist.ArchTypeAmd64,
			info:    binmanager.BinaryOsArchInfo{Auth: nil, ExtractDir: false, URL: "https://example.com/a-v2", Hash: "abc", ContentType: "tar.gz", BinaryPath: &binaryPath},
		}}
		toRun, skipped := filterSkippedBinaryJobs(modifiedJobs, sm)
		if len(toRun) != 1 {
			t.Errorf("expected 1 toRun, got %d", len(toRun))
		}
		if len(skipped) != 0 {
			t.Errorf("expected 0 skipped, got %d", len(skipped))
		}
	})

	t.Run("failed status not skipped", func(t *testing.T) {
		bKey, bFP := binaryJobKeyAndFP(jobs[1])
		smFailed := verifycache.NewStateManager(&verifycache.VerifyState{
			CWD:     "",
			LastRun: zerovalue_time.Time{},
			Version: 1,
			Entries: map[string]verifycache.VerifyEntry{
				bKey: {Timestamp: zerovalue_time.Time{}, Error: "", Fingerprint: bFP, Status: "failed"},
			},
		}, "")
		toRun, skipped := filterSkippedBinaryJobs(jobs[1:2], smFailed)
		if len(toRun) != 1 {
			t.Errorf("expected 1 toRun for failed entry, got %d", len(toRun))
		}
		if len(skipped) != 0 {
			t.Errorf("expected 0 skipped for failed entry, got %d", len(skipped))
		}
	})

	t.Run("empty jobs", func(t *testing.T) {
		toRun, skipped := filterSkippedBinaryJobs(nil, sm)
		if len(toRun) != 0 || len(skipped) != 0 {
			t.Errorf("expected empty results for nil jobs")
		}
	})
}

func TestFilterSkippedRuntimeJobs(t *testing.T) {
	binaryPath := "bin/rt"
	jobs := []runtimeVerifyJob{
		{
			libc:        "",
			runtimeName: "uv",
			os:          syslist.OsTypeLinux,
			arch:        syslist.ArchTypeAmd64,
			info:        binmanager.BinaryOsArchInfo{Auth: nil, ExtractDir: false, URL: "https://example.com/uv", Hash: "uvhash", ContentType: "tar.gz", BinaryPath: &binaryPath},
		},
		{
			libc:        "",
			runtimeName: "node",
			os:          syslist.OsTypeLinux,
			arch:        syslist.ArchTypeAmd64,
			info:        binmanager.BinaryOsArchInfo{Auth: nil, ExtractDir: false, URL: "https://example.com/node", Hash: "node-hash", ContentType: "tar.gz", BinaryPath: &binaryPath},
		},
	}

	uvKey, uvFP := runtimeJobKeyAndFP(jobs[0])

	sm := verifycache.NewStateManager(&verifycache.VerifyState{
		CWD:     "",
		LastRun: zerovalue_time.Time{},
		Version: 1,
		Entries: map[string]verifycache.VerifyEntry{
			uvKey: {Timestamp: zerovalue_time.Time{}, Error: "", Fingerprint: uvFP, Status: "ok"},
		},
	}, "")

	t.Run("partitions correctly", func(t *testing.T) {
		toRun, skipped := filterSkippedRuntimeJobs(jobs, sm)
		if len(toRun) != 1 {
			t.Fatalf("expected 1 toRun, got %d", len(toRun))
		}
		if len(skipped) != 1 {
			t.Fatalf("expected 1 skipped, got %d", len(skipped))
		}
		if toRun[0].runtimeName != "node" {
			t.Errorf("expected toRun[0] to be node, got %s", toRun[0].runtimeName)
		}
		if skipped[0].runtimeName != "uv" {
			t.Errorf("expected skipped[0] to be uv, got %s", skipped[0].runtimeName)
		}
	})

	t.Run("empty jobs", func(t *testing.T) {
		toRun, skipped := filterSkippedRuntimeJobs(nil, sm)
		if len(toRun) != 0 || len(skipped) != 0 {
			t.Errorf("expected empty results for nil jobs")
		}
	})
}

func TestFilterSkippedRuntimeAppEntries(t *testing.T) {
	runtimes := config.MapOfRuntimes{
		"uv-rt": {Mode: "", Managed: nil, System: nil, Bun: nil, Node: nil, UV: nil, JVM: nil, Go: nil, PNPM: nil, Kind: "uv"},
	}

	entries := []runtimeAppEntry{
		{
			name: "yamllint",
			app:  binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Uv: &binmanager.AppConfigUV{Dependencies: nil, LockFile: "", RequiresPython: "", PackageName: "yamllint", Version: "1.35.0", Runtime: "uv-rt"}},
			kind: "uv",
		},
		{
			name: "ruff",
			app:  binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Uv: &binmanager.AppConfigUV{Dependencies: nil, LockFile: "", RequiresPython: "", PackageName: "ruff", Version: "0.5.0", Runtime: "uv-rt"}},
			kind: "uv",
		},
	}

	yKey, yFP := runtimeAppKeyAndFP(entries[0], runtimes, "linux", "amd64")

	sm := verifycache.NewStateManager(&verifycache.VerifyState{
		CWD:     "",
		LastRun: zerovalue_time.Time{},
		Version: 1,
		Entries: map[string]verifycache.VerifyEntry{
			yKey: {Timestamp: zerovalue_time.Time{}, Error: "", Fingerprint: yFP, Status: "ok"},
		},
	}, "")

	t.Run("partitions correctly", func(t *testing.T) {
		toRun, skipped := filterSkippedRuntimeAppEntries(entries, sm, runtimes, "linux", "amd64")
		if len(toRun) != 1 {
			t.Fatalf("expected 1 toRun, got %d", len(toRun))
		}
		if len(skipped) != 1 {
			t.Fatalf("expected 1 skipped, got %d", len(skipped))
		}
		if toRun[0].name != "ruff" {
			t.Errorf("expected toRun[0] to be ruff, got %s", toRun[0].name)
		}
		if skipped[0].name != "yamllint" {
			t.Errorf("expected skipped[0] to be yamllint, got %s", skipped[0].name)
		}
	})

	t.Run("changed version not skipped", func(t *testing.T) {
		modified := []runtimeAppEntry{{
			name: "yamllint",
			app:  binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Uv: &binmanager.AppConfigUV{Dependencies: nil, LockFile: "", RequiresPython: "", PackageName: "yamllint", Version: "1.36.0", Runtime: "uv-rt"}},
			kind: "uv",
		}}
		toRun, skipped := filterSkippedRuntimeAppEntries(modified, sm, runtimes, "linux", "amd64")
		if len(toRun) != 1 {
			t.Errorf("expected 1 toRun after version change, got %d", len(toRun))
		}
		if len(skipped) != 0 {
			t.Errorf("expected 0 skipped after version change, got %d", len(skipped))
		}
	})
}

func TestRuntimeAppKeyAndFP_Go(t *testing.T) {
	runtimes := config.MapOfRuntimes{
		"go-rt": {Mode: "", Managed: nil, System: nil, Bun: nil, Node: nil, UV: nil, JVM: nil, Go: nil, PNPM: nil, Kind: config.RuntimeKindGo},
	}

	// Explicit runtime ref: fingerprint must reflect the Go app config and
	// resolve to the referenced runtime (kind "go" branch must be wired).
	entry := runtimeAppEntry{
		name: "govulncheck",
		app:  binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Node: nil, Jvm: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Go: &binmanager.AppConfigGo{LockFile: "", PackageName: "golang.org/x/vuln/cmd/govulncheck", Version: "v1.3.0", Runtime: "go-rt"}},
		kind: "go",
	}
	key, fp := runtimeAppKeyAndFP(entry, runtimes, "linux", "amd64")
	if key == "" {
		t.Fatal("expected non-empty key")
	}
	if fp == "" {
		t.Fatal("expected non-empty fingerprint (Go app config must be marshaled into the fingerprint)")
	}

	// Changing the Go version must change the fingerprint, proving the Go
	// config is actually folded into it.
	entry2 := entry
	entry2.app = binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Node: nil, Jvm: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Go: &binmanager.AppConfigGo{LockFile: "", PackageName: "golang.org/x/vuln/cmd/govulncheck", Version: "v1.4.0", Runtime: "go-rt"}}
	_, fp2 := runtimeAppKeyAndFP(entry2, runtimes, "linux", "amd64")
	if fp == fp2 {
		t.Error("expected different fingerprint when Go version changes")
	}

	// Empty runtime ref must resolve to the default Go runtime, so the
	// runtime config still contributes to the fingerprint.
	entryNoRef := runtimeAppEntry{
		name: "govulncheck",
		app:  binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Node: nil, Jvm: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Go: &binmanager.AppConfigGo{Runtime: "", LockFile: "", PackageName: "golang.org/x/vuln/cmd/govulncheck", Version: "v1.3.0"}},
		kind: "go",
	}
	if got := resolveDefaultRuntimeName(runtimes, "go"); got != "go-rt" {
		t.Errorf("resolveDefaultRuntimeName(go) = %q, want %q", got, "go-rt")
	}
	if _, fpNoRef := runtimeAppKeyAndFP(entryNoRef, runtimes, "linux", "amd64"); fpNoRef == "" {
		t.Error("expected non-empty fingerprint for Go app with default runtime resolution")
	}
}

// TestRuntimeAppKeyAndFP_NodeFoldsPNPMRuntime pins that a Node app's verdict
// depends on the pnpm runtime that installs it: bumping pnpm must re-verify.
func TestRuntimeAppKeyAndFP_NodeFoldsPNPMRuntime(t *testing.T) {
	runtimesWith := func(pnpmVersion string) config.MapOfRuntimes {
		return config.MapOfRuntimes{
			"node": {Mode: "", Managed: nil, System: nil, Bun: nil, UV: nil, JVM: nil, Go: nil, PNPM: nil, Kind: config.RuntimeKindNode, Node: &config.RuntimeConfigNode{NodeVersion: "26.2.0", PNPMRuntime: "pnpm"}},
			"pnpm": {Mode: "", Managed: nil, System: nil, Bun: nil, Node: nil, UV: nil, JVM: nil, Go: nil, Kind: config.RuntimeKindPNPM, PNPM: &config.RuntimeConfigPNPM{PNPMVersion: pnpmVersion}},
		}
	}
	entry := runtimeAppEntry{
		name: "semver",
		app:  binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Binary: nil, Bun: nil, Uv: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Node: &binmanager.AppConfigNode{Runtime: "", LockFile: "", Dependencies: nil, PackageName: "semver", Version: "7.7.2", BinPath: "node_modules/.bin/semver"}},
		kind: "node",
	}

	_, fp := runtimeAppKeyAndFP(entry, runtimesWith("12.4.1"), "linux", "amd64")
	_, fpBumped := runtimeAppKeyAndFP(entry, runtimesWith("12.4.2"), "linux", "amd64")
	if fp == fpBumped {
		t.Error("expected a different fingerprint when the referenced pnpm runtime changes")
	}
}

func TestFilterSkippedVersionCheckEntries(t *testing.T) {
	entries := []versionCheckEntry{
		{
			name: "tool-a",
			app:  binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Bun: nil, Uv: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Binary: &binmanager.AppConfigBinary{Binaries: nil, Version: "1.0.0"}},
		},
		{
			name: "tool-b",
			app:  binmanager.App{Required: false, Lazy: false, Description: "", VersionCheck: nil, DependsOn: nil, OfficialURL: "", OfficialURLDerived: false, Bun: nil, Uv: nil, Node: nil, Jvm: nil, Go: nil, Shell: nil, Env: nil, RuntimeEnv: nil, Caches: nil, Files: nil, Links: nil, Archives: nil, Prepare: nil, Binary: &binmanager.AppConfigBinary{Binaries: nil, Version: "2.0.0"}},
		},
		{
			name: "tool-disabled",
			app: binmanager.App{
				Required:           false,
				Lazy:               false,
				Description:        "",
				DependsOn:          nil,
				OfficialURL:        "",
				OfficialURLDerived: false,
				Bun:                nil,
				Uv:                 nil,
				Node:               nil,
				Jvm:                nil,
				Go:                 nil,
				Shell:              nil,
				Env:                nil,
				RuntimeEnv:         nil,
				Caches:             nil,
				Files:              nil,
				Links:              nil,
				Archives:           nil,
				Prepare:            nil,
				Binary:             &binmanager.AppConfigBinary{Binaries: nil, Version: "3.0.0"},
				VersionCheck:       &binmanager.AppVersionCheck{Args: nil, Disabled: true},
			},
		},
	}

	aKey, aFP := versionCheckKeyAndFP(entries[0], "linux", "amd64", "glibc")

	sm := verifycache.NewStateManager(&verifycache.VerifyState{
		CWD:     "",
		LastRun: zerovalue_time.Time{},
		Version: 1,
		Entries: map[string]verifycache.VerifyEntry{
			aKey: {Timestamp: zerovalue_time.Time{}, Error: "", Fingerprint: aFP, Status: "ok"},
		},
	}, "")

	t.Run("partitions correctly", func(t *testing.T) {
		toRun, skipped := filterSkippedVersionCheckEntries(entries, sm, "linux", "amd64", "glibc")
		if len(toRun) != 2 {
			t.Fatalf("expected 2 toRun (tool-b + disabled), got %d", len(toRun))
		}
		if len(skipped) != 1 {
			t.Fatalf("expected 1 skipped, got %d", len(skipped))
		}
		if skipped[0].name != "tool-a" {
			t.Errorf("expected skipped[0] to be tool-a, got %s", skipped[0].name)
		}
	})

	t.Run("disabled entries always run", func(t *testing.T) {
		disabledKey, disabledFP := versionCheckKeyAndFP(entries[2], "linux", "amd64", "glibc")
		smWithDisabled := verifycache.NewStateManager(&verifycache.VerifyState{
			CWD:     "",
			LastRun: zerovalue_time.Time{},
			Version: 1,
			Entries: map[string]verifycache.VerifyEntry{
				disabledKey: {Timestamp: zerovalue_time.Time{}, Error: "", Fingerprint: disabledFP, Status: "ok"},
			},
		}, "")
		toRun, _ := filterSkippedVersionCheckEntries(entries[2:3], smWithDisabled, "linux", "amd64", "glibc")
		if len(toRun) != 1 {
			t.Fatalf("expected 1 toRun for disabled entry, got %d", len(toRun))
		}
		if toRun[0].name != "tool-disabled" {
			t.Errorf("expected disabled entry in toRun, got %s", toRun[0].name)
		}
	})
}

func TestComputeSummaryWithCachedEntries(t *testing.T) {
	tests := []struct {
		name              string
		binaryResults     []binaryVerifyResult
		runtimeResults    []runtimeVerifyResult
		runtimeAppResults []runtimeAppResult
		versionResults    []versionCheckResult
		expected          jsonSummary
	}{
		{
			name: "all cached",
			binaryResults: []binaryVerifyResult{
				{Version: "", Os: "", Arch: "", Libc: "", ErrorMsg: "", AppName: "a", Status: "cached"},
				{Version: "", Os: "", Arch: "", Libc: "", ErrorMsg: "", AppName: "b", Status: "cached"},
			},
			runtimeResults: []runtimeVerifyResult{
				{Os: "", Arch: "", Libc: "", ErrorMsg: "", RuntimeName: "uv", Status: "cached"},
			},
			runtimeAppResults: []runtimeAppResult{
				{Kind: "", Version: "", ErrorMsg: "", AppName: "c", Status: "cached"},
			},
			versionResults: []versionCheckResult{
				{Args: nil, Expected: "", Actual: "", ErrorMsg: "", AppName: "a", Status: "cached"},
			},
			expected: jsonSummary{
				BundleInstalls:   jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0},
				BinaryDownloads:  jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 2},
				RuntimeDownloads: jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 1},
				RuntimeInstalls:  jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 1},
				VersionChecks:    jsonCountVersionChecks{Ok: 0, Mismatch: 0, Skipped: 0, ExecFailed: 0, ParseFailed: 0, Cached: 1},
			},
		},
		{
			name: "mixed ok, failed, and cached",
			binaryResults: []binaryVerifyResult{
				{Version: "", Os: "", Arch: "", Libc: "", ErrorMsg: "", AppName: "a", Status: "ok"},
				{Version: "", Os: "", Arch: "", Libc: "", ErrorMsg: "", AppName: "b", Status: "cached"},
				{Version: "", Os: "", Arch: "", Libc: "", ErrorMsg: "", AppName: "c", Status: "failed"},
			},
			runtimeResults: []runtimeVerifyResult{
				{Os: "", Arch: "", Libc: "", ErrorMsg: "", RuntimeName: "uv", Status: "ok"},
				{Os: "", Arch: "", Libc: "", ErrorMsg: "", RuntimeName: "node", Status: "cached"},
			},
			runtimeAppResults: []runtimeAppResult{
				{Kind: "", Version: "", ErrorMsg: "", AppName: "d", Status: "cached"},
				{Kind: "", Version: "", ErrorMsg: "", AppName: "e", Status: "ok"},
			},
			versionResults: []versionCheckResult{
				{Args: nil, Expected: "", Actual: "", ErrorMsg: "", AppName: "a", Status: "ok"},
				{Args: nil, Expected: "", Actual: "", ErrorMsg: "", AppName: "b", Status: "cached"},
				{Args: nil, Expected: "", Actual: "", ErrorMsg: "", AppName: "c", Status: "mismatch"},
			},
			expected: jsonSummary{
				BundleInstalls:   jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0},
				BinaryDownloads:  jsonCountOkFailed{Ok: 1, Failed: 1, Cached: 1},
				RuntimeDownloads: jsonCountOkFailed{Failed: 0, Ok: 1, Cached: 1},
				RuntimeInstalls:  jsonCountOkFailed{Failed: 0, Ok: 1, Cached: 1},
				VersionChecks:    jsonCountVersionChecks{Skipped: 0, ExecFailed: 0, ParseFailed: 0, Ok: 1, Mismatch: 1, Cached: 1},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := computeSummary(tt.binaryResults, tt.runtimeResults, tt.runtimeAppResults, nil, tt.versionResults)
			if got != tt.expected {
				t.Errorf("computeSummary() =\n  %+v\nwant\n  %+v", got, tt.expected)
			}
		})
	}
}

func captureStdout(fn func()) string {
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	fn()

	_ = w.Close()
	os.Stdout = old

	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	return buf.String()
}

func TestPrintBinaryResultCached(t *testing.T) {
	r := binaryVerifyResult{
		Libc:     "",
		ErrorMsg: "",
		AppName:  "lefthook",
		Version:  "1.11.0",
		Os:       syslist.OsTypeDarwin,
		Arch:     syslist.ArchTypeArm64,
		Status:   "cached",
	}

	output := captureStdout(func() {
		printBinaryResult(r)
	})

	if !strings.Contains(output, "lefthook") {
		t.Errorf("expected output to contain app name, got: %s", output)
	}
	if !strings.Contains(output, "CACHED") {
		t.Errorf("expected output to contain CACHED, got: %s", output)
	}
	if !strings.Contains(output, "≡") {
		t.Errorf("expected output to contain ≡ symbol, got: %s", output)
	}
}

func TestPrintRuntimeResultCached(t *testing.T) {
	r := runtimeVerifyResult{
		Libc:        "",
		ErrorMsg:    "",
		RuntimeName: "uv",
		Os:          syslist.OsTypeLinux,
		Arch:        syslist.ArchTypeAmd64,
		Status:      "cached",
	}

	output := captureStdout(func() {
		printRuntimeResult(r)
	})

	if !strings.Contains(output, "uv") {
		t.Errorf("expected output to contain runtime name, got: %s", output)
	}
	if !strings.Contains(output, "CACHED") {
		t.Errorf("expected output to contain CACHED, got: %s", output)
	}
}

func TestPrintRuntimeAppResultCached(t *testing.T) {
	r := runtimeAppResult{
		ErrorMsg: "",
		AppName:  "yamllint",
		Kind:     "uv",
		Version:  "1.35.0",
		Status:   "cached",
	}

	output := captureStdout(func() {
		printRuntimeAppResult(r)
	})

	if !strings.Contains(output, "yamllint") {
		t.Errorf("expected output to contain app name, got: %s", output)
	}
	if !strings.Contains(output, "CACHED") {
		t.Errorf("expected output to contain CACHED, got: %s", output)
	}
}

func TestPrintVersionCheckResultCached(t *testing.T) {
	r := versionCheckResult{
		Expected: "",
		Actual:   "",
		ErrorMsg: "",
		AppName:  "tool-a",
		Args:     []string{"--version"},
		Status:   "cached",
	}

	output := captureStdout(func() {
		printVersionCheckResult(r)
	})

	if !strings.Contains(output, "tool-a") {
		t.Errorf("expected output to contain app name, got: %s", output)
	}
	if !strings.Contains(output, "CACHED") {
		t.Errorf("expected output to contain CACHED, got: %s", output)
	}
}

func TestPrintSummaryWithCached(t *testing.T) {
	s := jsonSummary{
		BundleInstalls:   jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0},
		BinaryDownloads:  jsonCountOkFailed{Ok: 10, Failed: 1, Cached: 5},
		RuntimeDownloads: jsonCountOkFailed{Failed: 0, Ok: 3, Cached: 2},
		RuntimeInstalls:  jsonCountOkFailed{Ok: 4, Failed: 1, Cached: 3},
		VersionChecks:    jsonCountVersionChecks{Skipped: 0, ExecFailed: 0, ParseFailed: 0, Ok: 8, Mismatch: 1, Cached: 4},
	}

	output := captureStdout(func() {
		printSummary(s)
	})

	if !strings.Contains(output, "(5 cached)") {
		t.Errorf("expected binary line to contain '(5 cached)', got: %s", output)
	}
	if !strings.Contains(output, "(2 cached)") {
		t.Errorf("expected runtime line to contain '(2 cached)', got: %s", output)
	}
	if !strings.Contains(output, "(3 cached)") {
		t.Errorf("expected install line to contain '(3 cached)', got: %s", output)
	}
	if !strings.Contains(output, "(4 cached)") {
		t.Errorf("expected version line to contain '(4 cached)', got: %s", output)
	}
}

func TestPrintSummaryWithoutCached(t *testing.T) {
	s := jsonSummary{
		BundleInstalls:   jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0},
		BinaryDownloads:  jsonCountOkFailed{Cached: 0, Ok: 10, Failed: 1},
		RuntimeDownloads: jsonCountOkFailed{Failed: 0, Cached: 0, Ok: 3},
		RuntimeInstalls:  jsonCountOkFailed{Failed: 0, Cached: 0, Ok: 4},
		VersionChecks:    jsonCountVersionChecks{Mismatch: 0, Skipped: 0, ExecFailed: 0, ParseFailed: 0, Cached: 0, Ok: 8},
	}

	output := captureStdout(func() {
		printSummary(s)
	})

	if strings.Contains(output, "cached") {
		t.Errorf("expected no 'cached' text when no cached entries, got: %s", output)
	}
}

func TestBuildJSONOutputWithCached(t *testing.T) {
	binaryResults := []binaryVerifyResult{
		{Libc: "", ErrorMsg: "", AppName: "tool-a", Version: "1.0", Os: syslist.OsTypeLinux, Arch: syslist.ArchTypeAmd64, Status: "ok"},
		{Libc: "", ErrorMsg: "", AppName: "tool-a", Version: "1.0", Os: syslist.OsTypeDarwin, Arch: syslist.ArchTypeArm64, Status: "cached"},
	}
	runtimeResults := []runtimeVerifyResult{
		{Libc: "", ErrorMsg: "", RuntimeName: "uv", Os: syslist.OsTypeLinux, Arch: syslist.ArchTypeAmd64, Status: "cached"},
	}
	runtimeAppResults := []runtimeAppResult{
		{ErrorMsg: "", AppName: "yamllint", Kind: "uv", Version: "1.0", Status: "cached"},
	}
	versionResults := []versionCheckResult{
		{Expected: "", Actual: "", ErrorMsg: "", AppName: "tool-a", Args: []string{"--version"}, Status: "cached"},
	}
	summary := computeSummary(binaryResults, runtimeResults, runtimeAppResults, nil, versionResults)

	output := buildJSONOutput("linux", "amd64", binaryResults, runtimeResults, runtimeAppResults, nil, versionResults, summary, "ok")

	if output.Summary.BinaryDownloads.Cached != 1 {
		t.Errorf("expected BinaryDownloads.Cached=1, got %d", output.Summary.BinaryDownloads.Cached)
	}
	if output.Summary.RuntimeDownloads.Cached != 1 {
		t.Errorf("expected RuntimeDownloads.Cached=1, got %d", output.Summary.RuntimeDownloads.Cached)
	}
	if output.Summary.RuntimeInstalls.Cached != 1 {
		t.Errorf("expected RuntimeInstalls.Cached=1, got %d", output.Summary.RuntimeInstalls.Cached)
	}
	if output.Summary.VersionChecks.Cached != 1 {
		t.Errorf("expected VersionChecks.Cached=1, got %d", output.Summary.VersionChecks.Cached)
	}

	// Verify platform result has cached status
	if len(output.BinaryApps) != 1 {
		t.Fatalf("expected 1 binary app, got %d", len(output.BinaryApps))
	}
	foundCached := false
	for _, p := range output.BinaryApps[0].Platforms {
		if p.Status == "cached" {
			foundCached = true
		}
	}
	if !foundCached {
		t.Error("expected a platform with status 'cached'")
	}

	// Verify runtime app has cached status
	if output.RuntimeApps[0].Status != "cached" {
		t.Errorf("expected runtime app status 'cached', got %q", output.RuntimeApps[0].Status)
	}

	// Verify version check has cached status
	if output.VersionChecks[0].Status != "cached" {
		t.Errorf("expected version check status 'cached', got %q", output.VersionChecks[0].Status)
	}
}

func TestRecordAfterBinaryResult(t *testing.T) {
	binaryPath := "bin/tool"

	t.Run("records ok result and is skippable", func(t *testing.T) {
		tmpDir := t.TempDir()
		path := filepath.Join(tmpDir, "state.json")
		sm := verifycache.NewStateManager(&verifycache.VerifyState{
			LastRun: zerovalue_time.Time{},
			Version: 1,
			CWD:     "/test",
			Entries: map[string]verifycache.VerifyEntry{},
		}, path)

		j := binaryVerifyJob{
			libc:    "",
			appName: "tool-a",
			version: "1.0",
			os:      syslist.OsTypeLinux,
			arch:    syslist.ArchTypeAmd64,
			info:    binmanager.BinaryOsArchInfo{Auth: nil, ExtractDir: false, URL: "https://example.com/a", Hash: "abc", ContentType: "tar.gz", BinaryPath: &binaryPath},
		}
		key, fp := binaryJobKeyAndFP(j)

		err := sm.Record(key, fp, "ok", "")
		if err != nil {
			t.Fatalf("Record() error = %v", err)
		}

		loaded, err := verifycache.LoadState(path)
		if err != nil {
			t.Fatalf("LoadState() error = %v", err)
		}

		entry, ok := loaded.Entries[key]
		if !ok {
			t.Fatalf("entry %q not found in state", key)
		}
		if entry.Status != "ok" {
			t.Errorf("Status = %q, want %q", entry.Status, "ok")
		}
		if entry.Fingerprint != fp {
			t.Errorf("Fingerprint = %q, want %q", entry.Fingerprint, fp)
		}
		if !sm.ShouldSkip(key, fp) {
			t.Error("ShouldSkip should return true after recording ok result")
		}
	})

	t.Run("records failed result", func(t *testing.T) {
		tmpDir := t.TempDir()
		path := filepath.Join(tmpDir, "state.json")
		sm := verifycache.NewStateManager(&verifycache.VerifyState{
			LastRun: zerovalue_time.Time{},
			Version: 1,
			CWD:     "/test",
			Entries: map[string]verifycache.VerifyEntry{},
		}, path)

		j := binaryVerifyJob{
			libc:    "",
			appName: "tool-b",
			version: "2.0",
			os:      syslist.OsTypeLinux,
			arch:    syslist.ArchTypeAmd64,
			info:    binmanager.BinaryOsArchInfo{Auth: nil, BinaryPath: nil, ExtractDir: false, URL: "https://example.com/b", Hash: "def", ContentType: "tar.gz"},
		}
		key, fp := binaryJobKeyAndFP(j)

		err := sm.Record(key, fp, "failed", "hash mismatch")
		if err != nil {
			t.Fatalf("Record() error = %v", err)
		}

		if sm.ShouldSkip(key, fp) {
			t.Error("ShouldSkip should return false for failed result")
		}

		loaded, err := verifycache.LoadState(path)
		if err != nil {
			t.Fatalf("LoadState() error = %v", err)
		}
		entry := loaded.Entries[key]
		if entry.Error != "hash mismatch" {
			t.Errorf("Error = %q, want %q", entry.Error, "hash mismatch")
		}
	})
}

func TestBundleKeyAndFP(t *testing.T) {
	entry := bundleVerifyEntry{
		name: "agent-skills",
		bundle: &binmanager.Bundle{
			Archives: nil,
			Links:    nil,
			Version:  "1.0",
			Files:    map[string]string{"agents.md": "content"},
		},
	}

	key, fp := bundleKeyAndFP(entry)

	if key != "bundle:agent-skills" {
		t.Errorf("expected key 'bundle:agent-skills', got %q", key)
	}
	if fp == "" {
		t.Error("expected non-empty fingerprint")
	}

	// Same entry produces same fingerprint
	_, fp2 := bundleKeyAndFP(entry)
	if fp != fp2 {
		t.Errorf("expected deterministic fingerprint, got %q and %q", fp, fp2)
	}

	// Different version produces different fingerprint
	entry2 := bundleVerifyEntry{
		name: "agent-skills",
		bundle: &binmanager.Bundle{
			Archives: nil,
			Links:    nil,
			Version:  "2.0",
			Files:    map[string]string{"agents.md": "content"},
		},
	}
	_, fp3 := bundleKeyAndFP(entry2)
	if fp == fp3 {
		t.Error("expected different fingerprint for different version")
	}
}

func TestFilterSkippedBundleEntries(t *testing.T) {
	entries := []bundleVerifyEntry{
		{
			name:   "bundle-a",
			bundle: &binmanager.Bundle{Archives: nil, Links: nil, Version: "1.0", Files: map[string]string{"a.txt": "a"}},
		},
		{
			name:   "bundle-b",
			bundle: &binmanager.Bundle{Archives: nil, Links: nil, Version: "2.0", Files: map[string]string{"b.txt": "b"}},
		},
	}

	aKey, aFP := bundleKeyAndFP(entries[0])

	sm := verifycache.NewStateManager(&verifycache.VerifyState{
		CWD:     "",
		LastRun: zerovalue_time.Time{},
		Version: 1,
		Entries: map[string]verifycache.VerifyEntry{
			aKey: {Timestamp: zerovalue_time.Time{}, Error: "", Fingerprint: aFP, Status: "ok"},
		},
	}, "")

	t.Run("partitions correctly", func(t *testing.T) {
		toRun, skipped := filterSkippedBundleEntries(entries, sm)
		if len(toRun) != 1 {
			t.Fatalf("expected 1 toRun, got %d", len(toRun))
		}
		if len(skipped) != 1 {
			t.Fatalf("expected 1 skipped, got %d", len(skipped))
		}
		if toRun[0].name != "bundle-b" {
			t.Errorf("expected toRun[0] to be bundle-b, got %s", toRun[0].name)
		}
		if skipped[0].name != "bundle-a" {
			t.Errorf("expected skipped[0] to be bundle-a, got %s", skipped[0].name)
		}
	})

	t.Run("empty entries", func(t *testing.T) {
		toRun, skipped := filterSkippedBundleEntries(nil, sm)
		if len(toRun) != 0 || len(skipped) != 0 {
			t.Errorf("expected empty results for nil entries")
		}
	})
}

func TestComputeSummaryWithBundles(t *testing.T) {
	bundleResults := []bundleVerifyResult{
		{Version: "", ErrorMsg: "", BundleName: "a", Status: "ok"},
		{Version: "", ErrorMsg: "", BundleName: "b", Status: "failed"},
		{Version: "", ErrorMsg: "", BundleName: "c", Status: "cached"},
	}

	got := computeSummary(nil, nil, nil, bundleResults, nil)
	if got.BundleInstalls.Ok != 1 {
		t.Errorf("expected BundleInstalls.Ok=1, got %d", got.BundleInstalls.Ok)
	}
	if got.BundleInstalls.Failed != 1 {
		t.Errorf("expected BundleInstalls.Failed=1, got %d", got.BundleInstalls.Failed)
	}
	if got.BundleInstalls.Cached != 1 {
		t.Errorf("expected BundleInstalls.Cached=1, got %d", got.BundleInstalls.Cached)
	}
}

func TestBuildJSONOutputWithBundles(t *testing.T) {
	bundleResults := []bundleVerifyResult{
		{ErrorMsg: "", BundleName: "agent-skills", Version: "1.0", Status: "ok"},
		{BundleName: "docs", Version: "2.0", Status: "failed", ErrorMsg: "install error"},
	}

	summary := computeSummary(nil, nil, nil, bundleResults, nil)
	output := buildJSONOutput("linux", "amd64", nil, nil, nil, bundleResults, nil, summary, "failed")

	if len(output.Bundles) != 2 {
		t.Fatalf("expected 2 bundles, got %d", len(output.Bundles))
	}
	if output.Bundles[0].Name != "agent-skills" {
		t.Errorf("expected first bundle 'agent-skills', got %q", output.Bundles[0].Name)
	}
	if output.Bundles[0].Status != "ok" {
		t.Errorf("expected first bundle status 'ok', got %q", output.Bundles[0].Status)
	}
	if output.Bundles[1].Error != "install error" {
		t.Errorf("expected second bundle error 'install error', got %q", output.Bundles[1].Error)
	}
	if output.Summary.BundleInstalls.Ok != 1 {
		t.Errorf("expected BundleInstalls.Ok=1, got %d", output.Summary.BundleInstalls.Ok)
	}
	if output.Summary.BundleInstalls.Failed != 1 {
		t.Errorf("expected BundleInstalls.Failed=1, got %d", output.Summary.BundleInstalls.Failed)
	}
}

func TestPrintBundleResult(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		r := bundleVerifyResult{ErrorMsg: "", BundleName: "agent-skills", Version: "1.0", Status: "ok"}
		output := captureStdout(func() { printBundleResult(r) })
		if !strings.Contains(output, "agent-skills") {
			t.Errorf("expected output to contain bundle name, got: %s", output)
		}
		if !strings.Contains(output, "installed") {
			t.Errorf("expected output to contain 'installed', got: %s", output)
		}
	})

	t.Run("cached", func(t *testing.T) {
		r := bundleVerifyResult{ErrorMsg: "", BundleName: "docs", Version: "2.0", Status: "cached"}
		output := captureStdout(func() { printBundleResult(r) })
		if !strings.Contains(output, "CACHED") {
			t.Errorf("expected output to contain CACHED, got: %s", output)
		}
	})

	t.Run("failed", func(t *testing.T) {
		r := bundleVerifyResult{BundleName: "broken", Version: "1.0", Status: "failed", ErrorMsg: "install error"}
		output := captureStdout(func() { printBundleResult(r) })
		if !strings.Contains(output, "FAILED") {
			t.Errorf("expected output to contain FAILED, got: %s", output)
		}
	})
}

func TestPrintSummaryWithBundles(t *testing.T) {
	s := jsonSummary{
		BinaryDownloads:  jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0},
		RuntimeDownloads: jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0},
		RuntimeInstalls:  jsonCountOkFailed{Ok: 0, Failed: 0, Cached: 0},
		VersionChecks:    jsonCountVersionChecks{Ok: 0, Mismatch: 0, Skipped: 0, ExecFailed: 0, ParseFailed: 0, Cached: 0},
		BundleInstalls:   jsonCountOkFailed{Ok: 3, Failed: 1, Cached: 2},
	}

	output := captureStdout(func() { printSummary(s) })

	if !strings.Contains(output, "Bundle installs") {
		t.Errorf("expected summary to contain 'Bundle installs', got: %s", output)
	}
	if !strings.Contains(output, "(2 cached)") {
		t.Errorf("expected summary to contain '(2 cached)', got: %s", output)
	}
}
