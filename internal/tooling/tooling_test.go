package tooling

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/datamitsu/datamitsu/internal/binmanager"
	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/datamitsuignore"
	"github.com/datamitsu/datamitsu/internal/env"
	"github.com/datamitsu/datamitsu/internal/project"
	"github.com/datamitsu/datamitsu/internal/toolenv"
)

type mockAppManager struct {
	binaries map[string]string
	err      error
	commands map[string]*binmanager.CommandInfo // flexible per-app command info
}

func (m *mockAppManager) GetBinaryPath(_ context.Context, appName string) (string, error) {
	if m.err != nil {
		return "", m.err
	}
	if path, ok := m.binaries[appName]; ok {
		return path, nil
	}
	return "", fmt.Errorf("binary not found: %s", appName)
}

func (m *mockAppManager) ResolveBindingPath(ctx context.Context, _ string, alias string) (string, error) {
	return m.GetBinaryPath(ctx, alias)
}

func (m *mockAppManager) GetCommandInfo(_ context.Context, appName string) (*binmanager.CommandInfo, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.commands != nil {
		if info, ok := m.commands[appName]; ok {
			return info, nil
		}
	}
	if path, ok := m.binaries[appName]; ok {
		return &binmanager.CommandInfo{
			Args:           nil,
			Env:            nil,
			Artifact:       "",
			ToolCacheDir:   "",
			ToolCacheSlots: nil,
			RequiredPaths:  nil,
			Type:           "binary",
			Command:        path,
		}, nil
	}
	return nil, fmt.Errorf("app not found: %s", appName)
}

func TestNewExecutor(t *testing.T) {
	rootPath := "/root"
	dryRun := true
	failFast := true
	appManager := &mockAppManager{binaries: nil, err: nil, commands: nil}

	executor := NewExecutor(rootPath, dryRun, failFast, appManager, nil)

	if executor == nil {
		t.Fatal("NewExecutor() returned nil")
	}

	if executor.rootPath != rootPath {
		t.Errorf("rootPath = %q, want %q", executor.rootPath, rootPath)
	}

	if !executor.dryRun {
		t.Error("dryRun should be true")
	}

	if !executor.failFast {
		t.Error("failFast should be true")
	}
}

func TestSetResultCallback(t *testing.T) {
	executor := NewExecutor("/root", false, false, &mockAppManager{binaries: nil, err: nil, commands: nil}, nil)

	called := false
	callback := func(result ExecutionResult) {
		called = true
	}

	executor.SetResultCallback(callback)

	if executor.resultCallback == nil {
		t.Error("resultCallback should be set")
	}

	executor.resultCallback(ExecutionResult{ToolName: "", TaskID: "", Success: false, Output: "", Error: nil, Duration: 0, Command: "", ExitCode: 0, WorkingDir: "", RelativeDir: "", Scope: "", Batch: false, Cancelled: false, FailureReason: 0, StartedAt: time.Time{}, EndedAt: time.Time{}, FilesNotRun: 0, UnparsedFailures: nil, CapturedStdout: "", Diagnostics: nil, Processes: nil, ParseFailed: false, FailOn: "", Files: nil, FileResults: nil, Cached: false, WholeUnit: false, UnitDir: "", cached: nil})

	if !called {
		t.Error("callback should have been called")
	}
}

func TestReplacePlaceholders(t *testing.T) {
	executor := NewExecutor("/root", false, false, &mockAppManager{binaries: nil, err: nil, commands: nil}, nil)

	rootCachePath, err := env.GetProjectCachePath("/root", "", "mytool")
	if err != nil {
		t.Fatalf("failed to compute project cache path: %v", err)
	}

	// Cache path for per-project task (services/api with mytool)
	projectCachePath, err := env.GetProjectCachePath("/root", "services/api", "mytool")
	if err != nil {
		t.Fatalf("failed to compute project cache path: %v", err)
	}

	tests := []struct {
		name        string
		args        []string
		file        string
		files       []string
		projectPath string
		toolName    string
		expected    []string
	}{
		{
			name:        "cwd resolves to projectPath in per-project scope",
			args:        []string{"{root}/file", "{cwd}/file"},
			file:        "",
			files:       nil,
			projectPath: "/root/services/api",
			toolName:    "",
			expected:    []string{"/root/file", "/root/services/api/file"},
		},
		{
			name:        "cwd falls back to rootPath when projectPath is empty",
			args:        []string{"{cwd}/file"},
			file:        "",
			files:       nil,
			projectPath: "",
			toolName:    "",
			expected:    []string{"/root/file"},
		},
		{
			name:        "root always resolves to git root regardless of projectPath",
			args:        []string{"{root}"},
			file:        "",
			files:       nil,
			projectPath: "/root/services/api",
			toolName:    "",
			expected:    []string{"/root"},
		},
		{
			name:        "replace file",
			args:        []string{"--file={file}"},
			file:        "test.js",
			files:       nil,
			projectPath: "",
			toolName:    "",
			expected:    []string{"--file=test.js"},
		},
		{
			name:        "replace files",
			args:        []string{"{files}"},
			file:        "",
			files:       []string{"file1.js", "file2.js"},
			projectPath: "",
			toolName:    "",
			expected:    []string{"file1.js", "file2.js"},
		},
		{
			name:        "no placeholders",
			args:        []string{"--fix", "test.js"},
			file:        "",
			files:       nil,
			projectPath: "",
			toolName:    "",
			expected:    []string{"--fix", "test.js"},
		},
		{
			name:        "toolCache resolves to project cache path with tool isolation",
			args:        []string{"{toolCache}/foo"},
			file:        "",
			files:       nil,
			projectPath: "",
			toolName:    "mytool",
			expected:    []string{rootCachePath + "/foo"},
		},
		{
			name:        "toolCache multiple occurrences in same arg",
			args:        []string{"--input={toolCache}/in", "--output={toolCache}/out"},
			file:        "",
			files:       nil,
			projectPath: "",
			toolName:    "mytool",
			expected:    []string{"--input=" + rootCachePath + "/in", "--output=" + rootCachePath + "/out"},
		},
		{
			name:        "toolCache combined with root placeholder and project path",
			args:        []string{"--cache={toolCache}", "--root={root}"},
			file:        "",
			files:       nil,
			projectPath: "/root/services/api",
			toolName:    "mytool",
			expected:    []string{"--cache=" + projectCachePath, "--root=/root"},
		},
		{
			name:        "toolCache standalone with root-level project",
			args:        []string{"{toolCache}"},
			file:        "",
			files:       nil,
			projectPath: "",
			toolName:    "mytool",
			expected:    []string{rootCachePath},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := executor.replacePlaceholders(context.Background(), tt.args, tt.file, tt.files, tt.projectPath, tt.toolName, "")

			if len(result) != len(tt.expected) {
				t.Errorf("len(result) = %d, want %d", len(result), len(tt.expected))
				return
			}

			for i, r := range result {
				if r != tt.expected[i] {
					t.Errorf("result[%d] = %q, want %q", i, r, tt.expected[i])
				}
			}
		})
	}
}

func TestReplaceEnvPlaceholders(t *testing.T) {
	executor := NewExecutor("/root", false, false, &mockAppManager{binaries: nil, err: nil, commands: nil}, nil)

	rootCachePath, err := env.GetProjectCachePath("/root", "", "golangci-lint")
	if err != nil {
		t.Fatalf("failed to compute project cache path: %v", err)
	}
	projectCachePath, err := env.GetProjectCachePath("/root", "services/api", "golangci-lint")
	if err != nil {
		t.Fatalf("failed to compute project cache path: %v", err)
	}

	t.Run("nil env returned unchanged", func(t *testing.T) {
		if got := executor.replaceEnvPlaceholders(context.Background(), nil, "", "golangci-lint", ""); got != nil {
			t.Errorf("replaceEnvPlaceholders(nil) = %v, want nil", got)
		}
	})

	t.Run("toolCache resolves to the absolute per-project cache path", func(t *testing.T) {
		got := executor.replaceEnvPlaceholders(context.Background(),
			map[string]string{"GOLANGCI_LINT_CACHE": "{toolCache}"}, "", "golangci-lint", "")
		if got["GOLANGCI_LINT_CACHE"] != rootCachePath {
			t.Errorf("GOLANGCI_LINT_CACHE = %q, want %q", got["GOLANGCI_LINT_CACHE"], rootCachePath)
		}
	})

	t.Run("toolCache uses per-project isolation", func(t *testing.T) {
		got := executor.replaceEnvPlaceholders(context.Background(),
			map[string]string{"GOLANGCI_LINT_CACHE": "{toolCache}"}, "/root/services/api", "golangci-lint", "")
		if got["GOLANGCI_LINT_CACHE"] != projectCachePath {
			t.Errorf("GOLANGCI_LINT_CACHE = %q, want %q", got["GOLANGCI_LINT_CACHE"], projectCachePath)
		}
	})

	t.Run("root and cwd expand in values", func(t *testing.T) {
		got := executor.replaceEnvPlaceholders(context.Background(),
			map[string]string{"ROOT": "{root}", "CWD": "{cwd}/x"}, "/root/services/api", "", "")
		if got["ROOT"] != "/root" {
			t.Errorf("ROOT = %q, want %q", got["ROOT"], "/root")
		}
		if got["CWD"] != "/root/services/api/x" {
			t.Errorf("CWD = %q, want %q", got["CWD"], "/root/services/api/x")
		}
	})

	t.Run("values without placeholders are unchanged", func(t *testing.T) {
		got := executor.replaceEnvPlaceholders(context.Background(), map[string]string{"FOO": "bar"}, "", "golangci-lint", "")
		if got["FOO"] != "bar" {
			t.Errorf("FOO = %q, want %q", got["FOO"], "bar")
		}
	})
}

// TestPlaceholderSetsMatchExecutor guards against drift between the placeholder
// names the config validator (config.ValidateTools) accepts and the ones the
// executor actually substitutes: every allowed placeholder must expand, otherwise
// the validator would pass a token the tool then receives as a broken literal.
func TestPlaceholderSetsMatchExecutor(t *testing.T) {
	executor := NewExecutor("/root", false, false, &mockAppManager{binaries: nil, err: nil, commands: nil}, nil)

	for _, name := range config.ToolArgPlaceholders {
		token := "{" + name + "}"
		got := executor.replacePlaceholders(context.Background(), []string{token}, "f.go", []string{"f.go"}, "/root/p", "tool", "")
		for _, g := range got {
			if strings.Contains(g, token) {
				t.Errorf("arg placeholder %s is validator-allowed but not substituted by the executor", token)
			}
		}
	}

	for _, name := range config.ToolEnvPlaceholders {
		token := "{" + name + "}"
		got := executor.replaceEnvPlaceholders(context.Background(), map[string]string{"V": token}, "/root/p", "tool", "")
		if strings.Contains(got["V"], token) {
			t.Errorf("env placeholder %s is validator-allowed but not substituted by the executor", token)
		}
	}
}

func TestReplacePlaceholders_ToolCacheComputedPerCall(t *testing.T) {
	executor := NewExecutor("/root", false, false, &mockAppManager{binaries: nil, err: nil, commands: nil}, nil)

	t.Run("basic per-call computation", func(t *testing.T) {
		cachePath, err := env.GetProjectCachePath("/root", "", "tsc")
		if err != nil {
			t.Fatalf("failed to compute project cache path: %v", err)
		}

		result := executor.replacePlaceholders(context.Background(), []string{"{toolCache}/foo"}, "", nil, "", "tsc", "")
		if len(result) != 1 {
			t.Fatalf("len(result) = %d, want 1", len(result))
		}
		expected := cachePath + "/foo"
		if result[0] != expected {
			t.Errorf("result[0] = %q, want %q", result[0], expected)
		}
	})

	t.Run("different tools get different cache paths", func(t *testing.T) {
		result1 := executor.replacePlaceholders(context.Background(), []string{"{toolCache}"}, "", nil, "", "tsc", "")
		result2 := executor.replacePlaceholders(context.Background(), []string{"{toolCache}"}, "", nil, "", "eslint", "")

		if len(result1) != 1 || len(result2) != 1 {
			t.Fatalf("unexpected result lengths: %d, %d", len(result1), len(result2))
		}
		if result1[0] == result2[0] {
			t.Errorf("different tools should get different cache paths, both got: %q", result1[0])
		}
	})

	t.Run("different projects get different cache paths", func(t *testing.T) {
		result1 := executor.replacePlaceholders(context.Background(), []string{"{toolCache}"}, "", nil, "/root/packages/frontend", "tsc", "")
		result2 := executor.replacePlaceholders(context.Background(), []string{"{toolCache}"}, "", nil, "/root/packages/backend", "tsc", "")

		if len(result1) != 1 || len(result2) != 1 {
			t.Fatalf("unexpected result lengths: %d, %d", len(result1), len(result2))
		}
		if result1[0] == result2[0] {
			t.Errorf("different projects should get different cache paths, both got: %q", result1[0])
		}
	})

	t.Run("per-project task includes project path in cache", func(t *testing.T) {
		cachePath, err := env.GetProjectCachePath("/root", "packages/frontend", "tsc")
		if err != nil {
			t.Fatalf("failed to compute project cache path: %v", err)
		}

		result := executor.replacePlaceholders(context.Background(), []string{"{toolCache}"}, "", nil, "/root/packages/frontend", "tsc", "")
		if len(result) != 1 {
			t.Fatalf("len(result) = %d, want 1", len(result))
		}
		if result[0] != cachePath {
			t.Errorf("result[0] = %q, want %q", result[0], cachePath)
		}

		wantSuffix := filepath.Join("cache", "packages", "frontend", "tsc")
		if !strings.HasSuffix(result[0], wantSuffix) {
			t.Errorf("cache path should end with %q, got %q", wantSuffix, result[0])
		}
	})

	t.Run("root-level task omits project path from cache", func(t *testing.T) {
		cachePath, err := env.GetProjectCachePath("/root", "", "golangci-lint")
		if err != nil {
			t.Fatalf("failed to compute project cache path: %v", err)
		}

		result := executor.replacePlaceholders(context.Background(), []string{"{toolCache}"}, "", nil, "", "golangci-lint", "")
		if len(result) != 1 {
			t.Fatalf("len(result) = %d, want 1", len(result))
		}
		if result[0] != cachePath {
			t.Errorf("result[0] = %q, want %q", result[0], cachePath)
		}

		wantSuffix := filepath.Join("cache", "golangci-lint")
		if !strings.HasSuffix(result[0], wantSuffix) {
			t.Errorf("cache path should end with %q, got %q", wantSuffix, result[0])
		}
	})

	t.Run("projectPath equal to rootPath treated as root-level", func(t *testing.T) {
		rootResult := executor.replacePlaceholders(context.Background(), []string{"{toolCache}"}, "", nil, "", "tsc", "")
		sameResult := executor.replacePlaceholders(context.Background(), []string{"{toolCache}"}, "", nil, "/root", "tsc", "")

		if len(rootResult) != 1 || len(sameResult) != 1 {
			t.Fatalf("unexpected result lengths: %d, %d", len(rootResult), len(sameResult))
		}
		if rootResult[0] != sameResult[0] {
			t.Errorf("projectPath == rootPath should produce same cache as empty projectPath\ngot:  %q\nwant: %q", sameResult[0], rootResult[0])
		}
	})

	t.Run("empty toolName still produces valid cache path", func(t *testing.T) {
		result := executor.replacePlaceholders(context.Background(), []string{"{toolCache}/output"}, "", nil, "", "", "")
		if len(result) != 1 {
			t.Fatalf("len(result) = %d, want 1", len(result))
		}
		if strings.Contains(result[0], "{toolCache}") {
			t.Errorf("toolCache should be expanded even with empty toolName, got: %q", result[0])
		}
	})
}

func TestGetWorkingDir(t *testing.T) {
	rootPath := "/root"
	executor := NewExecutor(rootPath, false, false, &mockAppManager{binaries: nil, err: nil, commands: nil}, nil)

	tests := []struct {
		name        string
		projectPath string
		expected    string
	}{
		{
			name:        "with project path",
			projectPath: "/root/project/subdir",
			expected:    "/root/project/subdir",
		},
		{
			name:        "without project path",
			projectPath: "",
			expected:    rootPath,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			task := Task{
				perFileCache: "",
				inherited:    toolenv.Inherited{},
				ID:           "",
				ToolName:     "",
				Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
				Operation:    "",
				OpConfig:     config.ToolOperation{App: "", Args: nil, Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil},
				Files:        nil,
				UnitDir:      "",
				UnitMembers:  nil,
				UnitGuards:   nil,
				Coverage:     "",
				ProjectPath:  tt.projectPath,
			}
			result := executor.getWorkingDir(task)
			if result != tt.expected {
				t.Errorf("getWorkingDir() = %q, want %q", result, tt.expected)
			}
		})
	}
}

func TestExecuteDryRun(t *testing.T) {
	appManager := &mockAppManager{
		err:      nil,
		commands: nil,
		binaries: map[string]string{
			"eslint": "/bin/eslint",
		},
	}

	executor := NewExecutor("/root", true, false, appManager, nil)

	plan := &ExecutionPlan{
		ConfigName: "",
		FailOn:     "",
		Skipped:    nil,
		Groups: []TaskGroup{
			{
				Priority: 10,
				Tasks: []Task{
					{
						perFileCache: "",
						inherited:    toolenv.Inherited{},
						ID:           "",
						Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
						ProjectPath:  "",
						UnitDir:      "",
						UnitMembers:  nil,
						UnitGuards:   nil,
						Coverage:     "",
						ToolName:     "eslint",
						Operation:    config.OpFix,
						OpConfig: config.ToolOperation{
							Arity:             "",
							Granularity:       "",
							Globs:             nil,
							ExcludeGlobs:      nil,
							Priority:          0,
							Cache:             nil,
							InvalidateOn:      nil,
							Env:               nil,
							InheritEnv:        nil,
							FailOn:            "",
							Input:             "",
							LSP:               nil,
							Output:            "",
							ManagedConfigRefs: nil,
							App:               "eslint",
							Args:              []string{"--fix", "{file}"},
							Scope:             config.ToolScopePerFile,
						},
						Files: []string{"test.js"},
					},
				},
			},
		},
	}

	results, err := executor.Execute(context.Background(), plan)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	if len(results) != 1 {
		t.Errorf("len(results) = %d, want 1", len(results))
	}

	if !results[0].Success {
		t.Error("result should be successful in dry-run")
	}

	if len(results[0].Results) != 1 {
		t.Errorf("len(Results) = %d, want 1", len(results[0].Results))
	}

	output := results[0].Results[0].Output
	if output == "" {
		t.Error("output should not be empty in dry-run")
	}
}

func TestExecuteBinaryNotFound(t *testing.T) {
	appManager := &mockAppManager{
		binaries: nil,
		commands: nil,
		err:      errors.New("binary not found"),
	}

	executor := NewExecutor("/root", false, false, appManager, nil)

	plan := &ExecutionPlan{
		ConfigName: "",
		FailOn:     "",
		Skipped:    nil,
		Groups: []TaskGroup{
			{
				Priority: 10,
				Tasks: []Task{
					{
						perFileCache: "",
						inherited:    toolenv.Inherited{},
						ID:           "",
						Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
						Files:        nil,
						ProjectPath:  "",
						UnitDir:      "",
						UnitMembers:  nil,
						UnitGuards:   nil,
						Coverage:     "",
						ToolName:     "missing",
						Operation:    config.OpFix,
						OpConfig: config.ToolOperation{
							Args:              nil,
							Arity:             "",
							Granularity:       "",
							Globs:             nil,
							ExcludeGlobs:      nil,
							Priority:          0,
							Cache:             nil,
							InvalidateOn:      nil,
							Env:               nil,
							InheritEnv:        nil,
							FailOn:            "",
							Input:             "",
							LSP:               nil,
							Output:            "",
							ManagedConfigRefs: nil,
							App:               "missing",
							Scope:             config.ToolScopeRepository,
						},
					},
				},
			},
		},
	}

	results, err := executor.Execute(context.Background(), plan)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	if len(results) != 1 {
		t.Errorf("len(results) = %d, want 1", len(results))
	}

	if results[0].Success {
		t.Error("result should fail when binary not found")
	}

	if results[0].Results[0].Error == nil {
		t.Error("result should have error")
	}
}

func TestDetectParallelGroups(t *testing.T) {
	executor := NewExecutor("/root", false, false, &mockAppManager{binaries: nil, err: nil, commands: nil}, nil)

	tasks := []Task{
		{
			perFileCache: "",
			inherited:    toolenv.Inherited{},
			ID:           "",
			Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
			Operation:    "",
			Files:        nil,
			ProjectPath:  "",
			UnitDir:      "",
			UnitMembers:  nil,
			UnitGuards:   nil,
			Coverage:     "",
			ToolName:     "tool1",
			OpConfig: config.ToolOperation{
				App:               "",
				Args:              nil,
				Arity:             "",
				Granularity:       "",
				ExcludeGlobs:      nil,
				Priority:          0,
				Cache:             nil,
				InvalidateOn:      nil,
				Env:               nil,
				InheritEnv:        nil,
				FailOn:            "",
				Input:             "",
				LSP:               nil,
				Output:            "",
				ManagedConfigRefs: nil,
				Scope:             config.ToolScopePerFile,
				Globs:             []string{"*.js"},
			},
		},
		{
			perFileCache: "",
			inherited:    toolenv.Inherited{},
			ID:           "",
			Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
			Operation:    "",
			Files:        nil,
			ProjectPath:  "",
			UnitDir:      "",
			UnitMembers:  nil,
			UnitGuards:   nil,
			Coverage:     "",
			ToolName:     "tool2",
			OpConfig: config.ToolOperation{
				App:               "",
				Args:              nil,
				Arity:             "",
				Granularity:       "",
				ExcludeGlobs:      nil,
				Priority:          0,
				Cache:             nil,
				InvalidateOn:      nil,
				Env:               nil,
				InheritEnv:        nil,
				FailOn:            "",
				Input:             "",
				LSP:               nil,
				Output:            "",
				ManagedConfigRefs: nil,
				Scope:             config.ToolScopePerFile,
				Globs:             []string{"*.ts"},
			},
		},
		{
			perFileCache: "",
			inherited:    toolenv.Inherited{},
			ID:           "",
			Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
			Operation:    "",
			Files:        nil,
			ProjectPath:  "",
			UnitDir:      "",
			UnitMembers:  nil,
			UnitGuards:   nil,
			Coverage:     "",
			ToolName:     "tool3",
			OpConfig: config.ToolOperation{
				App:               "",
				Args:              nil,
				Arity:             "",
				Granularity:       "",
				ExcludeGlobs:      nil,
				Priority:          0,
				Cache:             nil,
				InvalidateOn:      nil,
				Env:               nil,
				InheritEnv:        nil,
				FailOn:            "",
				Input:             "",
				LSP:               nil,
				Output:            "",
				ManagedConfigRefs: nil,
				Scope:             config.ToolScopePerFile,
				Globs:             []string{"*.js"},
			},
		},
	}

	groups := executor.detectParallelGroups(tasks)

	if len(groups) < 1 {
		t.Error("should have at least one parallel group")
	}
}

func TestHasOverlap(t *testing.T) {
	tests := []struct {
		name     string
		task1    Task
		task2    Task
		expected bool
	}{
		{
			name: "whole-project overlaps with everything",
			task1: Task{
				perFileCache: "",
				inherited:    toolenv.Inherited{},
				ID:           "",
				ToolName:     "",
				Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
				Operation:    "",
				Files:        nil,
				ProjectPath:  "",
				UnitDir:      "",
				UnitMembers:  nil,
				UnitGuards:   nil,
				Coverage:     "",
				OpConfig:     config.ToolOperation{App: "", Args: nil, Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Scope: config.ToolScopeRepository},
			},
			task2: Task{
				perFileCache: "",
				inherited:    toolenv.Inherited{},
				ID:           "",
				ToolName:     "",
				Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
				Operation:    "",
				Files:        nil,
				ProjectPath:  "",
				UnitDir:      "",
				UnitMembers:  nil,
				UnitGuards:   nil,
				Coverage:     "",
				OpConfig:     config.ToolOperation{App: "", Args: nil, Arity: "", Granularity: "", ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Scope: config.ToolScopePerFile, Globs: []string{"*.js"}},
			},
			expected: true,
		},
		{
			name: "same globs overlap",
			task1: Task{
				perFileCache: "",
				inherited:    toolenv.Inherited{},
				ID:           "",
				ToolName:     "",
				Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
				Operation:    "",
				Files:        nil,
				ProjectPath:  "",
				UnitDir:      "",
				UnitMembers:  nil,
				UnitGuards:   nil,
				Coverage:     "",
				OpConfig:     config.ToolOperation{App: "", Args: nil, Arity: "", Granularity: "", ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Scope: config.ToolScopePerFile, Globs: []string{"*.js"}},
			},
			task2: Task{
				perFileCache: "",
				inherited:    toolenv.Inherited{},
				ID:           "",
				ToolName:     "",
				Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
				Operation:    "",
				Files:        nil,
				ProjectPath:  "",
				UnitDir:      "",
				UnitMembers:  nil,
				UnitGuards:   nil,
				Coverage:     "",
				OpConfig:     config.ToolOperation{App: "", Args: nil, Arity: "", Granularity: "", ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Scope: config.ToolScopePerFile, Globs: []string{"*.js"}},
			},
			expected: true,
		},
		{
			name: "different globs no overlap",
			task1: Task{
				perFileCache: "",
				inherited:    toolenv.Inherited{},
				ID:           "",
				ToolName:     "",
				Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
				Operation:    "",
				Files:        nil,
				ProjectPath:  "",
				UnitDir:      "",
				UnitMembers:  nil,
				UnitGuards:   nil,
				Coverage:     "",
				OpConfig:     config.ToolOperation{App: "", Args: nil, Arity: "", Granularity: "", ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Scope: config.ToolScopePerFile, Globs: []string{"*.js"}},
			},
			task2: Task{
				perFileCache: "",
				inherited:    toolenv.Inherited{},
				ID:           "",
				ToolName:     "",
				Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
				Operation:    "",
				Files:        nil,
				ProjectPath:  "",
				UnitDir:      "",
				UnitMembers:  nil,
				UnitGuards:   nil,
				Coverage:     "",
				OpConfig:     config.ToolOperation{App: "", Args: nil, Arity: "", Granularity: "", ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Scope: config.ToolScopePerFile, Globs: []string{"*.ts"}},
			},
			expected: false,
		},
		{
			// ExcludeGlobs is intentionally ignored by HasOverlap (see planner.go
			// comment). Two tasks with identical Globs but disjoint ExcludeGlobs
			// must still be reported as overlapping — conservative, since exclude
			// patterns can resolve to overlapping concrete file sets.
			name: "excludeGlobs ignored for overlap (conservative)",
			task1: Task{
				perFileCache: "",
				inherited:    toolenv.Inherited{},
				ID:           "",
				ToolName:     "",
				Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
				Operation:    "",
				Files:        nil,
				ProjectPath:  "",
				UnitDir:      "",
				UnitMembers:  nil,
				UnitGuards:   nil,
				Coverage:     "",
				OpConfig: config.ToolOperation{
					App:               "",
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					Priority:          0,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					Scope:             config.ToolScopePerFile,
					Globs:             []string{"*.go"},
					ExcludeGlobs:      []string{"vendor/**"},
				},
			},
			task2: Task{
				perFileCache: "",
				inherited:    toolenv.Inherited{},
				ID:           "",
				ToolName:     "",
				Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
				Operation:    "",
				Files:        nil,
				ProjectPath:  "",
				UnitDir:      "",
				UnitMembers:  nil,
				UnitGuards:   nil,
				Coverage:     "",
				OpConfig: config.ToolOperation{
					App:               "",
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					Priority:          0,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					Scope:             config.ToolScopePerFile,
					Globs:             []string{"*.go"},
					ExcludeGlobs:      []string{"src/**"},
				},
			},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := HasOverlap(tt.task1, tt.task2)
			if result != tt.expected {
				t.Errorf("HasOverlap() = %v, want %v", result, tt.expected)
			}
		})
	}
}

func TestNewPlanner(t *testing.T) {
	rootPath := "/root"
	cwdPath := "/root/project"
	projectTypes := []string{"node", "go"}
	tools := config.MapOfTools{}
	projectTypesConfig := config.MapOfProjectTypes{}

	planner := NewPlanner(rootPath, cwdPath, projectTypes, tools, projectTypesConfig, nil)

	if planner == nil {
		t.Fatal("NewPlanner() returned nil")
	}

	if planner.rootPath != rootPath {
		t.Errorf("rootPath = %q, want %q", planner.rootPath, rootPath)
	}

	if planner.cwdPath != cwdPath {
		t.Errorf("cwdPath = %q, want %q", planner.cwdPath, cwdPath)
	}

	if len(planner.detectedTypes) != 2 {
		t.Errorf("len(detectedTypes) = %d, want 2", len(planner.detectedTypes))
	}
}

func TestIsApplicableTool(t *testing.T) {
	planner := &Planner{
		rootPath:           "",
		cwdPath:            "",
		tools:              nil,
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedFiles:        nil,
		cachedRel:          nil,
		cachedProjects:     nil,
		cacheInitialized:   false,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		detectedTypes:      []string{"node", "go"},
	}

	tests := []struct {
		name     string
		tool     config.Tool
		expected bool
	}{
		{
			name:     "no project types",
			tool:     config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
			expected: true,
		},
		{
			name: "matching project type",
			tool: config.Tool{
				Name:         "",
				Skip:         false,
				SkipReason:   "",
				Operations:   nil,
				OutputParser: nil,
				ProjectTypes: []string{"node"},
			},
			expected: true,
		},
		{
			name: "non-matching project type",
			tool: config.Tool{
				Name:         "",
				Skip:         false,
				SkipReason:   "",
				Operations:   nil,
				OutputParser: nil,
				ProjectTypes: []string{"rust"},
			},
			expected: false,
		},
		{
			name: "one matching type",
			tool: config.Tool{
				Name:         "",
				Skip:         false,
				SkipReason:   "",
				Operations:   nil,
				OutputParser: nil,
				ProjectTypes: []string{"node", "rust"},
			},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := planner.isApplicableTool(tt.tool)
			if result != tt.expected {
				t.Errorf("isApplicableTool() = %v, want %v", result, tt.expected)
			}
		})
	}
}

func TestFilterFilesByGlobs(t *testing.T) {
	tmpDir := t.TempDir()

	planner := &Planner{
		cwdPath:            "",
		detectedTypes:      nil,
		tools:              nil,
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedFiles:        nil,
		cachedRel:          nil,
		cachedProjects:     nil,
		cacheInitialized:   false,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           tmpDir,
	}

	file1 := filepath.Join(tmpDir, "test.js")
	file2 := filepath.Join(tmpDir, "test.ts")
	file3 := filepath.Join(tmpDir, "test.go")

	files := []string{file1, file2, file3}

	tests := []struct {
		name     string
		globs    []string
		expected int
	}{
		{
			name:     "match js files",
			globs:    []string{"*.js"},
			expected: 1,
		},
		{
			name:     "match js and ts files",
			globs:    []string{"*.js", "*.ts"},
			expected: 2,
		},
		{
			name:     "match all files",
			globs:    []string{"*"},
			expected: 3,
		},
		{
			name:     "no match",
			globs:    []string{"*.py"},
			expected: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := planner.filterFilesByGlobs(files, tt.globs)
			if len(result) != tt.expected {
				t.Errorf("len(result) = %d, want %d", len(result), tt.expected)
			}
		})
	}
}

func TestExcludeFilesByGlobs(t *testing.T) {
	tmpDir := t.TempDir()

	planner := &Planner{
		cwdPath:            "",
		detectedTypes:      nil,
		tools:              nil,
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedFiles:        nil,
		cachedRel:          nil,
		cachedProjects:     nil,
		cacheInitialized:   false,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           tmpDir,
	}

	fileJS := filepath.Join(tmpDir, "test.js")
	fileTS := filepath.Join(tmpDir, "test.ts")
	fileGO := filepath.Join(tmpDir, "test.go")
	fileVendor := filepath.Join(tmpDir, "vendor", "lib.go")
	fileVendorDeep := filepath.Join(tmpDir, "vendor", "nested", "deep", "lib.go")

	files := []string{fileJS, fileTS, fileGO, fileVendor, fileVendorDeep}

	tests := []struct {
		name         string
		excludeGlobs []string
		want         []string
	}{
		{
			name:         "nil excludes is a no-op",
			excludeGlobs: nil,
			want:         files,
		},
		{
			name:         "empty excludes is a no-op",
			excludeGlobs: []string{},
			want:         files,
		},
		{
			name:         "single pattern excludes matching files",
			excludeGlobs: []string{"*.js"},
			want:         []string{fileTS, fileGO, fileVendor, fileVendorDeep},
		},
		{
			name:         "multiple patterns exclude their union",
			excludeGlobs: []string{"*.js", "*.ts"},
			want:         []string{fileGO, fileVendor, fileVendorDeep},
		},
		{
			name:         "doublestar pattern excludes nested files at any depth",
			excludeGlobs: []string{"vendor/**"},
			want:         []string{fileJS, fileTS, fileGO},
		},
		{
			name:         "exclude all files",
			excludeGlobs: []string{"**"},
			want:         []string{},
		},
		{
			name:         "non-matching pattern excludes nothing",
			excludeGlobs: []string{"*.py"},
			want:         files,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := planner.excludeFilesByGlobs(files, tt.excludeGlobs)
			if !equalStringSlices(result, tt.want) {
				t.Errorf("result = %v, want %v", result, tt.want)
			}
		})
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

func TestCollectTasksPerFileWithExcludeGlobs(t *testing.T) {
	root := "/repo"
	cwd := "/repo"

	tools := config.MapOfTools{
		"prettier": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "prettier",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpFix: {
					Arity:             "",
					Granularity:       "",
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "prettier",
					Args:              []string{"--write", "{file}"},
					Scope:             config.ToolScopePerFile,
					Priority:          10,
					Globs:             []string{"**/*.js", "**/*.ts"},
					ExcludeGlobs:      []string{"vendor/**", "**/*.min.js"},
				},
			},
		},
	}

	planner := &Planner{
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            cwd,
		detectedTypes:      []string{},
		tools:              tools,
		cachedFiles: []string{
			"/repo/src/app.js",
			"/repo/src/util.ts",
			"/repo/src/bundle.min.js",
			"/repo/vendor/lib.js",
			"/repo/vendor/nested/lib.ts",
		},
		cachedProjects:   []project.ProjectLocation{},
		cacheInitialized: true,
	}

	tasks, _ := planner.collectTasks(context.Background(), config.OpFix, Selection{Mode: 0, Dir: "", Paths: nil})

	// Only src/app.js and src/util.ts should survive after excludeGlobs filter.
	if len(tasks) != 2 {
		t.Fatalf("expected 2 tasks (vendor and min.js excluded), got %d", len(tasks))
	}

	for _, task := range tasks {
		if len(task.Files) != 1 {
			t.Fatalf("expected 1 file per task, got %d", len(task.Files))
		}
		file := task.Files[0]
		if strings.HasPrefix(file, "/repo/vendor/") {
			t.Errorf("file %q should have been excluded by vendor/** pattern", file)
		}
		if strings.HasSuffix(file, ".min.js") {
			t.Errorf("file %q should have been excluded by **/*.min.js pattern", file)
		}
	}
}

func TestCollectTasksRepositoryWithExcludeGlobs(t *testing.T) {
	root := "/repo"
	cwd := "/repo"

	tools := config.MapOfTools{
		"eslint": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "eslint",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "eslint",
					Scope:             config.ToolScopeRepository,
					Priority:          10,
					Globs:             []string{"**/*.js"},
					ExcludeGlobs:      []string{"vendor/**"},
				},
			},
		},
	}

	planner := &Planner{
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            cwd,
		detectedTypes:      []string{},
		tools:              tools,
		cachedFiles: []string{
			"/repo/src/app.js",
			"/repo/src/lib/helper.js",
			"/repo/vendor/jquery.js",
			"/repo/vendor/nested/lib.js",
		},
		cachedProjects:   []project.ProjectLocation{},
		cacheInitialized: true,
	}

	tasks, _ := planner.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})

	if len(tasks) != 1 {
		t.Fatalf("expected 1 repository-scope task, got %d", len(tasks))
	}

	if len(tasks[0].Files) != 2 {
		t.Errorf("expected 2 files after exclusion (vendor/** removed), got %d: %v",
			len(tasks[0].Files), tasks[0].Files)
	}

	for _, file := range tasks[0].Files {
		if strings.HasPrefix(file, "/repo/vendor/") {
			t.Errorf("file %q should have been excluded by vendor/** pattern", file)
		}
	}
}

// TestBuildIgnoreMatcherMalformedFileFails pins that a malformed .datamitsuignore
// is a hard error, not a silent warning: otherwise the whole file's rules would
// be dropped and tools would run on paths the user meant to exclude.
func TestBuildIgnoreMatcherMalformedFileFails(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".datamitsuignore")
	if err := os.WriteFile(path, []byte("**/*: eslint\nbad line without colon\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	planner := &Planner{
		detectedTypes:      nil,
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            root,
		tools:              config.MapOfTools{},
		cachedFiles:        []string{path},
		cachedProjects:     []project.ProjectLocation{},
		cacheInitialized:   true,
	}

	_, err := planner.buildIgnoreMatcher()
	if err == nil {
		t.Fatal("expected hard error for malformed .datamitsuignore, got nil")
	}
	if !strings.Contains(err.Error(), ".datamitsuignore") {
		t.Errorf("error should name the offending file, got: %v", err)
	}
}

// TestCollectTasksRepositoryHonorsFileSpecificIgnore pins that a file-specific
// .datamitsuignore rule prunes individual files from a repository-scoped batch.
// Regression: previously only catch-all globs (which match the synthetic
// IsProjectDisabled probe) could affect repository/per-project tools, so a rule
// like "**/foo.toml: oxfmt" was silently ignored and the file stayed in the batch.
func TestCollectTasksRepositoryHonorsFileSpecificIgnore(t *testing.T) {
	root := "/repo"
	cwd := "/repo"

	tools := config.MapOfTools{
		"eslint": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "eslint",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "eslint",
					Scope:             config.ToolScopeRepository,
					Priority:          10,
					Globs:             []string{"**/*.js"},
				},
			},
		},
	}

	planner := &Planner{
		projectTypesConfig: nil,
		platformChecker:    nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            cwd,
		detectedTypes:      []string{},
		tools:              tools,
		extraIgnoreRules:   []string{"**/skip.js: eslint"},
		cachedFiles: []string{
			"/repo/src/app.js",
			"/repo/src/skip.js",
			"/repo/src/lib/helper.js",
		},
		cachedProjects:   []project.ProjectLocation{},
		cacheInitialized: true,
	}
	builtMatcher, buildErr := planner.buildIgnoreMatcher()
	if buildErr != nil {
		t.Fatalf("buildIgnoreMatcher: %v", buildErr)
	}
	planner.ignoreMatcher = builtMatcher

	tasks, _ := planner.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})

	if len(tasks) != 1 {
		t.Fatalf("expected 1 repository-scope task, got %d", len(tasks))
	}
	for _, file := range tasks[0].Files {
		if file == "/repo/src/skip.js" {
			t.Errorf("file %q should have been pruned by file-specific ignore rule", file)
		}
	}
	if len(tasks[0].Files) != 2 {
		t.Errorf("expected 2 files after ignore pruning, got %d: %v",
			len(tasks[0].Files), tasks[0].Files)
	}
}

// TestCollectTasksRepositoryHonorsSubdirReEnable pins that a catch-all disable
// combined with a subdir re-enable runs a repository-scoped tool on the
// re-enabled files instead of skipping it entirely. Regression: the root-only
// IsProjectDisabled early-skip could not see the inversion and dropped the tool.
func TestCollectTasksRepositoryHonorsSubdirReEnable(t *testing.T) {
	root := "/repo"
	cwd := "/repo"

	tools := config.MapOfTools{
		"yamlfmt": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "yamlfmt",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "yamlfmt",
					Scope:             config.ToolScopeRepository,
					Priority:          10,
					Globs:             []string{"**/*.yaml"},
				},
			},
		},
	}

	planner := &Planner{
		projectTypesConfig: nil,
		platformChecker:    nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            cwd,
		detectedTypes:      []string{},
		tools:              tools,
		extraIgnoreRules:   []string{"**/*: yamlfmt", "!config/**/*: yamlfmt"},
		cachedFiles: []string{
			"/repo/app.yaml",
			"/repo/config/ci.yaml",
		},
		cachedProjects:   []project.ProjectLocation{},
		cacheInitialized: true,
	}
	builtMatcher, buildErr := planner.buildIgnoreMatcher()
	if buildErr != nil {
		t.Fatalf("buildIgnoreMatcher: %v", buildErr)
	}
	planner.ignoreMatcher = builtMatcher

	tasks, _ := planner.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})

	if len(tasks) != 1 {
		t.Fatalf("expected 1 repository-scope task (re-enabled config/), got %d", len(tasks))
	}
	if len(tasks[0].Files) != 1 || tasks[0].Files[0] != "/repo/config/ci.yaml" {
		t.Errorf("expected only re-enabled /repo/config/ci.yaml, got %v", tasks[0].Files)
	}
}

func TestCollectTasksPerProjectWithExcludeGlobs(t *testing.T) {
	root := "/repo"
	cwd := "/repo"

	tools := config.MapOfTools{
		"go-lint": {
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "go-lint",
			ProjectTypes: []string{"go"},
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "golangci-lint",
					Scope:             config.ToolScopePerProject,
					Priority:          10,
					Globs:             []string{"**/*.go"},
					ExcludeGlobs:      []string{"**/*_generated.go"},
				},
			},
		},
	}

	planner := &Planner{
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            cwd,
		detectedTypes:      []string{"go"},
		tools:              tools,
		cachedFiles: []string{
			"/repo/services/api/main.go",
			"/repo/services/api/api_generated.go",
			"/repo/services/web/server.go",
			"/repo/services/web/types_generated.go",
		},
		cachedProjects: []project.ProjectLocation{
			{Type: "go", Path: "/repo/services/api"},
			{Type: "go", Path: "/repo/services/web"},
		},
		cacheInitialized: true,
	}

	tasks, _ := planner.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})

	if len(tasks) != 2 {
		t.Fatalf("expected 2 tasks (one per detected go project), got %d", len(tasks))
	}

	byProject := map[string][]string{}
	for _, task := range tasks {
		byProject[task.ProjectPath] = task.Files
		for _, f := range task.Files {
			if strings.HasSuffix(f, "_generated.go") {
				t.Errorf("file %q should have been excluded by **/*_generated.go pattern", f)
			}
		}
	}

	wantPerProject := map[string]string{
		"/repo/services/api": "/repo/services/api/main.go",
		"/repo/services/web": "/repo/services/web/server.go",
	}
	for projectPath, wantFile := range wantPerProject {
		files, ok := byProject[projectPath]
		if !ok {
			t.Errorf("no task emitted for project %q", projectPath)
			continue
		}
		if len(files) != 1 || files[0] != wantFile {
			t.Errorf("project %q files = %v, want [%q]", projectPath, files, wantFile)
		}
	}
}

func TestCollectTasksNilGlobsWithExcludeGlobs(t *testing.T) {
	// When Globs is nil, datamitsu does not enumerate files for the task — the
	// tool handles its own file discovery. ExcludeGlobs therefore has no effect
	// in this case (documented in website/docs/guides/tooling-system.md). This
	// test pins that behavior: task is emitted with Files == nil regardless of
	// ExcludeGlobs.
	root := "/repo"
	cwd := "/repo"

	tools := config.MapOfTools{
		"whole-repo-tool": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "whole-repo-tool",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "whole-repo-tool",
					Scope:             config.ToolScopeRepository,
					Priority:          10,
					Globs:             nil,
					ExcludeGlobs:      []string{"vendor/**"},
				},
			},
		},
	}

	planner := &Planner{
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            cwd,
		detectedTypes:      []string{},
		tools:              tools,
		cachedFiles: []string{
			"/repo/src/app.js",
			"/repo/vendor/jquery.js",
		},
		cachedProjects:   []project.ProjectLocation{},
		cacheInitialized: true,
	}

	tasks, _ := planner.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})

	if len(tasks) != 1 {
		t.Fatalf("expected 1 task (nil globs still emits repository-scope task), got %d", len(tasks))
	}
	if len(tasks[0].Files) != 0 {
		t.Errorf("expected empty Files when Globs is nil (tool handles its own discovery), got %v", tasks[0].Files)
	}
}

func TestPlan(t *testing.T) {
	tmpDir := t.TempDir()

	tools := config.MapOfTools{
		"tool1": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "tool1",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					Globs:             nil,
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "tool1",
					Scope:             config.ToolScopeRepository,
					Priority:          10,
				},
			},
		},
		"tool2": {
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "tool2",
			ProjectTypes: []string{"rust"},
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					Globs:             nil,
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "tool2",
					Scope:             config.ToolScopeRepository,
					Priority:          20,
				},
			},
		},
	}

	planner := NewPlanner(tmpDir, tmpDir, []string{"node"}, tools, config.MapOfProjectTypes{}, nil)

	plan, err := planner.Plan(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil}, nil)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}

	if plan == nil {
		t.Fatal("Plan() returned nil")
	}

	if len(plan.Groups) != 1 {
		t.Errorf("len(Groups) = %d, want 1", len(plan.Groups))
	}

	if plan.Groups[0].Priority != 10 {
		t.Errorf("Priority = %d, want 10", plan.Groups[0].Priority)
	}
}

func TestCollectTasks(t *testing.T) {
	tmpDir := t.TempDir()

	tools := config.MapOfTools{
		"tool1": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "tool1",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					Globs:             nil,
					ExcludeGlobs:      nil,
					Priority:          0,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "tool1",
					Scope:             config.ToolScopeRepository,
				},
			},
		},
	}

	planner := NewPlanner(tmpDir, tmpDir, []string{}, tools, config.MapOfProjectTypes{}, nil)

	tasks, _ := planner.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})

	if len(tasks) != 1 {
		t.Errorf("len(tasks) = %d, want 1", len(tasks))
	}

	if tasks[0].ToolName != "tool1" {
		t.Errorf("ToolName = %q, want %q", tasks[0].ToolName, "tool1")
	}
}

func TestCollectTasksRepositoryScope(t *testing.T) {
	tmpDir := t.TempDir()
	subDir := filepath.Join(tmpDir, "subdir")
	_ = os.MkdirAll(subDir, 0o755)

	tools := config.MapOfTools{
		"tool1": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "tool1",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					Globs:             nil,
					ExcludeGlobs:      nil,
					Priority:          0,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "tool1",
					Scope:             config.ToolScopeRepository,
				},
			},
		},
	}

	t.Run("root path", func(t *testing.T) {
		planner := NewPlanner(tmpDir, tmpDir, []string{}, tools, config.MapOfProjectTypes{}, nil)
		tasks, _ := planner.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})

		if len(tasks) != 1 {
			t.Errorf("len(tasks) = %d, want 1", len(tasks))
		}
	})

	t.Run("staged file at root", func(t *testing.T) {
		planner := NewPlanner(tmpDir, tmpDir, nil, tools, config.MapOfProjectTypes{}, nil)
		selection := NewSelection(tmpDir, tmpDir, []string{filepath.Join(tmpDir, "file.txt")}, true)
		tasks, skipped := planner.collectTasks(t.Context(), config.OpLint, selection)
		if len(tasks) != 0 || len(skipped) != 1 || skipped[0].Reason != SkipReasonNotNarrowable {
			t.Fatalf("expected repository tool to be skipped for a staged file; tasks = %v, skipped = %v", tasks, skipped)
		}
	})

	t.Run("subdirectory path", func(t *testing.T) {
		planner := NewPlanner(tmpDir, subDir, []string{}, tools, config.MapOfProjectTypes{}, nil)
		tasks, _ := planner.collectTasks(context.Background(), config.OpLint, NewSelection(tmpDir, subDir, nil, false))

		if len(tasks) != 0 {
			t.Errorf("len(tasks) = %d, want 0 (repository scope skipped when cwd != root)", len(tasks))
		}
	})
}

// TestCollectTasksRepositoryScopeRespectsDatamitsuignore pins that a catch-all
// .datamitsuignore rule (e.g. the opt-in-tools generated file) disables
// repository-scoped tools too — not just per-file and per-project tools. This is
// the disabling guarantee the opt-in-tools feature depends on for tools like
// golangci-lint.
func TestCollectTasksRepositoryScopeRespectsDatamitsuignore(t *testing.T) {
	root := "/repo"
	cwd := "/repo"

	tools := config.MapOfTools{
		"golangci-lint": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "golangci-lint",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					Globs:             nil,
					ExcludeGlobs:      nil,
					Priority:          0,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "golangci-lint",
					Scope:             config.ToolScopeRepository,
				},
			},
		},
	}

	newPlanner := func(rule string) *Planner {
		m := datamitsuignore.NewMatcher()
		if err := m.AddFile(rule); err != nil {
			t.Fatalf("AddFile(%q) error = %v", rule, err)
		}
		return &Planner{
			projectTypesConfig: nil,
			platformChecker:    nil,
			extraIgnoreRules:   nil,
			cachedRel:          nil,
			seedFiles:          nil,
			globCacheMu:        sync.Mutex{},
			globCache:          nil,
			unitCacheMu:        sync.Mutex{},
			memberCache:        nil,
			guardCache:         nil,
			execution:          nil,
			widenOverride:      "",
			timings:            nil,
			rootPath:           root,
			cwdPath:            cwd,
			detectedTypes:      []string{},
			tools:              tools,
			cachedFiles:        []string{"/repo/main.go"},
			cachedProjects:     []project.ProjectLocation{},
			cacheInitialized:   true,
			ignoreMatcher:      m,
		}
	}

	t.Run("catch-all rule disables repository-scoped tool", func(t *testing.T) {
		p := newPlanner("**/*: golangci-lint\n")
		tasks, _ := p.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})
		if len(tasks) != 0 {
			t.Errorf("repository-scoped tool should be disabled by '**/*: golangci-lint', got %d task(s)", len(tasks))
		}
	})

	t.Run("non-matching rule leaves repository-scoped tool enabled", func(t *testing.T) {
		p := newPlanner("**/*: other-tool\n")
		tasks, _ := p.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})
		if len(tasks) != 1 {
			t.Fatalf("repository-scoped tool should run when no rule matches, got %d task(s)", len(tasks))
		}
		if tasks[0].ToolName != "golangci-lint" {
			t.Errorf("ToolName = %q, want %q", tasks[0].ToolName, "golangci-lint")
		}
	})
}

// TestCollectTasksPerProjectScopeRespectsDatamitsuignore pins that a catch-all
// .datamitsuignore rule disables per-project tools even when every project of the
// tool's type is filtered out. Without the guard, the per-project planner's
// fallback resurrects the tool with the full file list, bypassing
// .datamitsuignore — the bug this fix targets (Site B, len(tasks) == 0).
func TestCollectTasksPerProjectScopeRespectsDatamitsuignore(t *testing.T) {
	root := "/repo"
	cwd := "/repo"

	tools := config.MapOfTools{
		"prettier": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "prettier",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Priority:          0,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "prettier",
					Scope:             config.ToolScopePerProject,
					Globs:             []string{"**/*.js"},
				},
			},
		},
	}

	newPlanner := func(rule string) *Planner {
		m := datamitsuignore.NewMatcher()
		if err := m.AddFile(rule); err != nil {
			t.Fatalf("AddFile(%q) error = %v", rule, err)
		}
		return &Planner{
			projectTypesConfig: nil,
			platformChecker:    nil,
			extraIgnoreRules:   nil,
			cachedRel:          nil,
			seedFiles:          nil,
			globCacheMu:        sync.Mutex{},
			globCache:          nil,
			unitCacheMu:        sync.Mutex{},
			memberCache:        nil,
			guardCache:         nil,
			execution:          nil,
			widenOverride:      "",
			timings:            nil,
			rootPath:           root,
			cwdPath:            cwd,
			detectedTypes:      []string{},
			tools:              tools,
			cachedFiles:        []string{"/repo/src/index.js"},
			cachedProjects:     []project.ProjectLocation{{Path: "/repo", Type: "node"}},
			cacheInitialized:   true,
			ignoreMatcher:      m,
		}
	}

	t.Run("catch-all disables per-project tool", func(t *testing.T) {
		p := newPlanner("**/*: prettier\n")
		tasks, _ := p.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})
		if len(tasks) != 0 {
			t.Errorf("per-project tool should be disabled by '**/*: prettier', got %d task(s)", len(tasks))
		}
	})

	t.Run("non-matching rule keeps per-project tool", func(t *testing.T) {
		p := newPlanner("**/*: other-tool\n")
		tasks, _ := p.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})
		if len(tasks) != 1 {
			t.Fatalf("per-project tool should run when no rule matches, got %d task(s)", len(tasks))
		}
		if tasks[0].ToolName != "prettier" {
			t.Errorf("ToolName = %q, want %q", tasks[0].ToolName, "prettier")
		}
	})
}

// TestCollectTasksPerProjectScopeNoProjectsRespectsDatamitsuignore pins that a
// catch-all .datamitsuignore rule disables a per-project tool even when NO
// projects are detected (cachedProjects empty → filteredLocations empty).
// Without the guard, the empty-locations fallback resurrects the tool with the
// full file list, bypassing .datamitsuignore — Site A (len(filteredLocations) == 0).
func TestCollectTasksPerProjectScopeNoProjectsRespectsDatamitsuignore(t *testing.T) {
	root := "/repo"
	cwd := "/repo"

	tools := config.MapOfTools{
		"prettier": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "prettier",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Priority:          0,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "prettier",
					Scope:             config.ToolScopePerProject,
					Globs:             []string{"**/*.js"},
				},
			},
		},
	}

	newPlanner := func(rule string) *Planner {
		m := datamitsuignore.NewMatcher()
		if err := m.AddFile(rule); err != nil {
			t.Fatalf("AddFile(%q) error = %v", rule, err)
		}
		return &Planner{
			projectTypesConfig: nil,
			platformChecker:    nil,
			extraIgnoreRules:   nil,
			cachedRel:          nil,
			seedFiles:          nil,
			globCacheMu:        sync.Mutex{},
			globCache:          nil,
			unitCacheMu:        sync.Mutex{},
			memberCache:        nil,
			guardCache:         nil,
			execution:          nil,
			widenOverride:      "",
			timings:            nil,
			rootPath:           root,
			cwdPath:            cwd,
			detectedTypes:      []string{},
			tools:              tools,
			cachedFiles:        []string{"/repo/src/index.js"},
			cachedProjects:     []project.ProjectLocation{},
			cacheInitialized:   true,
			ignoreMatcher:      m,
		}
	}

	t.Run("catch-all disables tool when no projects detected", func(t *testing.T) {
		p := newPlanner("**/*: prettier\n")
		tasks, _ := p.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})
		if len(tasks) != 0 {
			t.Errorf("per-project tool should be disabled by '**/*: prettier', got %d task(s)", len(tasks))
		}
	})

	t.Run("non-matching rule keeps tool when no projects detected", func(t *testing.T) {
		p := newPlanner("**/*: other-tool\n")
		tasks, _ := p.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})
		if len(tasks) != 1 {
			t.Fatalf("per-project tool should run when no rule matches, got %d task(s)", len(tasks))
		}
		if tasks[0].ToolName != "prettier" {
			t.Errorf("ToolName = %q, want %q", tasks[0].ToolName, "prettier")
		}
	})
}

func TestGroupByPriority(t *testing.T) {
	planner := &Planner{rootPath: "", cwdPath: "", detectedTypes: nil, tools: nil, projectTypesConfig: nil, platformChecker: nil, extraIgnoreRules: nil, cachedFiles: nil, cachedRel: nil, cachedProjects: nil, cacheInitialized: false, seedFiles: nil, globCacheMu: sync.Mutex{}, globCache: nil, unitCacheMu: sync.Mutex{}, memberCache: nil, guardCache: nil, ignoreMatcher: nil, execution: nil, widenOverride: "", timings: nil}

	tasks := []Task{
		{
			perFileCache: "",
			inherited:    toolenv.Inherited{},
			ID:           "",
			Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
			Operation:    "",
			Files:        nil,
			ProjectPath:  "",
			UnitDir:      "",
			UnitMembers:  nil,
			UnitGuards:   nil,
			Coverage:     "",
			ToolName:     "tool1",
			OpConfig:     config.ToolOperation{App: "", Args: nil, Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Priority: 20},
		},
		{
			perFileCache: "",
			inherited:    toolenv.Inherited{},
			ID:           "",
			Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
			Operation:    "",
			Files:        nil,
			ProjectPath:  "",
			UnitDir:      "",
			UnitMembers:  nil,
			UnitGuards:   nil,
			Coverage:     "",
			ToolName:     "tool2",
			OpConfig:     config.ToolOperation{App: "", Args: nil, Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Priority: 10},
		},
		{
			perFileCache: "",
			inherited:    toolenv.Inherited{},
			ID:           "",
			Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
			Operation:    "",
			Files:        nil,
			ProjectPath:  "",
			UnitDir:      "",
			UnitMembers:  nil,
			UnitGuards:   nil,
			Coverage:     "",
			ToolName:     "tool3",
			OpConfig:     config.ToolOperation{App: "", Args: nil, Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Priority: 10},
		},
	}

	groups := planner.groupByPriority(tasks)

	if len(groups) != 2 {
		t.Errorf("len(groups) = %d, want 2", len(groups))
	}

	if groups[0].Priority != 10 {
		t.Errorf("groups[0].Priority = %d, want 10", groups[0].Priority)
	}

	if groups[1].Priority != 20 {
		t.Errorf("groups[1].Priority = %d, want 20", groups[1].Priority)
	}

	if len(groups[0].Tasks) != 2 {
		t.Errorf("len(groups[0].Tasks) = %d, want 2", len(groups[0].Tasks))
	}
}

func TestBuildCommandEnvMerge(t *testing.T) {
	tmpDir := t.TempDir()
	appManager := &mockAppManager{
		err:      nil,
		commands: nil,
		binaries: map[string]string{"testcmd": "/bin/testcmd"},
	}
	executor := NewExecutor(tmpDir, false, false, appManager, nil)

	t.Run("no extra env: the process environment, stripped, with NO_COLOR=1", func(t *testing.T) {
		t.Setenv("TOOLENV_KEPT", "k")
		t.Setenv("GITHUB_ACTIONS", "true")
		t.Setenv("FORCE_COLOR", "1")
		cmdInfo := &binmanager.CommandInfo{
			Args:           nil,
			Env:            nil,
			Artifact:       "",
			ToolCacheDir:   "",
			ToolCacheSlots: nil,
			RequiredPaths:  nil,
			Type:           "binary",
			Command:        "/bin/echo",
		}
		cmd := executor.buildCommand(context.Background(), cmdInfo, []string{"hello"}, tmpDir, nil, toolenv.Inherited{})
		if !slices.Contains(cmd.Env, "TOOLENV_KEPT=k") || !slices.Contains(cmd.Env, "NO_COLOR=1") {
			t.Errorf("cmd.Env = %v, want the process environment and NO_COLOR=1", cmd.Env)
		}
		for _, kv := range cmd.Env {
			if strings.HasPrefix(kv, "GITHUB_ACTIONS=") || strings.HasPrefix(kv, "FORCE_COLOR=") {
				t.Errorf("cmd.Env carries %s", kv)
			}
		}
	})

	t.Run("inherited pairs come back", func(t *testing.T) {
		t.Setenv("GITHUB_ACTIONS", "true")
		cmdInfo := &binmanager.CommandInfo{Args: nil, Env: nil, Artifact: "", ToolCacheDir: "", ToolCacheSlots: nil, RequiredPaths: nil, Type: "binary", Command: "/bin/echo"}
		inherited := toolenv.Capture(os.Environ(), []string{"GITHUB_ACTIONS"})
		cmd := executor.buildCommand(context.Background(), cmdInfo, nil, tmpDir, nil, inherited)
		if !slices.Contains(cmd.Env, "GITHUB_ACTIONS=true") {
			t.Errorf("cmd.Env = %v, want the inherited GITHUB_ACTIONS", cmd.Env)
		}
	})

	// The cache identities are taken from the capture, so a process must get
	// the captured state even when the environment moved since.
	t.Run("the capture wins over a later environment", func(t *testing.T) {
		t.Setenv("TOOLENV_MODE", "early")
		inherited := toolenv.Capture(os.Environ(), []string{"TOOLENV_MODE", "TOOLENV_LATE"})
		t.Setenv("TOOLENV_MODE", "late")
		t.Setenv("TOOLENV_LATE", "1")
		cmdInfo := &binmanager.CommandInfo{Args: nil, Env: nil, Artifact: "", ToolCacheDir: "", ToolCacheSlots: nil, RequiredPaths: nil, Type: "binary", Command: "/bin/echo"}
		cmd := executor.buildCommand(context.Background(), cmdInfo, nil, tmpDir, nil, inherited)
		if !slices.Contains(cmd.Env, "TOOLENV_MODE=early") {
			t.Errorf("cmd.Env = %v, want the captured TOOLENV_MODE", cmd.Env)
		}
		for _, kv := range cmd.Env {
			if strings.HasPrefix(kv, "TOOLENV_LATE=") {
				t.Errorf("cmd.Env carries %s, absent when captured", kv)
			}
		}
	})

	t.Run("app env applied", func(t *testing.T) {
		cmdInfo := &binmanager.CommandInfo{
			Args:           nil,
			Artifact:       "",
			ToolCacheDir:   "",
			ToolCacheSlots: nil,
			RequiredPaths:  nil,
			Type:           "shell",
			Command:        "/bin/echo",
			Env:            map[string]string{"APP_VAR": "app_value"},
		}
		cmd := executor.buildCommand(context.Background(), cmdInfo, nil, tmpDir, nil, toolenv.Inherited{})
		found := false
		for _, e := range cmd.Env {
			if e == "APP_VAR=app_value" {
				found = true
			}
		}
		if !found {
			t.Error("expected APP_VAR=app_value in cmd.Env")
		}
	})

	t.Run("bun command prepends runtime args", func(t *testing.T) {
		cmdInfo := &binmanager.CommandInfo{
			Env:            nil,
			Artifact:       "",
			ToolCacheDir:   "",
			ToolCacheSlots: nil,
			RequiredPaths:  nil,
			Type:           "bun",
			Command:        "/bin/echo",
			Args:           []string{"--no-install", "cli.js"},
		}
		cmd := executor.buildCommand(context.Background(), cmdInfo, []string{"--fix"}, tmpDir, nil, toolenv.Inherited{})
		want := []string{"/bin/echo", "--no-install", "cli.js", "--fix"}
		if !reflect.DeepEqual(cmd.Args, want) {
			t.Errorf("bun command args = %v, want %v", cmd.Args, want)
		}
	})

	t.Run("tool op env overrides app env", func(t *testing.T) {
		cmdInfo := &binmanager.CommandInfo{
			Args:           nil,
			Artifact:       "",
			ToolCacheDir:   "",
			ToolCacheSlots: nil,
			RequiredPaths:  nil,
			Type:           "shell",
			Command:        "/bin/echo",
			Env:            map[string]string{"SHARED": "app"},
		}
		toolOpEnv := map[string]string{"SHARED": "tool"}
		cmd := executor.buildCommand(context.Background(), cmdInfo, nil, tmpDir, toolOpEnv, toolenv.Inherited{})
		for _, e := range cmd.Env {
			if e == "SHARED=app" {
				t.Error("app env SHARED should be overridden by tool op env")
			}
		}
		found := false
		for _, e := range cmd.Env {
			if e == "SHARED=tool" {
				found = true
			}
		}
		if !found {
			t.Error("expected SHARED=tool in cmd.Env")
		}
	})
}

func TestFailFastStopsNewTasks(t *testing.T) {
	tmpDir := t.TempDir()

	appManager := &mockAppManager{
		binaries: nil,
		err:      nil,
		commands: map[string]*binmanager.CommandInfo{
			"failing-tool": {
				Env:            nil,
				Artifact:       "",
				ToolCacheDir:   "",
				ToolCacheSlots: nil,
				RequiredPaths:  nil,
				Type:           "shell",
				Command:        "/bin/sh",
				Args:           []string{"-c", "exit 1"},
			},
			"should-not-run": {
				Env:            nil,
				Artifact:       "",
				ToolCacheDir:   "",
				ToolCacheSlots: nil,
				RequiredPaths:  nil,
				Type:           "shell",
				Command:        "/bin/sh",
				Args:           []string{"-c", "echo ran"},
			},
		},
	}

	executor := NewExecutor(tmpDir, false, true, appManager, nil)

	var startedTools []string
	var mu sync.Mutex
	executor.SetTaskStartCallback(func(_, toolName, relativeDir string) {
		mu.Lock()
		startedTools = append(startedTools, toolName)
		mu.Unlock()
	})

	// Two groups with different priorities: group 1 (priority 10) fails,
	// group 2 (priority 20) should never start
	plan := &ExecutionPlan{
		ConfigName: "",
		FailOn:     "",
		Skipped:    nil,
		Groups: []TaskGroup{
			{
				Priority: 10,
				Tasks: []Task{
					{
						perFileCache: "",
						inherited:    toolenv.Inherited{},
						ID:           "",
						Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
						Files:        nil,
						ProjectPath:  "",
						UnitDir:      "",
						UnitMembers:  nil,
						UnitGuards:   nil,
						Coverage:     "",
						ToolName:     "failing-tool",
						Operation:    config.OpLint,
						OpConfig: config.ToolOperation{
							Args:              nil,
							Arity:             "",
							Granularity:       "",
							Globs:             nil,
							ExcludeGlobs:      nil,
							Cache:             nil,
							InvalidateOn:      nil,
							Env:               nil,
							InheritEnv:        nil,
							FailOn:            "",
							Input:             "",
							LSP:               nil,
							Output:            "",
							ManagedConfigRefs: nil,
							App:               "failing-tool",
							Scope:             config.ToolScopeRepository,
							Priority:          10,
						},
					},
				},
			},
			{
				Priority: 20,
				Tasks: []Task{
					{
						perFileCache: "",
						inherited:    toolenv.Inherited{},
						ID:           "",
						Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
						Files:        nil,
						ProjectPath:  "",
						UnitDir:      "",
						UnitMembers:  nil,
						UnitGuards:   nil,
						Coverage:     "",
						ToolName:     "should-not-run",
						Operation:    config.OpLint,
						OpConfig: config.ToolOperation{
							Args:              nil,
							Arity:             "",
							Granularity:       "",
							Globs:             nil,
							ExcludeGlobs:      nil,
							Cache:             nil,
							InvalidateOn:      nil,
							Env:               nil,
							InheritEnv:        nil,
							FailOn:            "",
							Input:             "",
							LSP:               nil,
							Output:            "",
							ManagedConfigRefs: nil,
							App:               "should-not-run",
							Scope:             config.ToolScopeRepository,
							Priority:          20,
						},
					},
				},
			},
		},
	}

	results, err := executor.Execute(context.Background(), plan)
	if err == nil {
		t.Fatal("expected error from fail-fast, got nil")
	}

	// Only one group should have results
	if len(results) != 1 {
		t.Errorf("expected 1 group result, got %d", len(results))
	}

	// Only the failing tool should have started
	mu.Lock()
	defer mu.Unlock()
	for _, tool := range startedTools {
		if tool == "should-not-run" {
			t.Error("should-not-run tool started despite fail-fast")
		}
	}
}

func TestFailFastPerFileSkipsRemainingFiles(t *testing.T) {
	tmpDir := t.TempDir()

	// Create test files
	files := []string{
		filepath.Join(tmpDir, "file1.txt"),
		filepath.Join(tmpDir, "file2.txt"),
		filepath.Join(tmpDir, "file3.txt"),
	}
	for _, f := range files {
		if err := os.WriteFile(f, []byte("test"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// The tool fails on the first file; remaining files should be skipped
	appManager := &mockAppManager{
		binaries: nil,
		err:      nil,
		commands: map[string]*binmanager.CommandInfo{
			"per-file-tool": {
				Env:            nil,
				Artifact:       "",
				ToolCacheDir:   "",
				ToolCacheSlots: nil,
				RequiredPaths:  nil,
				Type:           "shell",
				Command:        "/bin/sh",
				Args:           []string{"-c", "exit 1"},
			},
		},
	}

	executor := NewExecutor(tmpDir, false, true, appManager, nil)

	var fileProgressCalls []int
	var mu sync.Mutex
	executor.SetFileProgressCallback(func(_, toolName string, fileIndex, totalFiles int, success bool) {
		mu.Lock()
		fileProgressCalls = append(fileProgressCalls, fileIndex)
		mu.Unlock()
	})
	plan := &ExecutionPlan{
		ConfigName: "",
		FailOn:     "",
		Skipped:    nil,
		Groups: []TaskGroup{
			{
				Priority: 10,
				Tasks: []Task{
					{
						perFileCache: "",
						inherited:    toolenv.Inherited{},
						ID:           "",
						Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
						ProjectPath:  "",
						UnitDir:      "",
						UnitMembers:  nil,
						UnitGuards:   nil,
						Coverage:     "",
						ToolName:     "per-file-tool",
						Operation:    config.OpLint,
						OpConfig: config.ToolOperation{
							Arity:             "",
							Granularity:       "",
							Globs:             nil,
							ExcludeGlobs:      nil,
							Priority:          0,
							Cache:             nil,
							InvalidateOn:      nil,
							Env:               nil,
							InheritEnv:        nil,
							FailOn:            "",
							Input:             "",
							LSP:               nil,
							Output:            "",
							ManagedConfigRefs: nil,
							App:               "per-file-tool",
							Args:              []string{"{file}"},
							Scope:             config.ToolScopePerFile,
						},
						Files: files,
					},
				},
			},
		},
	}

	results, err := executor.Execute(context.Background(), plan)
	if err == nil {
		t.Fatal("expected error from fail-fast, got nil")
	}

	// Should have results for the first group
	if len(results) != 1 {
		t.Fatalf("expected 1 group result, got %d", len(results))
	}

	// The first file should have been processed and failed
	taskResult := results[0].Results[0]
	if taskResult.Success {
		t.Error("expected task to fail")
	}

	// Should only have 1 file progress call (the failed one), not 3
	mu.Lock()
	callCount := len(fileProgressCalls)
	mu.Unlock()
	if callCount > 1 {
		t.Errorf("expected at most 1 file progress call (fail-fast), got %d", callCount)
	}

	_ = err
}

func TestFailFastCancellationPropagatesParallelTasks(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a tool that fails immediately and a slow tool
	appManager := &mockAppManager{
		binaries: nil,
		err:      nil,
		commands: map[string]*binmanager.CommandInfo{
			"fast-fail": {
				Env:            nil,
				Artifact:       "",
				ToolCacheDir:   "",
				ToolCacheSlots: nil,
				RequiredPaths:  nil,
				Type:           "shell",
				Command:        "/bin/sh",
				Args:           []string{"-c", "exit 1"},
			},
			"slow-tool": {
				Env:            nil,
				Artifact:       "",
				ToolCacheDir:   "",
				ToolCacheSlots: nil,
				RequiredPaths:  nil,
				Type:           "shell",
				Command:        "/bin/sh",
				Args:           []string{"-c", "sleep 10"},
			},
		},
	}

	executor := NewExecutor(tmpDir, false, true, appManager, nil)

	// Two sequential groups: first group has the fast-fail, second has slow-tool
	plan := &ExecutionPlan{
		ConfigName: "",
		FailOn:     "",
		Skipped:    nil,
		Groups: []TaskGroup{
			{
				Priority: 10,
				Tasks: []Task{
					{
						perFileCache: "",
						inherited:    toolenv.Inherited{},
						ID:           "",
						Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
						Files:        nil,
						ProjectPath:  "",
						UnitDir:      "",
						UnitMembers:  nil,
						UnitGuards:   nil,
						Coverage:     "",
						ToolName:     "fast-fail",
						Operation:    config.OpLint,
						OpConfig: config.ToolOperation{
							Args:              nil,
							Arity:             "",
							Granularity:       "",
							Globs:             nil,
							ExcludeGlobs:      nil,
							Cache:             nil,
							InvalidateOn:      nil,
							Env:               nil,
							InheritEnv:        nil,
							FailOn:            "",
							Input:             "",
							LSP:               nil,
							Output:            "",
							ManagedConfigRefs: nil,
							App:               "fast-fail",
							Scope:             config.ToolScopeRepository,
							Priority:          10,
						},
					},
				},
			},
			{
				Priority: 20,
				Tasks: []Task{
					{
						perFileCache: "",
						inherited:    toolenv.Inherited{},
						ID:           "",
						Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
						Files:        nil,
						ProjectPath:  "",
						UnitDir:      "",
						UnitMembers:  nil,
						UnitGuards:   nil,
						Coverage:     "",
						ToolName:     "slow-tool",
						Operation:    config.OpLint,
						OpConfig: config.ToolOperation{
							Args:              nil,
							Arity:             "",
							Granularity:       "",
							Globs:             nil,
							ExcludeGlobs:      nil,
							Cache:             nil,
							InvalidateOn:      nil,
							Env:               nil,
							InheritEnv:        nil,
							FailOn:            "",
							Input:             "",
							LSP:               nil,
							Output:            "",
							ManagedConfigRefs: nil,
							App:               "slow-tool",
							Scope:             config.ToolScopeRepository,
							Priority:          20,
						},
					},
				},
			},
		},
	}

	// Execute should complete quickly (not wait for slow-tool's 10s sleep)
	start := time.Now()
	_, err := executor.Execute(context.Background(), plan)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error from fail-fast, got nil")
	}

	// Should complete in well under 10 seconds (the slow tool should never start)
	if elapsed > 5*time.Second {
		t.Errorf("execution took %v, expected much less than 10s (slow tool should not run)", elapsed)
	}
}

func TestFailFastContextCancelsRunningPerFileLoop(t *testing.T) {
	tmpDir := t.TempDir()

	// Create many test files
	files := make([]string, 0, 20)
	for i := range 20 {
		f := filepath.Join(tmpDir, fmt.Sprintf("file%d.txt", i))
		if err := os.WriteFile(f, []byte("test"), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}

	// Tool fails on every file
	appManager := &mockAppManager{
		binaries: nil,
		err:      nil,
		commands: map[string]*binmanager.CommandInfo{
			"always-fail": {
				Env:            nil,
				Artifact:       "",
				ToolCacheDir:   "",
				ToolCacheSlots: nil,
				RequiredPaths:  nil,
				Type:           "shell",
				Command:        "/bin/sh",
				Args:           []string{"-c", "exit 1"},
			},
		},
	}

	executor := NewExecutor(tmpDir, false, true, appManager, nil)

	var processedCount int
	var mu sync.Mutex
	executor.SetFileProgressCallback(func(_, toolName string, fileIndex, totalFiles int, success bool) {
		mu.Lock()
		processedCount++
		mu.Unlock()
	})
	plan := &ExecutionPlan{
		ConfigName: "",
		FailOn:     "",
		Skipped:    nil,
		Groups: []TaskGroup{
			{
				Priority: 10,
				Tasks: []Task{
					{
						perFileCache: "",
						inherited:    toolenv.Inherited{},
						ID:           "",
						Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
						ProjectPath:  "",
						UnitDir:      "",
						UnitMembers:  nil,
						UnitGuards:   nil,
						Coverage:     "",
						ToolName:     "always-fail",
						Operation:    config.OpLint,
						OpConfig: config.ToolOperation{
							Arity:             "",
							Granularity:       "",
							Globs:             nil,
							ExcludeGlobs:      nil,
							Priority:          0,
							Cache:             nil,
							InvalidateOn:      nil,
							Env:               nil,
							InheritEnv:        nil,
							FailOn:            "",
							Input:             "",
							LSP:               nil,
							Output:            "",
							ManagedConfigRefs: nil,
							App:               "always-fail",
							Args:              []string{"{file}"},
							Scope:             config.ToolScopePerFile,
						},
						Files: files,
					},
				},
			},
		},
	}

	_, err := executor.Execute(context.Background(), plan)
	if err == nil {
		t.Fatal("expected error, got nil")
	}

	// With fail-fast, only 1 file should be processed before stopping
	mu.Lock()
	count := processedCount
	mu.Unlock()
	if count > 1 {
		t.Errorf("with fail-fast, expected at most 1 file processed, got %d", count)
	}
}

func TestExecutorDoesNotPrintOutputDirectly(t *testing.T) {
	tmpDir := t.TempDir()

	t.Run("per-file failure output captured not printed", func(t *testing.T) {
		appManager := &mockAppManager{
			binaries: nil,
			err:      nil,
			commands: map[string]*binmanager.CommandInfo{
				"failing-tool": {
					Env:            nil,
					Artifact:       "",
					ToolCacheDir:   "",
					ToolCacheSlots: nil,
					RequiredPaths:  nil,
					Type:           "shell",
					Command:        "/bin/sh",
					Args:           []string{"-c", "echo 'error output from tool' && exit 1"},
				},
			},
		}

		executor := NewExecutor(tmpDir, false, true, appManager, nil)

		file := filepath.Join(tmpDir, "test.txt")
		if err := os.WriteFile(file, []byte("test"), 0o644); err != nil {
			t.Fatal(err)
		}
		plan := &ExecutionPlan{
			ConfigName: "",
			FailOn:     "",
			Skipped:    nil,
			Groups: []TaskGroup{
				{
					Priority: 10,
					Tasks: []Task{
						{
							perFileCache: "",
							inherited:    toolenv.Inherited{},
							ID:           "",
							Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
							ProjectPath:  "",
							UnitDir:      "",
							UnitMembers:  nil,
							UnitGuards:   nil,
							Coverage:     "",
							ToolName:     "failing-tool",
							Operation:    config.OpLint,
							OpConfig: config.ToolOperation{
								Arity:             "",
								Granularity:       "",
								Globs:             nil,
								ExcludeGlobs:      nil,
								Priority:          0,
								Cache:             nil,
								InvalidateOn:      nil,
								Env:               nil,
								InheritEnv:        nil,
								FailOn:            "",
								Input:             "",
								LSP:               nil,
								Output:            "",
								ManagedConfigRefs: nil,
								App:               "failing-tool",
								Args:              []string{"{file}"},
								Scope:             config.ToolScopePerFile,
							},
							Files: []string{file},
						},
					},
				},
			},
		}

		// Capture stdout to verify executor does not print directly
		oldStdout := os.Stdout
		r, w, _ := os.Pipe()
		os.Stdout = w

		_, _ = executor.Execute(context.Background(), plan)

		_ = w.Close()
		os.Stdout = oldStdout

		var buf [4096]byte
		n, _ := r.Read(buf[:])
		captured := string(buf[:n])

		if strings.Contains(captured, "error output from tool") {
			t.Errorf("executor should not print tool output directly to stdout, but captured: %q", captured)
		}
	})

	t.Run("batch failure output captured not printed", func(t *testing.T) {
		appManager := &mockAppManager{
			binaries: nil,
			err:      nil,
			commands: map[string]*binmanager.CommandInfo{
				"batch-fail": {
					Env:            nil,
					Artifact:       "",
					ToolCacheDir:   "",
					ToolCacheSlots: nil,
					RequiredPaths:  nil,
					Type:           "shell",
					Command:        "/bin/sh",
					Args:           []string{"-c", "echo 'batch error output' && exit 1"},
				},
			},
		}

		executor := NewExecutor(tmpDir, false, true, appManager, nil)

		plan := &ExecutionPlan{
			ConfigName: "",
			FailOn:     "",
			Skipped:    nil,
			Groups: []TaskGroup{
				{
					Priority: 10,
					Tasks: []Task{
						{
							perFileCache: "",
							inherited:    toolenv.Inherited{},
							ID:           "",
							Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
							Files:        nil,
							ProjectPath:  "",
							UnitDir:      "",
							UnitMembers:  nil,
							UnitGuards:   nil,
							Coverage:     "",
							ToolName:     "batch-fail",
							Operation:    config.OpLint,
							OpConfig: config.ToolOperation{
								Args:              nil,
								Arity:             "",
								Granularity:       "",
								Globs:             nil,
								ExcludeGlobs:      nil,
								Priority:          0,
								Cache:             nil,
								InvalidateOn:      nil,
								Env:               nil,
								InheritEnv:        nil,
								FailOn:            "",
								Input:             "",
								LSP:               nil,
								Output:            "",
								ManagedConfigRefs: nil,
								App:               "batch-fail",
								Scope:             config.ToolScopeRepository,
							},
						},
					},
				},
			},
		}

		oldStdout := os.Stdout
		r, w, _ := os.Pipe()
		os.Stdout = w

		results, _ := executor.Execute(context.Background(), plan)

		_ = w.Close()
		os.Stdout = oldStdout

		var buf [4096]byte
		n, _ := r.Read(buf[:])
		captured := string(buf[:n])

		if strings.Contains(captured, "batch error output") {
			t.Errorf("executor should not print tool output directly to stdout, but captured: %q", captured)
		}

		// Verify the output IS captured in the result
		if len(results) > 0 && len(results[0].Results) > 0 {
			if !strings.Contains(results[0].Results[0].Output, "batch error output") {
				t.Errorf("expected tool output to be captured in ExecutionResult.Output, got %q", results[0].Results[0].Output)
			}
		}
	})
}

func TestIsUnderCwd(t *testing.T) {
	tests := []struct {
		name     string
		root     string
		cwd      string
		path     string
		expected bool
	}{
		{
			name:     "cwd equals root - always true",
			root:     "/repo",
			cwd:      "/repo",
			path:     "/outside/file.go",
			expected: true,
		},
		{
			name:     "file inside cwd",
			root:     "/repo",
			cwd:      "/repo/services/api",
			path:     "/repo/services/api/main.go",
			expected: true,
		},
		{
			name:     "file in subdirectory of cwd",
			root:     "/repo",
			cwd:      "/repo/services/api",
			path:     "/repo/services/api/internal/handler.go",
			expected: true,
		},
		{
			name:     "file at cwd boundary (cwd itself)",
			root:     "/repo",
			cwd:      "/repo/services/api",
			path:     "/repo/services/api",
			expected: true,
		},
		{
			name:     "file outside cwd - sibling directory",
			root:     "/repo",
			cwd:      "/repo/services/api",
			path:     "/repo/services/web/index.js",
			expected: false,
		},
		{
			name:     "file outside cwd - parent directory",
			root:     "/repo",
			cwd:      "/repo/services/api",
			path:     "/repo/go.mod",
			expected: false,
		},
		{
			name:     "non-normalized path with .. segments",
			root:     "/repo",
			cwd:      "/repo/services/api",
			path:     "/repo/services/api/../api/main.go",
			expected: true,
		},
		{
			name:     "non-normalized path leading outside cwd",
			root:     "/repo",
			cwd:      "/repo/services/api",
			path:     "/repo/services/api/../../lib/utils.go",
			expected: false,
		},
		{
			name:     "path with trailing slash",
			root:     "/repo",
			cwd:      "/repo/services/api",
			path:     "/repo/services/api/pkg/",
			expected: true,
		},
		{
			name:     "sibling directory with matching prefix",
			root:     "/repo",
			cwd:      "/repo/services/api",
			path:     "/repo/services/api-v2/main.go",
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			planner := &Planner{
				detectedTypes:      nil,
				tools:              nil,
				projectTypesConfig: nil,
				platformChecker:    nil,
				extraIgnoreRules:   nil,
				cachedFiles:        nil,
				cachedRel:          nil,
				cachedProjects:     nil,
				cacheInitialized:   false,
				seedFiles:          nil,
				globCacheMu:        sync.Mutex{},
				globCache:          nil,
				unitCacheMu:        sync.Mutex{},
				memberCache:        nil,
				guardCache:         nil,
				ignoreMatcher:      nil,
				execution:          nil,
				widenOverride:      "",
				timings:            nil,
				rootPath:           tt.root,
				cwdPath:            tt.cwd,
			}
			result := planner.isUnderCwd(tt.path)
			if result != tt.expected {
				t.Errorf("isUnderCwd(%q) = %v, want %v (root=%q, cwd=%q)",
					tt.path, result, tt.expected, tt.root, tt.cwd)
			}
		})
	}
}

func TestFilterFilesToCwd(t *testing.T) {
	t.Run("no-op when cwd equals root", func(t *testing.T) {
		planner := &Planner{
			detectedTypes:      nil,
			tools:              nil,
			projectTypesConfig: nil,
			platformChecker:    nil,
			extraIgnoreRules:   nil,
			cachedFiles:        nil,
			cachedRel:          nil,
			cachedProjects:     nil,
			cacheInitialized:   false,
			seedFiles:          nil,
			globCacheMu:        sync.Mutex{},
			globCache:          nil,
			unitCacheMu:        sync.Mutex{},
			memberCache:        nil,
			guardCache:         nil,
			ignoreMatcher:      nil,
			execution:          nil,
			widenOverride:      "",
			timings:            nil,
			rootPath:           "/repo",
			cwdPath:            "/repo",
		}
		files := []string{"/repo/a.go", "/repo/pkg/b.go", "/outside/c.go"}
		result := planner.filterFilesToCwd(files)
		if len(result) != len(files) {
			t.Errorf("expected %d files (no-op), got %d", len(files), len(result))
		}
	})

	t.Run("filters to cwd subtree", func(t *testing.T) {
		planner := &Planner{
			detectedTypes:      nil,
			tools:              nil,
			projectTypesConfig: nil,
			platformChecker:    nil,
			extraIgnoreRules:   nil,
			cachedFiles:        nil,
			cachedRel:          nil,
			cachedProjects:     nil,
			cacheInitialized:   false,
			seedFiles:          nil,
			globCacheMu:        sync.Mutex{},
			globCache:          nil,
			unitCacheMu:        sync.Mutex{},
			memberCache:        nil,
			guardCache:         nil,
			ignoreMatcher:      nil,
			execution:          nil,
			widenOverride:      "",
			timings:            nil,
			rootPath:           "/repo",
			cwdPath:            "/repo/services/api",
		}
		files := []string{
			"/repo/services/api/main.go",
			"/repo/services/api/internal/handler.go",
			"/repo/services/web/index.js",
			"/repo/go.mod",
		}
		result := planner.filterFilesToCwd(files)
		if len(result) != 2 {
			t.Errorf("expected 2 files under cwd, got %d: %v", len(result), result)
		}
	})

	t.Run("empty input returns nil", func(t *testing.T) {
		planner := &Planner{
			detectedTypes:      nil,
			tools:              nil,
			projectTypesConfig: nil,
			platformChecker:    nil,
			extraIgnoreRules:   nil,
			cachedFiles:        nil,
			cachedRel:          nil,
			cachedProjects:     nil,
			cacheInitialized:   false,
			seedFiles:          nil,
			globCacheMu:        sync.Mutex{},
			globCache:          nil,
			unitCacheMu:        sync.Mutex{},
			memberCache:        nil,
			guardCache:         nil,
			ignoreMatcher:      nil,
			execution:          nil,
			widenOverride:      "",
			timings:            nil,
			rootPath:           "/repo",
			cwdPath:            "/repo/services/api",
		}
		result := planner.filterFilesToCwd(nil)
		if result != nil {
			t.Errorf("expected nil for nil input, got %v", result)
		}
	})

	t.Run("all files outside cwd returns nil", func(t *testing.T) {
		planner := &Planner{
			detectedTypes:      nil,
			tools:              nil,
			projectTypesConfig: nil,
			platformChecker:    nil,
			extraIgnoreRules:   nil,
			cachedFiles:        nil,
			cachedRel:          nil,
			cachedProjects:     nil,
			cacheInitialized:   false,
			seedFiles:          nil,
			globCacheMu:        sync.Mutex{},
			globCache:          nil,
			unitCacheMu:        sync.Mutex{},
			memberCache:        nil,
			guardCache:         nil,
			ignoreMatcher:      nil,
			execution:          nil,
			widenOverride:      "",
			timings:            nil,
			rootPath:           "/repo",
			cwdPath:            "/repo/services/api",
		}
		files := []string{"/repo/services/web/index.js", "/repo/go.mod"}
		result := planner.filterFilesToCwd(files)
		if len(result) != 0 {
			t.Errorf("expected 0 files, got %d: %v", len(result), result)
		}
	})
}

func TestFilterProjectLocationsToCwd(t *testing.T) {
	t.Run("no-op when cwd equals root", func(t *testing.T) {
		planner := &Planner{
			detectedTypes:      nil,
			tools:              nil,
			projectTypesConfig: nil,
			platformChecker:    nil,
			extraIgnoreRules:   nil,
			cachedFiles:        nil,
			cachedRel:          nil,
			cachedProjects:     nil,
			cacheInitialized:   false,
			seedFiles:          nil,
			globCacheMu:        sync.Mutex{},
			globCache:          nil,
			unitCacheMu:        sync.Mutex{},
			memberCache:        nil,
			guardCache:         nil,
			ignoreMatcher:      nil,
			execution:          nil,
			widenOverride:      "",
			timings:            nil,
			rootPath:           "/repo",
			cwdPath:            "/repo",
		}
		locs := []project.ProjectLocation{
			{Type: "go", Path: "/repo/services/api"},
			{Type: "node", Path: "/repo/services/web"},
		}
		result := planner.filterProjectLocationsToCwd(locs)
		if len(result) != 2 {
			t.Errorf("expected 2 locations (no-op), got %d", len(result))
		}
	})

	t.Run("filters to cwd subtree", func(t *testing.T) {
		planner := &Planner{
			detectedTypes:      nil,
			tools:              nil,
			projectTypesConfig: nil,
			platformChecker:    nil,
			extraIgnoreRules:   nil,
			cachedFiles:        nil,
			cachedRel:          nil,
			cachedProjects:     nil,
			cacheInitialized:   false,
			seedFiles:          nil,
			globCacheMu:        sync.Mutex{},
			globCache:          nil,
			unitCacheMu:        sync.Mutex{},
			memberCache:        nil,
			guardCache:         nil,
			ignoreMatcher:      nil,
			execution:          nil,
			widenOverride:      "",
			timings:            nil,
			rootPath:           "/repo",
			cwdPath:            "/repo/services/api",
		}
		locs := []project.ProjectLocation{
			{Type: "go", Path: "/repo/services/api"},
			{Type: "go", Path: "/repo/services/api/internal"},
			{Type: "node", Path: "/repo/services/web"},
			{Type: "go", Path: "/repo"},
		}
		result := planner.filterProjectLocationsToCwd(locs)
		if len(result) != 2 {
			t.Errorf("expected 2 locations under cwd, got %d: %v", len(result), result)
		}
	})

	t.Run("excludes sibling with matching prefix", func(t *testing.T) {
		planner := &Planner{
			detectedTypes:      nil,
			tools:              nil,
			projectTypesConfig: nil,
			platformChecker:    nil,
			extraIgnoreRules:   nil,
			cachedFiles:        nil,
			cachedRel:          nil,
			cachedProjects:     nil,
			cacheInitialized:   false,
			seedFiles:          nil,
			globCacheMu:        sync.Mutex{},
			globCache:          nil,
			unitCacheMu:        sync.Mutex{},
			memberCache:        nil,
			guardCache:         nil,
			ignoreMatcher:      nil,
			execution:          nil,
			widenOverride:      "",
			timings:            nil,
			rootPath:           "/repo",
			cwdPath:            "/repo/services/api",
		}
		locs := []project.ProjectLocation{
			{Type: "go", Path: "/repo/services/api"},
			{Type: "go", Path: "/repo/services/api-admin"},
		}
		result := planner.filterProjectLocationsToCwd(locs)
		if len(result) != 1 {
			t.Errorf("expected 1 location (api-admin excluded), got %d: %v", len(result), result)
		}
		if len(result) == 1 && result[0].Path != "/repo/services/api" {
			t.Errorf("expected /repo/services/api, got %q", result[0].Path)
		}
	})

	t.Run("empty input returns nil", func(t *testing.T) {
		planner := &Planner{
			detectedTypes:      nil,
			tools:              nil,
			projectTypesConfig: nil,
			platformChecker:    nil,
			extraIgnoreRules:   nil,
			cachedFiles:        nil,
			cachedRel:          nil,
			cachedProjects:     nil,
			cacheInitialized:   false,
			seedFiles:          nil,
			globCacheMu:        sync.Mutex{},
			globCache:          nil,
			unitCacheMu:        sync.Mutex{},
			memberCache:        nil,
			guardCache:         nil,
			ignoreMatcher:      nil,
			execution:          nil,
			widenOverride:      "",
			timings:            nil,
			rootPath:           "/repo",
			cwdPath:            "/repo/services/api",
		}
		result := planner.filterProjectLocationsToCwd(nil)
		if result != nil {
			t.Errorf("expected nil for nil input, got %v", result)
		}
	})
}

func TestCollectTasksPerProjectFromSubdirectory(t *testing.T) {
	root := "/repo"
	cwd := "/repo/services/api"

	tools := config.MapOfTools{
		"go-lint": {
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "go-lint",
			ProjectTypes: []string{"go"},
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "golangci-lint",
					Scope:             config.ToolScopePerProject,
					Priority:          10,
					Globs:             []string{"**/*.go"},
				},
			},
		},
	}

	planner := &Planner{
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            cwd,
		detectedTypes:      []string{"go"},
		tools:              tools,
		cachedFiles: []string{
			"/repo/services/api/main.go",
			"/repo/services/api/internal/handler.go",
			"/repo/services/web/server.go",
			"/repo/lib/utils.go",
		},
		cachedProjects: []project.ProjectLocation{
			{Type: "go", Path: "/repo/services/api"},
			{Type: "go", Path: "/repo/services/web"},
			{Type: "go", Path: "/repo"},
		},
		cacheInitialized: true,
	}

	tasks, _ := planner.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})

	// Should only create tasks for /repo/services/api (inside cwd), not web or root
	if len(tasks) != 1 {
		t.Fatalf("expected exactly 1 task, got %d", len(tasks))
	}
	if tasks[0].ProjectPath != "/repo/services/api" {
		t.Errorf("expected ProjectPath=/repo/services/api, got %q", tasks[0].ProjectPath)
	}
	if len(tasks[0].Files) != 2 {
		t.Errorf("expected 2 files under cwd, got %d: %v", len(tasks[0].Files), tasks[0].Files)
	}
	for _, f := range tasks[0].Files {
		if !strings.HasPrefix(f, "/repo/services/api/") {
			t.Errorf("expected file under /repo/services/api/, got %q", f)
		}
	}
}

func TestCollectTasksPerProjectExplicitFilesFromSubdirectory(t *testing.T) {
	root := "/repo"
	cwd := "/repo/services"

	tools := config.MapOfTools{
		"go-lint": {
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "go-lint",
			ProjectTypes: []string{"go"},
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "golangci-lint",
					Scope:             config.ToolScopePerProject,
					Priority:          10,
					Globs:             []string{"**/*.go"},
				},
			},
		},
	}

	planner := &Planner{
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            cwd,
		detectedTypes:      []string{"go"},
		tools:              tools,
		cachedFiles: []string{
			"/repo/services/api/main.go",
			"/repo/services/api/handler.go",
			"/repo/services/web/server.go",
			"/repo/services/shared/util.go",
			"/repo/lib/helper.go",
		},
		cachedProjects: []project.ProjectLocation{
			{Type: "go", Path: "/repo/services/api"},
			{Type: "go", Path: "/repo/services/web"},
			{Type: "go", Path: "/repo"},
		},
		cacheInitialized: true,
	}

	// Pass explicit files that span cwd and outside cwd
	explicitFiles := []string{
		"/repo/services/api/main.go",
		"/repo/services/web/server.go",
		"/repo/services/shared/util.go",
		"/repo/lib/helper.go",
	}
	tasks, _ := planner.collectTasks(context.Background(), config.OpLint, Selection{Dir: "", Mode: SelectionPaths, Paths: explicitFiles})

	// Every named file is planned, including the one outside cwd. This reverses
	// what this test used to pin: cwd narrowed explicit paths too, so naming
	// /repo/lib/helper.go from /repo/services dropped it and reported nothing.
	// cwd is where you happen to stand; a path on the command line is a decision.
	planned := map[string]string{}
	for _, task := range tasks {
		for _, f := range task.Files {
			planned[f] = task.ProjectPath
		}
	}
	for _, f := range explicitFiles {
		if _, ok := planned[f]; !ok {
			t.Errorf("named file %q was not planned", f)
		}
	}
	// The file outside cwd belongs to the root project, which is where its
	// nearest project is.
	if got := planned["/repo/lib/helper.go"]; got != "/repo" {
		t.Errorf("helper.go planned under %q, want the root project", got)
	}
	if got := planned["/repo/services/api/main.go"]; got != "/repo/services/api" {
		t.Errorf("main.go planned under %q, want its own project", got)
	}
}

func TestCollectTasksPerProjectWholeProjectModeFromSubdirectory(t *testing.T) {
	root := "/repo"
	cwd := "/repo/services/api"

	tools := config.MapOfTools{
		"go-vet": {
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "go-vet",
			ProjectTypes: []string{"go"},
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Arity:             "",
					Granularity:       "",
					Globs:             nil,
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "go",
					Args:              []string{"vet", "./..."},
					Scope:             config.ToolScopePerProject,
					Priority:          10,
					// No Globs -> whole-project mode
				},
			},
		},
	}

	planner := &Planner{
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            cwd,
		detectedTypes:      []string{"go"},
		tools:              tools,
		cachedFiles:        []string{},
		cachedProjects: []project.ProjectLocation{
			{Type: "go", Path: "/repo/services/api"},
			{Type: "go", Path: "/repo/services/web"},
			{Type: "go", Path: "/repo"},
		},
		cacheInitialized: true,
	}

	tasks, _ := planner.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})

	// Should only create task for api project (inside cwd)
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(tasks))
	}
	if tasks[0].ProjectPath != "/repo/services/api" {
		t.Errorf("expected ProjectPath=/repo/services/api, got %q", tasks[0].ProjectPath)
	}
}

func TestCollectTasksPerProjectFromRootRegression(t *testing.T) {
	root := "/repo"
	cwd := "/repo" // running from root

	tools := config.MapOfTools{
		"go-lint": {
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "go-lint",
			ProjectTypes: []string{"go"},
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "golangci-lint",
					Scope:             config.ToolScopePerProject,
					Priority:          10,
					Globs:             []string{"**/*.go"},
				},
			},
		},
	}

	planner := &Planner{
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            cwd,
		detectedTypes:      []string{"go"},
		tools:              tools,
		cachedFiles: []string{
			"/repo/services/api/main.go",
			"/repo/services/web/server.go",
		},
		cachedProjects: []project.ProjectLocation{
			{Type: "go", Path: "/repo/services/api"},
			{Type: "go", Path: "/repo/services/web"},
		},
		cacheInitialized: true,
	}

	tasks, _ := planner.collectTasks(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil})

	// From root, should create tasks for both projects
	if len(tasks) != 2 {
		t.Errorf("expected 2 tasks (one per project), got %d", len(tasks))
		for i, task := range tasks {
			t.Logf("  task[%d]: ProjectPath=%q Files=%v", i, task.ProjectPath, task.Files)
		}
	}

	projectPaths := make(map[string]bool)
	for _, task := range tasks {
		projectPaths[task.ProjectPath] = true
	}
	if !projectPaths["/repo/services/api"] {
		t.Error("expected task for /repo/services/api")
	}
	if !projectPaths["/repo/services/web"] {
		t.Error("expected task for /repo/services/web")
	}
}

func TestCollectTasksPerFileFromSubdirectory(t *testing.T) {
	root := "/repo"
	cwd := "/repo/services/api"

	tools := config.MapOfTools{
		"prettier": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "prettier",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpFix: {
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "prettier",
					Args:              []string{"--write", "{file}"},
					Scope:             config.ToolScopePerFile,
					Priority:          10,
					Globs:             []string{"**/*.js", "**/*.ts"},
				},
			},
		},
	}

	planner := &Planner{
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            cwd,
		detectedTypes:      []string{},
		tools:              tools,
		cachedFiles: []string{
			"/repo/services/api/handler.ts",
			"/repo/services/api/utils.js",
			"/repo/services/web/index.js",
			"/repo/lib/helper.ts",
		},
		cachedProjects:   []project.ProjectLocation{},
		cacheInitialized: true,
	}

	tasks, _ := planner.collectTasks(context.Background(), config.OpFix, Selection{Mode: 0, Dir: "", Paths: nil})

	// Should only create per-file tasks for files inside cwd
	if len(tasks) != 2 {
		t.Fatalf("expected 2 tasks (files inside cwd), got %d", len(tasks))
	}
	for _, task := range tasks {
		if len(task.Files) != 1 {
			t.Fatalf("expected 1 file per task, got %d", len(task.Files))
		}
		file := task.Files[0]
		if !strings.HasPrefix(file, "/repo/services/api/") {
			t.Errorf("expected file under /repo/services/api/, got %q", file)
		}
	}
}

func TestCollectTasksPerFileFromRootRegression(t *testing.T) {
	root := "/repo"
	cwd := "/repo" // running from root

	tools := config.MapOfTools{
		"prettier": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "prettier",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpFix: {
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "prettier",
					Args:              []string{"--write", "{file}"},
					Scope:             config.ToolScopePerFile,
					Priority:          10,
					Globs:             []string{"**/*.js", "**/*.ts"},
				},
			},
		},
	}

	planner := &Planner{
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedRel:          nil,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           root,
		cwdPath:            cwd,
		detectedTypes:      []string{},
		tools:              tools,
		cachedFiles: []string{
			"/repo/services/api/handler.ts",
			"/repo/services/api/utils.js",
			"/repo/services/web/index.js",
			"/repo/lib/helper.ts",
		},
		cachedProjects:   []project.ProjectLocation{},
		cacheInitialized: true,
	}

	tasks, _ := planner.collectTasks(context.Background(), config.OpFix, Selection{Mode: 0, Dir: "", Paths: nil})

	// From root, should create tasks for all 4 matching files
	if len(tasks) != 4 {
		t.Errorf("expected 4 tasks (all matching files from root), got %d", len(tasks))
		for i, task := range tasks {
			t.Logf("  task[%d]: Files=%v", i, task.Files)
		}
	}
}

func TestGlobsOverlap(t *testing.T) {
	tests := []struct {
		name     string
		globs1   []string
		globs2   []string
		expected bool
	}{
		{
			name:     "identical globs",
			globs1:   []string{"*.js"},
			globs2:   []string{"*.js"},
			expected: true,
		},
		{
			name:     "different globs",
			globs1:   []string{"*.js"},
			globs2:   []string{"*.ts"},
			expected: false,
		},
		{
			name:     "one matching",
			globs1:   []string{"*.js", "*.ts"},
			globs2:   []string{"*.ts", "*.go"},
			expected: true,
		},
		{
			name:     "no match",
			globs1:   []string{"*.js"},
			globs2:   []string{"*.go"},
			expected: false,
		},
		{
			name:     "first globs empty means all files",
			globs1:   nil,
			globs2:   []string{"*.js"},
			expected: true,
		},
		{
			name:     "second globs empty means all files",
			globs1:   []string{"*.js"},
			globs2:   nil,
			expected: true,
		},
		{
			name:     "both globs empty means all files",
			globs1:   nil,
			globs2:   nil,
			expected: true,
		},
		{
			name:     "suffix overlap ts and d.ts",
			globs1:   []string{"**/*.ts"},
			globs2:   []string{"**/*.d.ts"},
			expected: true,
		},
		{
			name:     "suffix overlap js and min.js",
			globs1:   []string{"**/*.js"},
			globs2:   []string{"**/*.min.js"},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := globsOverlap(tt.globs1, tt.globs2)
			if result != tt.expected {
				t.Errorf("globsOverlap() = %v, want %v", result, tt.expected)
			}
		})
	}
}

func TestDatamitsuignorePerFileScope(t *testing.T) {
	tmpDir := t.TempDir()

	// Create files
	_ = os.MkdirAll(filepath.Join(tmpDir, "src"), 0o755)
	_ = os.MkdirAll(filepath.Join(tmpDir, "docs"), 0o755)
	_ = os.WriteFile(filepath.Join(tmpDir, "src", "main.js"), []byte("code"), 0o644)
	_ = os.WriteFile(filepath.Join(tmpDir, "src", "utils.js"), []byte("code"), 0o644)
	_ = os.WriteFile(filepath.Join(tmpDir, "docs", "readme.md"), []byte("doc"), 0o644)
	_ = os.WriteFile(filepath.Join(tmpDir, "docs", "guide.md"), []byte("doc"), 0o644)

	// Create .datamitsuignore: disable eslint for all markdown files
	_ = os.WriteFile(filepath.Join(tmpDir, ".datamitsuignore"), []byte("**/*.md: eslint\n"), 0o644)

	tools := config.MapOfTools{
		"eslint": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "eslint",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "eslint",
					Scope:             config.ToolScopePerFile,
					Globs:             []string{"**/*.js", "**/*.md"},
					Priority:          10,
				},
			},
		},
	}

	planner := NewPlanner(tmpDir, tmpDir, []string{}, tools, config.MapOfProjectTypes{}, nil)
	plan, err := planner.Plan(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil}, nil)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}

	// Should only have tasks for .js files, not .md files
	var taskFiles []string
	for _, g := range plan.Groups {
		for _, task := range g.Tasks {
			taskFiles = append(taskFiles, task.Files...)
		}
	}

	for _, f := range taskFiles {
		if strings.HasSuffix(f, ".md") {
			t.Errorf("unexpected task for disabled file: %s", f)
		}
	}

	// Should have exactly 2 tasks (one per .js file)
	if len(taskFiles) != 2 {
		t.Errorf("expected 2 tasks (js files only), got %d: %v", len(taskFiles), taskFiles)
	}
}

func TestDatamitsuignoreInversion(t *testing.T) {
	tmpDir := t.TempDir()

	_ = os.MkdirAll(filepath.Join(tmpDir, "src"), 0o755)
	_ = os.MkdirAll(filepath.Join(tmpDir, "docs"), 0o755)
	_ = os.WriteFile(filepath.Join(tmpDir, "src", "notes.md"), []byte("notes"), 0o644)
	_ = os.WriteFile(filepath.Join(tmpDir, "docs", "guide.md"), []byte("guide"), 0o644)

	// Root disables prettier for all .md, then re-enables it for docs.
	_ = os.WriteFile(filepath.Join(tmpDir, ".datamitsuignore"), []byte("**/*.md: prettier\n!docs/**/*.md: prettier\n"), 0o644)

	tools := config.MapOfTools{
		"prettier": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "prettier",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpFix: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "prettier",
					Scope:             config.ToolScopePerFile,
					Globs:             []string{"**/*.md"},
					Priority:          10,
				},
			},
		},
	}

	planner := NewPlanner(tmpDir, tmpDir, []string{}, tools, config.MapOfProjectTypes{}, nil)
	plan, err := planner.Plan(context.Background(), config.OpFix, Selection{Mode: 0, Dir: "", Paths: nil}, nil)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}

	var taskFiles []string
	for _, g := range plan.Groups {
		for _, task := range g.Tasks {
			taskFiles = append(taskFiles, task.Files...)
		}
	}

	// docs/guide.md should be included (re-enabled), src/notes.md should be excluded
	foundGuide := false
	for _, f := range taskFiles {
		if strings.HasSuffix(f, "notes.md") {
			t.Errorf("src/notes.md should be disabled, but found task for it")
		}
		if strings.HasSuffix(f, "guide.md") {
			foundGuide = true
		}
	}
	if !foundGuide {
		t.Error("docs/guide.md should be re-enabled by docs/.datamitsuignore inversion")
	}
}

func TestDatamitsuignoreNoEffect(t *testing.T) {
	tmpDir := t.TempDir()

	_ = os.WriteFile(filepath.Join(tmpDir, "main.js"), []byte("code"), 0o644)
	_ = os.WriteFile(filepath.Join(tmpDir, "test.js"), []byte("test"), 0o644)

	// Disable golangci-lint for .go files - should not affect eslint on .js
	_ = os.WriteFile(filepath.Join(tmpDir, ".datamitsuignore"), []byte("**/*.go: golangci-lint\n"), 0o644)

	tools := config.MapOfTools{
		"eslint": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "eslint",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "eslint",
					Scope:             config.ToolScopePerFile,
					Globs:             []string{"**/*.js"},
					Priority:          10,
				},
			},
		},
	}

	planner := NewPlanner(tmpDir, tmpDir, []string{}, tools, config.MapOfProjectTypes{}, nil)
	plan, err := planner.Plan(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil}, nil)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}

	var taskCount int
	for _, g := range plan.Groups {
		taskCount += len(g.Tasks)
	}

	if taskCount != 2 {
		t.Errorf("expected 2 tasks (no files should be disabled), got %d", taskCount)
	}
}

func TestConfigDefinedIgnoreRules(t *testing.T) {
	tmpDir := t.TempDir()

	_ = os.MkdirAll(filepath.Join(tmpDir, "src"), 0o755)
	_ = os.MkdirAll(filepath.Join(tmpDir, "docs"), 0o755)
	_ = os.WriteFile(filepath.Join(tmpDir, "src", "main.js"), []byte("code"), 0o644)
	_ = os.WriteFile(filepath.Join(tmpDir, "src", "utils.js"), []byte("code"), 0o644)
	_ = os.WriteFile(filepath.Join(tmpDir, "docs", "readme.md"), []byte("doc"), 0o644)
	_ = os.WriteFile(filepath.Join(tmpDir, "docs", "guide.md"), []byte("doc"), 0o644)

	tools := config.MapOfTools{
		"eslint": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "eslint",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "eslint",
					Scope:             config.ToolScopePerFile,
					Globs:             []string{"**/*.js", "**/*.md"},
					Priority:          10,
				},
			},
		},
	}

	// Config-defined ignore rules (same effect as .datamitsuignore file)
	ignoreRules := []string{"**/*.md: eslint"}

	planner := NewPlanner(tmpDir, tmpDir, []string{}, tools, config.MapOfProjectTypes{}, ignoreRules)
	plan, err := planner.Plan(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil}, nil)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}

	var taskFiles []string
	for _, g := range plan.Groups {
		for _, task := range g.Tasks {
			taskFiles = append(taskFiles, task.Files...)
		}
	}

	for _, f := range taskFiles {
		if strings.HasSuffix(f, ".md") {
			t.Errorf("config-defined ignore rule should have disabled eslint for: %s", f)
		}
	}

	if len(taskFiles) != 2 {
		t.Errorf("expected 2 tasks (js files only), got %d: %v", len(taskFiles), taskFiles)
	}
}

func TestConfigDefinedIgnoreRulesWithWildcard(t *testing.T) {
	tmpDir := t.TempDir()

	_ = os.MkdirAll(filepath.Join(tmpDir, "src"), 0o755)
	_ = os.WriteFile(filepath.Join(tmpDir, "src", "main.js"), []byte("code"), 0o644)
	_ = os.WriteFile(filepath.Join(tmpDir, "src", "test.ts"), []byte("code"), 0o644)

	tools := config.MapOfTools{
		"eslint": {
			ProjectTypes: nil,
			Skip:         false,
			SkipReason:   "",
			OutputParser: nil,
			Name:         "eslint",
			Operations: map[config.OperationType]config.ToolOperation{
				config.OpLint: {
					Args:              nil,
					Arity:             "",
					Granularity:       "",
					ExcludeGlobs:      nil,
					Cache:             nil,
					InvalidateOn:      nil,
					Env:               nil,
					InheritEnv:        nil,
					FailOn:            "",
					Input:             "",
					LSP:               nil,
					Output:            "",
					ManagedConfigRefs: nil,
					App:               "eslint",
					Scope:             config.ToolScopePerFile,
					Globs:             []string{"**/*.js", "**/*.ts"},
					Priority:          10,
				},
			},
		},
	}

	// Disable all tools for .ts files
	ignoreRules := []string{"**/*.ts: *"}

	planner := NewPlanner(tmpDir, tmpDir, []string{}, tools, config.MapOfProjectTypes{}, ignoreRules)
	plan, err := planner.Plan(context.Background(), config.OpLint, Selection{Mode: 0, Dir: "", Paths: nil}, nil)
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}

	var taskFiles []string
	for _, g := range plan.Groups {
		for _, task := range g.Tasks {
			taskFiles = append(taskFiles, task.Files...)
		}
	}

	if len(taskFiles) != 1 {
		t.Errorf("expected 1 task (only .js), got %d: %v", len(taskFiles), taskFiles)
	}
	for _, f := range taskFiles {
		if strings.HasSuffix(f, ".ts") {
			t.Errorf("wildcard ignore rule should have disabled all tools for: %s", f)
		}
	}
}

func TestIsToolDisabledForFile(t *testing.T) {
	p := &Planner{
		cwdPath:            "",
		detectedTypes:      nil,
		tools:              nil,
		projectTypesConfig: nil,
		platformChecker:    nil,
		extraIgnoreRules:   nil,
		cachedFiles:        nil,
		cachedRel:          nil,
		cachedProjects:     nil,
		cacheInitialized:   false,
		seedFiles:          nil,
		globCacheMu:        sync.Mutex{},
		globCache:          nil,
		unitCacheMu:        sync.Mutex{},
		memberCache:        nil,
		guardCache:         nil,
		ignoreMatcher:      nil,
		execution:          nil,
		widenOverride:      "",
		timings:            nil,
		rootPath:           "/repo",
	}

	t.Run("nil matcher returns false", func(t *testing.T) {
		if p.isToolDisabledForFile("eslint", "/repo/src/main.js") {
			t.Error("nil matcher should not disable anything")
		}
	})
}

func TestToolCachePlaceholderIntegration(t *testing.T) {
	tmpDir := t.TempDir()

	t.Run("tool receives expanded toolCache path with tool isolation", func(t *testing.T) {
		cachePath, err := env.GetProjectCachePath(tmpDir, "", "echo-tool")
		if err != nil {
			t.Fatalf("failed to compute project cache path: %v", err)
		}

		appManager := &mockAppManager{
			binaries: nil,
			err:      nil,
			commands: map[string]*binmanager.CommandInfo{
				"echo-tool": {
					Env:            nil,
					Artifact:       "",
					ToolCacheDir:   "",
					ToolCacheSlots: nil,
					RequiredPaths:  nil,
					Type:           "shell",
					Command:        "/bin/sh",
					Args:           []string{"-c"},
				},
			},
		}

		executor := NewExecutor(tmpDir, false, false, appManager, nil)

		plan := &ExecutionPlan{
			ConfigName: "",
			FailOn:     "",
			Skipped:    nil,
			Groups: []TaskGroup{
				{
					Priority: 10,
					Tasks: []Task{
						{
							perFileCache: "",
							inherited:    toolenv.Inherited{},
							ID:           "",
							Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
							Files:        nil,
							ProjectPath:  "",
							UnitDir:      "",
							UnitMembers:  nil,
							UnitGuards:   nil,
							Coverage:     "",
							ToolName:     "echo-tool",
							Operation:    config.OpLint,
							OpConfig: config.ToolOperation{
								Arity:             "",
								Granularity:       "",
								Globs:             nil,
								ExcludeGlobs:      nil,
								Priority:          0,
								Cache:             nil,
								InvalidateOn:      nil,
								Env:               nil,
								InheritEnv:        nil,
								FailOn:            "",
								Input:             "",
								LSP:               nil,
								Output:            "",
								ManagedConfigRefs: nil,
								App:               "echo-tool",
								Args:              []string{"echo CACHE={toolCache}"},
								Scope:             config.ToolScopeRepository,
							},
						},
					},
				},
			},
		}

		results, err := executor.Execute(context.Background(), plan)
		if err != nil {
			t.Fatalf("Execute() error = %v", err)
		}

		if len(results) != 1 || len(results[0].Results) != 1 {
			t.Fatalf("unexpected results count: groups=%d", len(results))
		}

		r := results[0].Results[0]
		if !r.Success {
			t.Fatalf("expected success, got error: %v", r.Error)
		}

		expected := "CACHE=" + cachePath
		if !strings.Contains(r.Output, expected) {
			t.Errorf("tool output should contain expanded toolCache path\ngot:  %q\nwant: contains %q", r.Output, expected)
		}
	})

	t.Run("tool can write to toolCache directory", func(t *testing.T) {
		cachePath, err := env.GetProjectCachePath(tmpDir, "", "write-tool")
		if err != nil {
			t.Fatalf("failed to compute project cache path: %v", err)
		}

		appManager := &mockAppManager{
			binaries: nil,
			err:      nil,
			commands: map[string]*binmanager.CommandInfo{
				"write-tool": {
					Env:            nil,
					Artifact:       "",
					ToolCacheDir:   "",
					ToolCacheSlots: nil,
					RequiredPaths:  nil,
					Type:           "shell",
					Command:        "/bin/sh",
					Args:           []string{"-c"},
				},
			},
		}

		executor := NewExecutor(tmpDir, false, false, appManager, nil)

		plan := &ExecutionPlan{
			ConfigName: "",
			FailOn:     "",
			Skipped:    nil,
			Groups: []TaskGroup{
				{
					Priority: 10,
					Tasks: []Task{
						{
							perFileCache: "",
							inherited:    toolenv.Inherited{},
							ID:           "",
							Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
							Files:        nil,
							ProjectPath:  "",
							UnitDir:      "",
							UnitMembers:  nil,
							UnitGuards:   nil,
							Coverage:     "",
							ToolName:     "write-tool",
							Operation:    config.OpFix,
							OpConfig: config.ToolOperation{
								Arity:             "",
								Granularity:       "",
								Globs:             nil,
								ExcludeGlobs:      nil,
								Priority:          0,
								Cache:             nil,
								InvalidateOn:      nil,
								Env:               nil,
								InheritEnv:        nil,
								FailOn:            "",
								Input:             "",
								LSP:               nil,
								Output:            "",
								ManagedConfigRefs: nil,
								App:               "write-tool",
								Args:              []string{"mkdir -p {toolCache} && echo ok > {toolCache}/testfile.txt && cat {toolCache}/testfile.txt"},
								Scope:             config.ToolScopeRepository,
							},
						},
					},
				},
			},
		}

		results, err := executor.Execute(context.Background(), plan)
		if err != nil {
			t.Fatalf("Execute() error = %v", err)
		}

		r := results[0].Results[0]
		if !r.Success {
			t.Fatalf("expected success, got error: %v\noutput: %s", r.Error, r.Output)
		}

		if !strings.Contains(r.Output, "ok") {
			t.Errorf("tool should have written and read from cache dir, got output: %q", r.Output)
		}

		testFilePath := filepath.Join(cachePath, "testfile.txt")
		content, err := os.ReadFile(testFilePath)
		if err != nil {
			t.Fatalf("failed to read cache file: %v", err)
		}
		if !strings.Contains(string(content), "ok") {
			t.Errorf("cache file content = %q, want 'ok'", string(content))
		}
	})

	t.Run("toolCache combined with cwd placeholder uses project isolation", func(t *testing.T) {
		projectDir := filepath.Join(tmpDir, "services", "api")
		if err := os.MkdirAll(projectDir, 0o755); err != nil {
			t.Fatal(err)
		}

		cachePath, err := env.GetProjectCachePath(tmpDir, "services/api", "combo-tool")
		if err != nil {
			t.Fatalf("failed to compute project cache path: %v", err)
		}

		appManager := &mockAppManager{
			binaries: nil,
			err:      nil,
			commands: map[string]*binmanager.CommandInfo{
				"combo-tool": {
					Env:            nil,
					Artifact:       "",
					ToolCacheDir:   "",
					ToolCacheSlots: nil,
					RequiredPaths:  nil,
					Type:           "shell",
					Command:        "/bin/sh",
					Args:           []string{"-c"},
				},
			},
		}

		executor := NewExecutor(tmpDir, false, false, appManager, nil)

		plan := &ExecutionPlan{
			ConfigName: "",
			FailOn:     "",
			Skipped:    nil,
			Groups: []TaskGroup{
				{
					Priority: 10,
					Tasks: []Task{
						{
							perFileCache: "",
							inherited:    toolenv.Inherited{},
							ID:           "",
							Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
							Files:        nil,
							UnitDir:      "",
							UnitMembers:  nil,
							UnitGuards:   nil,
							Coverage:     "",
							ToolName:     "combo-tool",
							Operation:    config.OpLint,
							OpConfig: config.ToolOperation{
								Arity:             "",
								Granularity:       "",
								Globs:             nil,
								ExcludeGlobs:      nil,
								Priority:          0,
								Cache:             nil,
								InvalidateOn:      nil,
								Env:               nil,
								InheritEnv:        nil,
								FailOn:            "",
								Input:             "",
								LSP:               nil,
								Output:            "",
								ManagedConfigRefs: nil,
								App:               "combo-tool",
								Args:              []string{"echo CACHE={toolCache} CWD={cwd} ROOT={root}"},
								Scope:             config.ToolScopePerProject,
							},
							ProjectPath: projectDir,
						},
					},
				},
			},
		}

		results, err := executor.Execute(context.Background(), plan)
		if err != nil {
			t.Fatalf("Execute() error = %v", err)
		}

		r := results[0].Results[0]
		if !r.Success {
			t.Fatalf("expected success, got error: %v", r.Error)
		}

		output := r.Output
		if !strings.Contains(output, "CACHE="+cachePath) {
			t.Errorf("output should contain expanded toolCache path with project isolation, got: %q\nwant contains: CACHE=%s", output, cachePath)
		}
		if !strings.Contains(output, "CWD="+projectDir) {
			t.Errorf("output should contain expanded cwd path, got: %q", output)
		}
		if !strings.Contains(output, "ROOT="+tmpDir) {
			t.Errorf("output should contain expanded root path, got: %q", output)
		}
	})

	t.Run("toolCache in per-file mode with file placeholder", func(t *testing.T) {
		testFile := filepath.Join(tmpDir, "test.ts")
		if err := os.WriteFile(testFile, []byte("test"), 0o644); err != nil {
			t.Fatal(err)
		}

		cachePath, err := env.GetProjectCachePath(tmpDir, "", "file-cache-tool")
		if err != nil {
			t.Fatalf("failed to compute project cache path: %v", err)
		}

		appManager := &mockAppManager{
			binaries: nil,
			err:      nil,
			commands: map[string]*binmanager.CommandInfo{
				"file-cache-tool": {
					Env:            nil,
					Artifact:       "",
					ToolCacheDir:   "",
					ToolCacheSlots: nil,
					RequiredPaths:  nil,
					Type:           "shell",
					Command:        "/bin/sh",
					Args:           []string{"-c"},
				},
			},
		}

		executor := NewExecutor(tmpDir, false, false, appManager, nil)
		plan := &ExecutionPlan{
			ConfigName: "",
			FailOn:     "",
			Skipped:    nil,
			Groups: []TaskGroup{
				{
					Priority: 10,
					Tasks: []Task{
						{
							perFileCache: "",
							inherited:    toolenv.Inherited{},
							ID:           "",
							Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
							ProjectPath:  "",
							UnitDir:      "",
							UnitMembers:  nil,
							UnitGuards:   nil,
							Coverage:     "",
							ToolName:     "file-cache-tool",
							Operation:    config.OpLint,
							OpConfig: config.ToolOperation{
								Arity:             "",
								Granularity:       "",
								Globs:             nil,
								ExcludeGlobs:      nil,
								Priority:          0,
								Cache:             nil,
								InvalidateOn:      nil,
								Env:               nil,
								InheritEnv:        nil,
								FailOn:            "",
								Input:             "",
								LSP:               nil,
								Output:            "",
								ManagedConfigRefs: nil,
								App:               "file-cache-tool",
								Args:              []string{"echo --cache-dir={toolCache} --file={file}"},
								Scope:             config.ToolScopePerFile,
							},
							Files: []string{testFile},
						},
					},
				},
			},
		}

		results, err := executor.Execute(context.Background(), plan)
		if err != nil {
			t.Fatalf("Execute() error = %v", err)
		}

		r := results[0].Results[0]
		if !r.Success {
			t.Fatalf("expected success, got error: %v", r.Error)
		}

		output := r.Output
		expectedCache := "--cache-dir=" + cachePath
		expectedFile := "--file=" + testFile
		if !strings.Contains(output, expectedCache) {
			t.Errorf("output should contain expanded toolCache, got: %q\nwant contains: %q", output, expectedCache)
		}
		if !strings.Contains(output, expectedFile) {
			t.Errorf("output should contain expanded file, got: %q\nwant contains: %q", output, expectedFile)
		}
	})

	t.Run("nested toolCache path scenarios", func(t *testing.T) {
		cachePath, err := env.GetProjectCachePath(tmpDir, "", "nested-tool")
		if err != nil {
			t.Fatalf("failed to compute project cache path: %v", err)
		}

		appManager := &mockAppManager{
			binaries: nil,
			err:      nil,
			commands: map[string]*binmanager.CommandInfo{
				"nested-tool": {
					Env:            nil,
					Artifact:       "",
					ToolCacheDir:   "",
					ToolCacheSlots: nil,
					RequiredPaths:  nil,
					Type:           "shell",
					Command:        "/bin/sh",
					Args:           []string{"-c"},
				},
			},
		}

		executor := NewExecutor(tmpDir, false, false, appManager, nil)

		plan := &ExecutionPlan{
			ConfigName: "",
			FailOn:     "",
			Skipped:    nil,
			Groups: []TaskGroup{
				{
					Priority: 10,
					Tasks: []Task{
						{
							perFileCache: "",
							inherited:    toolenv.Inherited{},
							ID:           "",
							Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
							Files:        nil,
							ProjectPath:  "",
							UnitDir:      "",
							UnitMembers:  nil,
							UnitGuards:   nil,
							Coverage:     "",
							ToolName:     "nested-tool",
							Operation:    config.OpLint,
							OpConfig: config.ToolOperation{
								Arity:             "",
								Granularity:       "",
								Globs:             nil,
								ExcludeGlobs:      nil,
								Priority:          0,
								Cache:             nil,
								InvalidateOn:      nil,
								Env:               nil,
								InheritEnv:        nil,
								FailOn:            "",
								Input:             "",
								LSP:               nil,
								Output:            "",
								ManagedConfigRefs: nil,
								App:               "nested-tool",
								Args:              []string{"echo {toolCache}/tsbuildinfo {toolCache}/eslint-cache {toolCache}/stylelint-cache"},
								Scope:             config.ToolScopeRepository,
							},
						},
					},
				},
			},
		}

		results, err := executor.Execute(context.Background(), plan)
		if err != nil {
			t.Fatalf("Execute() error = %v", err)
		}

		r := results[0].Results[0]
		if !r.Success {
			t.Fatalf("expected success, got error: %v", r.Error)
		}

		output := strings.TrimSpace(r.Output)
		expected := cachePath + "/tsbuildinfo " + cachePath + "/eslint-cache " + cachePath + "/stylelint-cache"
		if output != expected {
			t.Errorf("output mismatch\ngot:  %q\nwant: %q", output, expected)
		}
	})

	t.Run("different tools in same project get isolated cache directories", func(t *testing.T) {
		tscCache, err := env.GetProjectCachePath(tmpDir, "", "tsc")
		if err != nil {
			t.Fatalf("failed to compute tsc cache path: %v", err)
		}
		eslintCache, err := env.GetProjectCachePath(tmpDir, "", "eslint")
		if err != nil {
			t.Fatalf("failed to compute eslint cache path: %v", err)
		}

		appManager := &mockAppManager{
			binaries: nil,
			err:      nil,
			commands: map[string]*binmanager.CommandInfo{
				"tsc": {
					Env:            nil,
					Artifact:       "",
					ToolCacheDir:   "",
					ToolCacheSlots: nil,
					RequiredPaths:  nil,
					Type:           "shell",
					Command:        "/bin/sh",
					Args:           []string{"-c"},
				},
				"eslint": {
					Env:            nil,
					Artifact:       "",
					ToolCacheDir:   "",
					ToolCacheSlots: nil,
					RequiredPaths:  nil,
					Type:           "shell",
					Command:        "/bin/sh",
					Args:           []string{"-c"},
				},
			},
		}

		executor := NewExecutor(tmpDir, false, false, appManager, nil)

		plan := &ExecutionPlan{
			ConfigName: "",
			FailOn:     "",
			Skipped:    nil,
			Groups: []TaskGroup{
				{
					Priority: 10,
					Tasks: []Task{
						{
							perFileCache: "",
							inherited:    toolenv.Inherited{},
							ID:           "",
							Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
							Files:        nil,
							ProjectPath:  "",
							UnitDir:      "",
							UnitMembers:  nil,
							UnitGuards:   nil,
							Coverage:     "",
							ToolName:     "tsc",
							Operation:    config.OpLint,
							OpConfig: config.ToolOperation{
								Arity:             "",
								Granularity:       "",
								Globs:             nil,
								ExcludeGlobs:      nil,
								Priority:          0,
								Cache:             nil,
								InvalidateOn:      nil,
								Env:               nil,
								InheritEnv:        nil,
								FailOn:            "",
								Input:             "",
								LSP:               nil,
								Output:            "",
								ManagedConfigRefs: nil,
								App:               "tsc",
								Args:              []string{"echo {toolCache}"},
								Scope:             config.ToolScopeRepository,
							},
						},
						{
							perFileCache: "",
							inherited:    toolenv.Inherited{},
							ID:           "",
							Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
							Files:        nil,
							ProjectPath:  "",
							UnitDir:      "",
							UnitMembers:  nil,
							UnitGuards:   nil,
							Coverage:     "",
							ToolName:     "eslint",
							Operation:    config.OpLint,
							OpConfig: config.ToolOperation{
								Arity:             "",
								Granularity:       "",
								Globs:             nil,
								ExcludeGlobs:      nil,
								Priority:          0,
								Cache:             nil,
								InvalidateOn:      nil,
								Env:               nil,
								InheritEnv:        nil,
								FailOn:            "",
								Input:             "",
								LSP:               nil,
								Output:            "",
								ManagedConfigRefs: nil,
								App:               "eslint",
								Args:              []string{"echo {toolCache}"},
								Scope:             config.ToolScopeRepository,
							},
						},
					},
				},
			},
		}

		results, err := executor.Execute(context.Background(), plan)
		if err != nil {
			t.Fatalf("Execute() error = %v", err)
		}

		if len(results[0].Results) != 2 {
			t.Fatalf("expected 2 results, got %d", len(results[0].Results))
		}

		tscOutput := strings.TrimSpace(results[0].Results[0].Output)
		eslintOutput := strings.TrimSpace(results[0].Results[1].Output)

		if tscOutput == eslintOutput {
			t.Errorf("different tools should have different cache paths, both got: %q", tscOutput)
		}
		if tscOutput != tscCache {
			t.Errorf("tsc cache path mismatch\ngot:  %q\nwant: %q", tscOutput, tscCache)
		}
		if eslintOutput != eslintCache {
			t.Errorf("eslint cache path mismatch\ngot:  %q\nwant: %q", eslintOutput, eslintCache)
		}
	})
}

func TestJSONFormatterIncludesExcludeGlobs(t *testing.T) {
	plan := &ExecutionPlan{
		ConfigName: "",
		FailOn:     "",
		Skipped:    nil,
		Groups: []TaskGroup{
			{
				Priority: 0,
				Tasks: []Task{
					{
						perFileCache: "",
						inherited:    toolenv.Inherited{},
						ID:           "",
						Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
						Operation:    "",
						ProjectPath:  "",
						UnitDir:      "",
						UnitMembers:  nil,
						UnitGuards:   nil,
						Coverage:     "",
						ToolName:     "with-exclude",
						OpConfig: config.ToolOperation{
							Arity:             "",
							Granularity:       "",
							Priority:          0,
							Cache:             nil,
							InvalidateOn:      nil,
							Env:               nil,
							InheritEnv:        nil,
							FailOn:            "",
							Input:             "",
							LSP:               nil,
							Output:            "",
							ManagedConfigRefs: nil,
							App:               "linter",
							Args:              []string{"--check"},
							Scope:             config.ToolScopeRepository,
							Globs:             []string{"**/*.go"},
							ExcludeGlobs:      []string{"vendor/**", "**/*_generated.go"},
						},
						Files: []string{"/repo/main.go"},
					},
					{
						perFileCache: "",
						inherited:    toolenv.Inherited{},
						ID:           "",
						Tool:         config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
						Operation:    "",
						ProjectPath:  "",
						UnitDir:      "",
						UnitMembers:  nil,
						UnitGuards:   nil,
						Coverage:     "",
						ToolName:     "without-exclude",
						OpConfig: config.ToolOperation{
							Arity:             "",
							Granularity:       "",
							ExcludeGlobs:      nil,
							Priority:          0,
							Cache:             nil,
							InvalidateOn:      nil,
							Env:               nil,
							InheritEnv:        nil,
							FailOn:            "",
							Input:             "",
							LSP:               nil,
							Output:            "",
							ManagedConfigRefs: nil,
							App:               "linter2",
							Args:              []string{"--check"},
							Scope:             config.ToolScopeRepository,
							Globs:             []string{"**/*.go"},
						},
						Files: []string{"/repo/other.go"},
					},
				},
			},
		},
	}

	formatter := NewJSONFormatter()
	output := formatter.Format(plan, "/repo", "/repo", config.OpLint)

	var parsed PlanJSON
	if err := json.Unmarshal([]byte(output), &parsed); err != nil {
		t.Fatalf("failed to unmarshal JSON: %v\noutput: %s", err, output)
	}

	if len(parsed.Groups) != 1 {
		t.Fatalf("len(Groups) = %d, want 1", len(parsed.Groups))
	}

	var tasks []TaskJSON
	for _, pg := range parsed.Groups[0].ParallelGroups {
		tasks = append(tasks, pg.Tasks...)
	}
	if len(tasks) != 2 {
		t.Fatalf("len(tasks) = %d, want 2", len(tasks))
	}

	byName := map[string]TaskJSON{}
	for _, task := range tasks {
		byName[task.ToolName] = task
	}

	withExclude, ok := byName["with-exclude"]
	if !ok {
		t.Fatal("missing task 'with-exclude' in JSON output")
	}
	wantExcludes := []string{"vendor/**", "**/*_generated.go"}
	if len(withExclude.ExcludeGlobs) != len(wantExcludes) {
		t.Fatalf("ExcludeGlobs length = %d, want %d", len(withExclude.ExcludeGlobs), len(wantExcludes))
	}
	for i, want := range wantExcludes {
		if withExclude.ExcludeGlobs[i] != want {
			t.Errorf("ExcludeGlobs[%d] = %q, want %q", i, withExclude.ExcludeGlobs[i], want)
		}
	}

	withoutExclude, ok := byName["without-exclude"]
	if !ok {
		t.Fatal("missing task 'without-exclude' in JSON output")
	}
	if len(withoutExclude.ExcludeGlobs) != 0 {
		t.Errorf("ExcludeGlobs should be empty when not set, got %v", withoutExclude.ExcludeGlobs)
	}

	// Verify omitempty by counting raw occurrences: only the with-exclude task
	// should produce an "excludeGlobs" key in the JSON output.
	if got := strings.Count(output, `"excludeGlobs"`); got != 1 {
		t.Errorf(`count of "excludeGlobs" in output = %d, want 1 (omitempty must drop it from without-exclude)`, got)
	}
}
