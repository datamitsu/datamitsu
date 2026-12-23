package install

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/datamitsu/datamitsu/internal/config"

	"github.com/dop251/goja"
)

func TestNewInstaller(t *testing.T) {
	rootPath := "/tmp/root"
	cwdPath := "/tmp/root/project"
	projectTypes := []string{"node", "go"}
	configs := config.MapOfManagedConfigs{}
	vm := goja.New()

	installer := NewInstaller(rootPath, cwdPath, projectTypes, nil, configs, vm, nil)

	if installer == nil {
		t.Fatal("NewInstaller() returned nil")
	}

	if installer.rootPath != rootPath {
		t.Errorf("rootPath = %q, want %q", installer.rootPath, rootPath)
	}

	if installer.cwdPath != cwdPath {
		t.Errorf("cwdPath = %q, want %q", installer.cwdPath, cwdPath)
	}

	if len(installer.projectTypes) != 2 {
		t.Errorf("len(projectTypes) = %d, want 2", len(installer.projectTypes))
	}
}

func TestIsApplicable(t *testing.T) {
	installer := &Installer{
		rootPath:          "",
		cwdPath:           "",
		projectLocations:  nil,
		selectedTools:     nil,
		repoProjectTypes:  nil,
		configs:           nil,
		vm:                nil,
		layerMap:          nil,
		force:             false,
		createMissingOnly: false,
		projectTypes:      []string{"node", "go"},
	}

	tests := []struct {
		name     string
		cfg      config.ManagedConfig
		expected bool
	}{
		{
			name:     "no project types specified",
			cfg:      config.ManagedConfig{ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil},
			expected: true,
		},
		{
			name: "matching project type",
			cfg: config.ManagedConfig{
				Tools:             nil,
				Scope:             "",
				OtherFileNameList: nil,
				DeleteOnly:        false,
				LinkTarget:        "",
				ExpectChainHash:   "",
				Ejectable:         false,
				Placement:         "",
				Render:            nil,
				Content:           nil,
				ProjectTypes:      []string{"node"},
			},
			expected: true,
		},
		{
			name: "non-matching project type",
			cfg: config.ManagedConfig{
				Tools:             nil,
				Scope:             "",
				OtherFileNameList: nil,
				DeleteOnly:        false,
				LinkTarget:        "",
				ExpectChainHash:   "",
				Ejectable:         false,
				Placement:         "",
				Render:            nil,
				Content:           nil,
				ProjectTypes:      []string{"rust"},
			},
			expected: false,
		},
		{
			name: "one matching, one non-matching",
			cfg: config.ManagedConfig{
				Tools:             nil,
				Scope:             "",
				OtherFileNameList: nil,
				DeleteOnly:        false,
				LinkTarget:        "",
				ExpectChainHash:   "",
				Ejectable:         false,
				Placement:         "",
				Render:            nil,
				Content:           nil,
				ProjectTypes:      []string{"node", "rust"},
			},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := installer.isApplicable(tt.cfg)
			if result != tt.expected {
				t.Errorf("isApplicable() = %v, want %v", result, tt.expected)
			}
		})
	}
}

func TestIsToolSelected(t *testing.T) {
	tests := []struct {
		name          string
		selectedTools []string
		cfg           config.ManagedConfig
		expected      bool
	}{
		{
			name:          "no filter, config without tools",
			selectedTools: nil,
			cfg:           config.ManagedConfig{ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil},
			expected:      true,
		},
		{
			name:          "no filter, config with tools",
			selectedTools: nil,
			cfg:           config.ManagedConfig{ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil, Tools: []string{"golangci-lint"}},
			expected:      true,
		},
		{
			name:          "filter matches",
			selectedTools: []string{"golangci-lint"},
			cfg:           config.ManagedConfig{ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil, Tools: []string{"golangci-lint"}},
			expected:      true,
		},
		{
			name:          "filter does not match",
			selectedTools: []string{"golangci-lint"},
			cfg:           config.ManagedConfig{ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil, Tools: []string{"prettier"}},
			expected:      false,
		},
		{
			name:          "filter active, config has no tools (infra)",
			selectedTools: []string{"golangci-lint"},
			cfg:           config.ManagedConfig{ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil},
			expected:      false,
		},
		{
			name:          "intersection of multiple",
			selectedTools: []string{"a", "b"},
			cfg:           config.ManagedConfig{ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil, Tools: []string{"b", "c"}},
			expected:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			installer := &Installer{rootPath: "", cwdPath: "", projectTypes: nil, projectLocations: nil, repoProjectTypes: nil, configs: nil, vm: nil, layerMap: nil, force: false, createMissingOnly: false, selectedTools: tt.selectedTools}
			if got := installer.isToolSelected(tt.cfg); got != tt.expected {
				t.Errorf("isToolSelected() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestInstallAllFiltersBySelectedTools(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "content"
	})
	contentFunc := vm.Get("contentFunc")

	configs := config.MapOfManagedConfigs{
		".golangci.yml": {ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Tools: []string{"golangci-lint"}, Content: contentFunc},
		".prettierrc":   {ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Tools: []string{"prettier"}, Content: contentFunc},
		".gitignore":    {ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: contentFunc}, // infra, no tools association
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, []string{"golangci-lint"}, configs, vm, nil)

	ctx := context.Background()
	results, err := installer.InstallAll(ctx, false)
	if err != nil {
		t.Fatalf("InstallAll() error = %v", err)
	}

	for _, r := range results {
		if r.ConfigName == ".golangci.yml" {
			if r.Action != "created" {
				t.Errorf(".golangci.yml Action = %q, want %q", r.Action, "created")
			}
		} else if r.Action != "skipped" {
			t.Errorf("%s Action = %q, want %q (filtered out)", r.ConfigName, r.Action, "skipped")
		}
	}

	if !installer.fileExists(filepath.Join(tmpDir, ".golangci.yml")) {
		t.Error(".golangci.yml should be created")
	}
	if installer.fileExists(filepath.Join(tmpDir, ".prettierrc")) {
		t.Error(".prettierrc should NOT be created under --tools golangci-lint")
	}
	if installer.fileExists(filepath.Join(tmpDir, ".gitignore")) {
		t.Error(".gitignore (infra) should NOT be created under --tools golangci-lint")
	}
}

func TestInstallAllNoToolFilterInstallsAll(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "content"
	})
	contentFunc := vm.Get("contentFunc")

	configs := config.MapOfManagedConfigs{
		".golangci.yml": {ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Tools: []string{"golangci-lint"}, Content: contentFunc},
		".prettierrc":   {ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Tools: []string{"prettier"}, Content: contentFunc},
		".gitignore":    {ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: contentFunc},
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, configs, vm, nil)

	ctx := context.Background()
	results, err := installer.InstallAll(ctx, false)
	if err != nil {
		t.Fatalf("InstallAll() error = %v", err)
	}

	for _, r := range results {
		if r.Action != "created" {
			t.Errorf("%s Action = %q, want %q (no filter installs all)", r.ConfigName, r.Action, "created")
		}
	}
	for _, name := range []string{".golangci.yml", ".prettierrc", ".gitignore"} {
		if !installer.fileExists(filepath.Join(tmpDir, name)) {
			t.Errorf("%s should be created with no tool filter", name)
		}
	}
}

func TestInstallAllToolFilterDryRun(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "content"
	})
	contentFunc := vm.Get("contentFunc")

	configs := config.MapOfManagedConfigs{
		".golangci.yml": {ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Tools: []string{"golangci-lint"}, Content: contentFunc},
		".prettierrc":   {ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Tools: []string{"prettier"}, Content: contentFunc},
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, []string{"golangci-lint"}, configs, vm, nil)

	ctx := context.Background()
	results, err := installer.InstallAll(ctx, true)
	if err != nil {
		t.Fatalf("InstallAll() error = %v", err)
	}

	for _, r := range results {
		if r.ConfigName == ".golangci.yml" {
			if r.Action != "created" {
				t.Errorf(".golangci.yml Action = %q, want %q", r.Action, "created")
			}
		} else if r.Action != "skipped" {
			t.Errorf("%s Action = %q, want %q (filtered out)", r.ConfigName, r.Action, "skipped")
		}
	}

	if installer.fileExists(filepath.Join(tmpDir, ".golangci.yml")) {
		t.Error(".golangci.yml should NOT exist on disk in dry-run mode")
	}
}

func TestFileExists(t *testing.T) {
	tmpDir := t.TempDir()
	installer := &Installer{rootPath: "", cwdPath: "", projectTypes: nil, projectLocations: nil, selectedTools: nil, repoProjectTypes: nil, configs: nil, vm: nil, layerMap: nil, force: false, createMissingOnly: false}

	t.Run("file exists", func(t *testing.T) {
		filePath := filepath.Join(tmpDir, "test.txt")
		if err := os.WriteFile(filePath, []byte("test"), 0o644); err != nil {
			t.Fatalf("failed to create test file: %v", err)
		}

		if !installer.fileExists(filePath) {
			t.Error("fileExists() = false, want true")
		}
	})

	t.Run("file does not exist", func(t *testing.T) {
		filePath := filepath.Join(tmpDir, "nonexistent.txt")

		if installer.fileExists(filePath) {
			t.Error("fileExists() = true, want false")
		}
	})
}

func TestInstallConfigSkipped(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	installer := NewInstaller(tmpDir, tmpDir, []string{"node"}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		Tools:             nil,
		Scope:             "",
		OtherFileNameList: nil,
		DeleteOnly:        false,
		LinkTarget:        "",
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           nil,
		ProjectTypes:      []string{"rust"},
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "test.yml", cfg, false)

	if result.Action != "skipped" {
		t.Errorf("Action = %q, want %q", result.Action, "skipped")
	}
}

func TestInstallConfigDeleteOnly(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	altFile := filepath.Join(tmpDir, "alt.yml")
	if err := os.WriteFile(altFile, []byte("old"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		Scope:             "",
		LinkTarget:        "",
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           nil,
		OtherFileNameList: []string{"alt.yml"},
		DeleteOnly:        true,
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "main.yml", cfg, false)

	if result.Action != "deleted" {
		t.Errorf("Action = %q, want %q", result.Action, "deleted")
	}

	if len(result.DeletedFiles) != 1 {
		t.Errorf("len(DeletedFiles) = %d, want 1", len(result.DeletedFiles))
	}

	if installer.fileExists(altFile) {
		t.Error("alt file should be deleted")
	}
}

func TestInstallConfigCreated(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "new content"
	})

	contentFunc := vm.Get("contentFunc")

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		Scope:             "",
		OtherFileNameList: nil,
		DeleteOnly:        false,
		LinkTarget:        "",
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           contentFunc,
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "test.yml", cfg, false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	if result.Action != "created" {
		t.Errorf("Action = %q, want %q", result.Action, "created")
	}

	filePath := filepath.Join(tmpDir, "test.yml")
	if !installer.fileExists(filePath) {
		t.Error("file should be created")
	}

	content, _ := os.ReadFile(filePath)
	if string(content) != "new content" {
		t.Errorf("content = %q, want %q", string(content), "new content")
	}
}

func TestInstallConfigDryRun(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "new content"
	})

	contentFunc := vm.Get("contentFunc")

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		Scope:             "",
		OtherFileNameList: nil,
		DeleteOnly:        false,
		LinkTarget:        "",
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           contentFunc,
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "test.yml", cfg, true)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	if result.Action != "created" {
		t.Errorf("Action = %q, want %q", result.Action, "created")
	}

	filePath := filepath.Join(tmpDir, "test.yml")
	if installer.fileExists(filePath) {
		t.Error("file should not be created in dry run mode")
	}
}

func TestInstallConfigScopeGitRootSkipsWhenNotAtRoot(t *testing.T) {
	tmpDir := t.TempDir()
	cwdDir := filepath.Join(tmpDir, "subdir")
	_ = os.MkdirAll(cwdDir, 0o755)

	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "content"
	})

	contentFunc := vm.Get("contentFunc")

	installer := NewInstaller(tmpDir, cwdDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		LinkTarget:        "",
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Scope:             config.ScopeGitRoot,
		Content:           contentFunc,
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "test.yml", cfg, false)

	if result.Action != "skipped" {
		t.Errorf("Action = %q, want %q", result.Action, "skipped")
	}

	rootFilePath := filepath.Join(tmpDir, "test.yml")
	if installer.fileExists(rootFilePath) {
		t.Error("file should not be created when cwdPath != rootPath")
	}
}

func TestInstallConfigScopeGitRootRunsAtRoot(t *testing.T) {
	tmpDir := t.TempDir()

	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "content"
	})

	contentFunc := vm.Get("contentFunc")

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		LinkTarget:        "",
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Scope:             config.ScopeGitRoot,
		Content:           contentFunc,
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "test.yml", cfg, false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	if result.Action != "created" {
		t.Errorf("Action = %q, want %q", result.Action, "created")
	}

	rootFilePath := filepath.Join(tmpDir, "test.yml")
	if !installer.fileExists(rootFilePath) {
		t.Error("file should be created at root when cwdPath == rootPath")
	}
}

func TestInstallConfigScopeGitRootWithProjectTypesSkipsWhenTypeNotMatched(t *testing.T) {
	tmpDir := t.TempDir()

	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "content"
	})

	contentFunc := vm.Get("contentFunc")

	installer := NewInstaller(tmpDir, tmpDir, []string{"node"}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		LinkTarget:        "",
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Scope:             config.ScopeGitRoot,
		ProjectTypes:      []string{"rust"},
		Content:           contentFunc,
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "test.yml", cfg, false)

	if result.Action != "skipped" {
		t.Errorf("Action = %q, want %q", result.Action, "skipped")
	}
}

func TestInstallConfigDeletesAlternatives(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	alt1 := filepath.Join(tmpDir, "alt1.yml")
	alt2 := filepath.Join(tmpDir, "alt2.yml")
	if err := os.WriteFile(alt1, []byte("old"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}
	if err := os.WriteFile(alt2, []byte("old"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "new content"
	})

	contentFunc := vm.Get("contentFunc")

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		Scope:             "",
		DeleteOnly:        false,
		LinkTarget:        "",
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		OtherFileNameList: []string{"alt1.yml", "alt2.yml"},
		Content:           contentFunc,
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "main.yml", cfg, false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	if len(result.DeletedFiles) != 2 {
		t.Errorf("len(DeletedFiles) = %d, want 2", len(result.DeletedFiles))
	}

	if installer.fileExists(alt1) || installer.fileExists(alt2) {
		t.Error("alternative files should be deleted")
	}
}

func TestInstallAll(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "content"
	})

	contentFunc := vm.Get("contentFunc")

	configs := config.MapOfManagedConfigs{
		"config1.yml": {
			ProjectTypes:      nil,
			Tools:             nil,
			Scope:             "",
			OtherFileNameList: nil,
			DeleteOnly:        false,
			LinkTarget:        "",
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Content:           contentFunc,
		},
		"config2.yml": {
			ProjectTypes:      nil,
			Tools:             nil,
			Scope:             "",
			OtherFileNameList: nil,
			DeleteOnly:        false,
			LinkTarget:        "",
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Content:           contentFunc,
		},
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, configs, vm, nil)

	ctx := context.Background()
	results, err := installer.InstallAll(ctx, false)
	if err != nil {
		t.Fatalf("InstallAll() error = %v", err)
	}

	if len(results) != 2 {
		t.Errorf("len(results) = %d, want 2", len(results))
	}

	for _, result := range results {
		if result.Error != nil {
			t.Errorf("result for %s has error: %v", result.ConfigName, result.Error)
		}
	}
}

func TestInstallSymlinkSetsLinkTarget(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	if err := os.WriteFile(filepath.Join(tmpDir, "AGENTS.md"), []byte("target"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	tests := []struct {
		name           string
		configName     string
		linkTarget     string
		expectedTarget string
		dryRun         bool
	}{
		{
			dryRun:         false,
			name:           "same-dir link target",
			configName:     "CLAUDE.md",
			linkTarget:     "AGENTS.md",
			expectedTarget: "AGENTS.md",
		},
		{
			dryRun:         false,
			name:           "parent-dir link target for nested config",
			configName:     ".cursor/rules",
			linkTarget:     "../AGENTS.md",
			expectedTarget: "../AGENTS.md",
		},
		{
			name:           "link target set in dry run",
			configName:     "GEMINI.md",
			linkTarget:     "AGENTS.md",
			expectedTarget: "AGENTS.md",
			dryRun:         true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.ManagedConfig{
				ProjectTypes:      nil,
				Tools:             nil,
				OtherFileNameList: nil,
				DeleteOnly:        false,
				ExpectChainHash:   "",
				Ejectable:         false,
				Placement:         "",
				Render:            nil,
				Content:           nil,
				Scope:             config.ScopeGitRoot,
				LinkTarget:        tt.linkTarget,
			}

			ctx := context.Background()
			result := installer.installConfig(ctx, tt.configName, cfg, tt.dryRun)

			if result.Error != nil {
				t.Fatalf("installConfig() error = %v", result.Error)
			}

			if result.Action != "linked" {
				t.Errorf("Action = %q, want %q", result.Action, "linked")
			}

			if result.LinkTarget != tt.expectedTarget {
				t.Errorf("LinkTarget = %q, want %q", result.LinkTarget, tt.expectedTarget)
			}
		})
	}
}

func TestInstallConfigLinkTargetCreatesSymlink(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	// Create the target file that the symlink will point to
	targetPath := filepath.Join(tmpDir, "AGENTS.md")
	if err := os.WriteFile(targetPath, []byte("# Agents"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           nil,
		Scope:             config.ScopeGitRoot,
		LinkTarget:        "AGENTS.md",
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "CLAUDE.md", cfg, false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	if result.Action != "linked" {
		t.Errorf("Action = %q, want %q", result.Action, "linked")
	}

	symlinkPath := filepath.Join(tmpDir, "CLAUDE.md")
	linkDest, err := os.Readlink(symlinkPath)
	if err != nil {
		t.Fatalf("Readlink() error = %v", err)
	}

	if linkDest != "AGENTS.md" {
		t.Errorf("symlink target = %q, want %q", linkDest, "AGENTS.md")
	}
}

func TestInstallConfigLinkTargetUpdatesStaleSymlink(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	// Create old target and new target
	if err := os.WriteFile(filepath.Join(tmpDir, "OLD.md"), []byte("old"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "AGENTS.md"), []byte("new"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	// Create an existing stale symlink pointing to old target
	symlinkPath := filepath.Join(tmpDir, "CLAUDE.md")
	_ = os.Symlink("OLD.md", symlinkPath)

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           nil,
		Scope:             config.ScopeGitRoot,
		LinkTarget:        "AGENTS.md",
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "CLAUDE.md", cfg, false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	if result.Action != "linked" {
		t.Errorf("Action = %q, want %q", result.Action, "linked")
	}

	linkDest, err := os.Readlink(symlinkPath)
	if err != nil {
		t.Fatalf("Readlink() error = %v", err)
	}

	if linkDest != "AGENTS.md" {
		t.Errorf("symlink target = %q, want %q", linkDest, "AGENTS.md")
	}
}

func TestInstallConfigLinkTargetReplacesRegularFile(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	// Create a regular file that will be replaced by symlink
	symlinkPath := filepath.Join(tmpDir, "CLAUDE.md")
	if err := os.WriteFile(symlinkPath, []byte("regular file"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "AGENTS.md"), []byte("target"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           nil,
		Scope:             config.ScopeGitRoot,
		LinkTarget:        "AGENTS.md",
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "CLAUDE.md", cfg, false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	if result.Action != "linked" {
		t.Errorf("Action = %q, want %q", result.Action, "linked")
	}

	info, err := os.Lstat(symlinkPath)
	if err != nil {
		t.Fatalf("Lstat() error = %v", err)
	}

	if info.Mode()&os.ModeSymlink == 0 {
		t.Error("expected symlink, got regular file")
	}
}

func TestInstallConfigLinkTargetIdempotent(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	if err := os.WriteFile(filepath.Join(tmpDir, "AGENTS.md"), []byte("target"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           nil,
		Scope:             config.ScopeGitRoot,
		LinkTarget:        "AGENTS.md",
	}

	ctx := context.Background()

	// Run twice - should be idempotent
	result1 := installer.installConfig(ctx, "CLAUDE.md", cfg, false)
	if result1.Error != nil {
		t.Fatalf("first installConfig() error = %v", result1.Error)
	}

	result2 := installer.installConfig(ctx, "CLAUDE.md", cfg, false)
	if result2.Error != nil {
		t.Fatalf("second installConfig() error = %v", result2.Error)
	}

	if result2.Action != "linked" {
		t.Errorf("Action = %q, want %q", result2.Action, "linked")
	}

	symlinkPath := filepath.Join(tmpDir, "CLAUDE.md")
	linkDest, err := os.Readlink(symlinkPath)
	if err != nil {
		t.Fatalf("Readlink() error = %v", err)
	}

	if linkDest != "AGENTS.md" {
		t.Errorf("symlink target = %q, want %q", linkDest, "AGENTS.md")
	}
}

func TestInstallConfigLinkTargetDryRun(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           nil,
		Scope:             config.ScopeGitRoot,
		LinkTarget:        "AGENTS.md",
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "CLAUDE.md", cfg, true)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	if result.Action != "linked" {
		t.Errorf("Action = %q, want %q", result.Action, "linked")
	}

	symlinkPath := filepath.Join(tmpDir, "CLAUDE.md")
	if installer.fileExists(symlinkPath) {
		t.Error("symlink should not be created in dry run mode")
	}
}

func TestInstallConfigLinkTargetNestedPath(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	if err := os.WriteFile(filepath.Join(tmpDir, "AGENTS.md"), []byte("target"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	// Symlink in a subdirectory pointing to parent
	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           nil,
		Scope:             config.ScopeGitRoot,
		LinkTarget:        "../AGENTS.md",
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, ".cursor/rules", cfg, false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	if result.Action != "linked" {
		t.Errorf("Action = %q, want %q", result.Action, "linked")
	}

	symlinkPath := filepath.Join(tmpDir, ".cursor", "rules")
	linkDest, err := os.Readlink(symlinkPath)
	if err != nil {
		t.Fatalf("Readlink() error = %v", err)
	}

	if linkDest != "../AGENTS.md" {
		t.Errorf("symlink target = %q, want %q", linkDest, "../AGENTS.md")
	}
}

func TestInstallConfigLinkTargetIgnoresContentAndDeleteOnly(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	if err := os.WriteFile(filepath.Join(tmpDir, "AGENTS.md"), []byte("target"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	// Set up a content function that should NOT be called
	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "should not be written"
	})
	contentFunc := vm.Get("contentFunc")

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Scope:             config.ScopeGitRoot,
		LinkTarget:        "AGENTS.md",
		Content:           contentFunc,
		DeleteOnly:        true,
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "CLAUDE.md", cfg, false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	if result.Action != "linked" {
		t.Errorf("Action = %q, want %q", result.Action, "linked")
	}

	// Verify it's a symlink, not a regular file with content
	symlinkPath := filepath.Join(tmpDir, "CLAUDE.md")
	info, err := os.Lstat(symlinkPath)
	if err != nil {
		t.Fatalf("Lstat() error = %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Error("expected symlink, got regular file")
	}
}

func TestInstallAllAgentsMDAndSymlinks(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	// Content function for AGENTS.md: preserve existing or create stub
	_ = vm.Set("agentsContentFunc", func(ctx goja.Value) string {
		obj := ctx.ToObject(vm)
		existing := obj.Get("existingContent")
		if existing != nil && !goja.IsUndefined(existing) && !goja.IsNull(existing) {
			return existing.String()
		}
		return "# Agents\n\nThis file contains instructions for AI coding assistants.\n"
	})
	agentsContentFunc := vm.Get("agentsContentFunc")

	configs := config.MapOfManagedConfigs{
		"AGENTS.md": {
			ProjectTypes:      nil,
			Tools:             nil,
			OtherFileNameList: nil,
			DeleteOnly:        false,
			LinkTarget:        "",
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Content:           agentsContentFunc,
			Scope:             config.ScopeGitRoot,
		},
		"CLAUDE.md": {
			ProjectTypes:      nil,
			Tools:             nil,
			OtherFileNameList: nil,
			DeleteOnly:        false,
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Content:           nil,
			LinkTarget:        "AGENTS.md",
			Scope:             config.ScopeGitRoot,
		},
		"GEMINI.md": {
			ProjectTypes:      nil,
			Tools:             nil,
			OtherFileNameList: nil,
			DeleteOnly:        false,
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Content:           nil,
			LinkTarget:        "AGENTS.md",
			Scope:             config.ScopeGitRoot,
		},
		".cursorrules": {
			ProjectTypes:      nil,
			Tools:             nil,
			OtherFileNameList: nil,
			DeleteOnly:        false,
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Content:           nil,
			LinkTarget:        "AGENTS.md",
			Scope:             config.ScopeGitRoot,
		},
		".cursor/rules": {
			ProjectTypes:      nil,
			Tools:             nil,
			OtherFileNameList: nil,
			DeleteOnly:        false,
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Content:           nil,
			LinkTarget:        "../AGENTS.md",
			Scope:             config.ScopeGitRoot,
		},
		".windsurfrules": {
			ProjectTypes:      nil,
			Tools:             nil,
			OtherFileNameList: nil,
			DeleteOnly:        false,
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Content:           nil,
			LinkTarget:        "AGENTS.md",
			Scope:             config.ScopeGitRoot,
		},
		".github/copilot-instructions.md": {
			ProjectTypes:      nil,
			Tools:             nil,
			OtherFileNameList: nil,
			DeleteOnly:        false,
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Content:           nil,
			LinkTarget:        "../AGENTS.md",
			Scope:             config.ScopeGitRoot,
		},
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, configs, vm, nil)

	ctx := context.Background()
	results, err := installer.InstallAll(ctx, false)
	if err != nil {
		t.Fatalf("InstallAll() error = %v", err)
	}

	if len(results) != 7 {
		t.Errorf("len(results) = %d, want 7", len(results))
	}

	for _, result := range results {
		if result.Error != nil {
			t.Errorf("result for %s has error: %v", result.ConfigName, result.Error)
		}
	}

	// Verify AGENTS.md was created with stub content
	agentsPath := filepath.Join(tmpDir, "AGENTS.md")
	content, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatalf("ReadFile(AGENTS.md) error = %v", err)
	}
	expectedContent := "# Agents\n\nThis file contains instructions for AI coding assistants.\n"
	if string(content) != expectedContent {
		t.Errorf("AGENTS.md content = %q, want %q", string(content), expectedContent)
	}

	// Verify root-level symlinks point to AGENTS.md
	rootSymlinks := []string{"CLAUDE.md", "GEMINI.md", ".cursorrules", ".windsurfrules"}
	for _, name := range rootSymlinks {
		symlinkPath := filepath.Join(tmpDir, name)
		linkDest, err := os.Readlink(symlinkPath)
		if err != nil {
			t.Fatalf("Readlink(%s) error = %v", name, err)
		}
		if linkDest != "AGENTS.md" {
			t.Errorf("%s symlink target = %q, want %q", name, linkDest, "AGENTS.md")
		}
	}

	// Verify nested symlinks point to ../AGENTS.md
	nestedSymlinks := map[string]string{
		".cursor/rules":                   "../AGENTS.md",
		".github/copilot-instructions.md": "../AGENTS.md",
	}
	for name, expectedTarget := range nestedSymlinks {
		symlinkPath := filepath.Join(tmpDir, name)
		linkDest, err := os.Readlink(symlinkPath)
		if err != nil {
			t.Fatalf("Readlink(%s) error = %v", name, err)
		}
		if linkDest != expectedTarget {
			t.Errorf("%s symlink target = %q, want %q", name, linkDest, expectedTarget)
		}
	}
}

func TestInstallAgentsMDPreservesExistingContent(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	// Create an existing AGENTS.md with user content
	existingAgentsContent := "# My Custom Agents Config\n\nCustom instructions here.\n"
	if err := os.WriteFile(filepath.Join(tmpDir, "AGENTS.md"), []byte(existingAgentsContent), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	_ = vm.Set("agentsContentFunc", func(ctx goja.Value) string {
		obj := ctx.ToObject(vm)
		existing := obj.Get("existingContent")
		if existing != nil && !goja.IsUndefined(existing) && !goja.IsNull(existing) {
			return existing.String()
		}
		return "# Agents\n\nThis file contains instructions for AI coding assistants.\n"
	})
	agentsContentFunc := vm.Get("agentsContentFunc")

	configs := config.MapOfManagedConfigs{
		"AGENTS.md": {
			ProjectTypes:      nil,
			Tools:             nil,
			OtherFileNameList: nil,
			DeleteOnly:        false,
			LinkTarget:        "",
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Content:           agentsContentFunc,
			Scope:             config.ScopeGitRoot,
		},
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, configs, vm, nil)

	ctx := context.Background()
	results, err := installer.InstallAll(ctx, false)
	if err != nil {
		t.Fatalf("InstallAll() error = %v", err)
	}

	// Verify AGENTS.md preserved existing content
	for _, result := range results {
		if result.ConfigName == "AGENTS.md" {
			if result.Action != "patched" {
				t.Errorf("Action = %q, want %q", result.Action, "patched")
			}
		}
	}

	content, err := os.ReadFile(filepath.Join(tmpDir, "AGENTS.md"))
	if err != nil {
		t.Fatalf("ReadFile(AGENTS.md) error = %v", err)
	}
	if string(content) != existingAgentsContent {
		t.Errorf("AGENTS.md content = %q, want %q", string(content), existingAgentsContent)
	}
}

func TestInstallConfigSetsScope(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "content"
	})
	contentFunc := vm.Get("contentFunc")

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)
	ctx := context.Background()

	t.Run("scope git-root", func(t *testing.T) {
		cfg := config.ManagedConfig{
			ProjectTypes:      nil,
			Tools:             nil,
			OtherFileNameList: nil,
			DeleteOnly:        false,
			LinkTarget:        "",
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Scope:             config.ScopeGitRoot,
			Content:           contentFunc,
		}
		result := installer.installConfig(ctx, "root.yml", cfg, true)
		if result.Scope != config.ScopeGitRoot {
			t.Errorf("Scope = %q, want %q", result.Scope, config.ScopeGitRoot)
		}
	})

	t.Run("scope empty (project default)", func(t *testing.T) {
		cfg := config.ManagedConfig{
			ProjectTypes:      nil,
			Tools:             nil,
			Scope:             "",
			OtherFileNameList: nil,
			DeleteOnly:        false,
			LinkTarget:        "",
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Content:           contentFunc,
		}
		result := installer.installConfig(ctx, "local.yml", cfg, true)
		if result.Scope != "" {
			t.Errorf("Scope = %q, want empty", result.Scope)
		}
	})

	t.Run("scope preserved on skipped config", func(t *testing.T) {
		cfg := config.ManagedConfig{
			Tools:             nil,
			OtherFileNameList: nil,
			DeleteOnly:        false,
			LinkTarget:        "",
			ExpectChainHash:   "",
			Ejectable:         false,
			Placement:         "",
			Render:            nil,
			Content:           nil,
			Scope:             config.ScopeGitRoot,
			ProjectTypes:      []string{"rust"},
		}
		result := installer.installConfig(ctx, "skip.yml", cfg, true)
		if result.Action != "skipped" {
			t.Errorf("Action = %q, want %q", result.Action, "skipped")
		}
		if result.Scope != config.ScopeGitRoot {
			t.Errorf("Scope = %q, want %q on skipped config", result.Scope, config.ScopeGitRoot)
		}
	})
}

func TestGenerateContentWithContext(t *testing.T) {
	tmpDir := t.TempDir()
	cwdDir := filepath.Join(tmpDir, "project")
	_ = os.MkdirAll(cwdDir, 0o755)

	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		obj := ctx.ToObject(vm)
		rootPath := obj.Get("rootPath").String()
		cwdPath := obj.Get("cwdPath").String()
		return rootPath + ":" + cwdPath
	})

	contentFunc := vm.Get("contentFunc")

	installer := NewInstaller(tmpDir, cwdDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		Scope:             "",
		OtherFileNameList: nil,
		DeleteOnly:        false,
		LinkTarget:        "",
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           contentFunc,
	}

	existingContent := "old"
	originalContent := "old"
	existingPath := "/tmp/old.yml"

	content, skip, err := installer.generateContent(context.Background(), cfg, "", &existingContent, &originalContent, &existingPath)
	if err != nil {
		t.Fatalf("generateContent() error = %v", err)
	}
	if skip {
		t.Fatal("generateContent() unexpectedly signaled skip")
	}

	expected := tmpDir + ":" + cwdDir
	if content != expected {
		t.Errorf("content = %q, want %q", content, expected)
	}
}

// A content() returning undefined is an explicit opt-out: the file is skipped
// (not errored, not written). This backs the "manage only if it already exists"
// generator pattern (e.g. dependabot).
func TestInstallConfigSkipsOnUndefinedContent(t *testing.T) {
	tmpDir := t.TempDir()

	vm := goja.New()
	_ = vm.Set("contentFunc", func(_ goja.Value) goja.Value { return goja.Undefined() })
	contentFunc := vm.Get("contentFunc")

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)
	cfg := config.ManagedConfig{ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: contentFunc}

	result := installer.installConfig(context.Background(), "opt-out.yml", cfg, false)
	if result.Error != nil {
		t.Fatalf("installConfig() error = %v, want nil (undefined is opt-out, not error)", result.Error)
	}
	if result.Action != "skipped" {
		t.Errorf("Action = %q, want %q", result.Action, "skipped")
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "opt-out.yml")); !os.IsNotExist(err) {
		t.Errorf("opt-out.yml should not have been written, stat err = %v", err)
	}
}

// content() receives the detected project context: projectTypes plus
// projectLocations ({type, path} relative to the git root).
func TestGenerateContentExposesProjectContext(t *testing.T) {
	tmpDir := t.TempDir()

	vm := goja.New()
	if _, err := vm.RunString(
		`function contentFunc(ctx){` +
			`var p = ctx.projectLocations;` +
			`return p.length + "|" + p[0].type + "@" + p[0].path + "|" + ctx.projectTypes.join(",");` +
			`}`,
	); err != nil {
		t.Fatalf("failed to define contentFunc: %v", err)
	}
	contentFunc := vm.Get("contentFunc")

	installer := NewInstaller(tmpDir, tmpDir, []string{"golang-package", "npm-package"}, nil, config.MapOfManagedConfigs{}, vm, nil)
	installer.SetProjectLocations([]config.ProjectLocation{
		{Type: "npm-package", Path: "."},
		{Type: "golang-package", Path: "service"},
	})
	cfg := config.ManagedConfig{ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: contentFunc}

	content, skip, err := installer.generateContent(context.Background(), cfg, "", nil, nil, nil)
	if err != nil {
		t.Fatalf("generateContent() error = %v", err)
	}
	if skip {
		t.Fatal("generateContent() unexpectedly signaled skip")
	}
	want := "2|npm-package@.|golang-package,npm-package"
	if content != want {
		t.Errorf("content = %q, want %q", content, want)
	}
}

func TestInstallConfigLinkTargetRejectsTraversal(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	tests := []struct {
		name       string
		linkTarget string
		configName string
		wantError  bool
	}{
		{
			name:       "absolute path rejected",
			linkTarget: "/etc/passwd",
			configName: "CLAUDE.md",
			wantError:  true,
		},
		{
			name:       "traversal above root rejected",
			linkTarget: "../../etc/passwd",
			configName: "CLAUDE.md",
			wantError:  true,
		},
		{
			name:       "deep traversal above root rejected",
			linkTarget: "../../../etc/passwd",
			configName: ".cursor/rules",
			wantError:  true,
		},
		{
			name:       "valid same-dir target accepted",
			linkTarget: "AGENTS.md",
			configName: "CLAUDE.md",
			wantError:  false,
		},
		{
			name:       "valid parent-dir target for nested config accepted",
			linkTarget: "../AGENTS.md",
			configName: ".cursor/rules",
			wantError:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.ManagedConfig{
				ProjectTypes:      nil,
				Tools:             nil,
				OtherFileNameList: nil,
				DeleteOnly:        false,
				ExpectChainHash:   "",
				Ejectable:         false,
				Placement:         "",
				Render:            nil,
				Content:           nil,
				Scope:             config.ScopeGitRoot,
				LinkTarget:        tt.linkTarget,
			}

			ctx := context.Background()
			result := installer.installConfig(ctx, tt.configName, cfg, true)

			if tt.wantError && result.Error == nil {
				t.Errorf("expected error for linkTarget %q, got nil", tt.linkTarget)
			}
			if !tt.wantError && result.Error != nil {
				t.Errorf("unexpected error for linkTarget %q: %v", tt.linkTarget, result.Error)
			}
		})
	}
}

func TestInstallConfigLinkTargetRejectsSymlinkEscape(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	// Create a symlink inside the repo that points outside
	outsideDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(tmpDir, "escape")); err != nil {
		t.Fatalf("failed to create test symlink: %v", err)
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           nil,
		Scope:             config.ScopeGitRoot,
		LinkTarget:        "escape/secret.txt",
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "link.md", cfg, false)

	if result.Error == nil {
		t.Error("expected error for linkTarget through symlink escaping repo root, got nil")
	}
}

func TestInstallConfigLinkTargetRejectsSymlinkEscapeNonExistentTarget(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	// Create a symlink inside the repo that points outside
	outsideDir := t.TempDir()
	if err := os.Symlink(outsideDir, filepath.Join(tmpDir, "escape")); err != nil {
		t.Fatalf("failed to create test symlink: %v", err)
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	// Target file does NOT exist in outsideDir — EvalSymlinks on the full path will fail,
	// but the ancestor check should still catch the escape
	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           nil,
		Scope:             config.ScopeGitRoot,
		LinkTarget:        "escape/new.txt",
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "link.md", cfg, false)

	if result.Error == nil {
		t.Error("expected error for linkTarget through symlink escaping repo root with non-existent target, got nil")
	}
}

func TestInstallConfigLinkTargetRejectsBrokenSymlinkEscape(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	// Create a broken symlink inside the repo pointing to a non-existent outside path.
	// EvalSymlinks will fail for the symlink itself, so the ancestor walk must detect
	// it as an unresolvable symlink rather than skipping to the parent.
	if err := os.Symlink("/outside/missing-dir", filepath.Join(tmpDir, "escape")); err != nil {
		t.Fatalf("failed to create test symlink: %v", err)
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           nil,
		Scope:             config.ScopeGitRoot,
		LinkTarget:        "escape/new.txt",
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "link.md", cfg, false)

	if result.Error == nil {
		t.Error("expected error for linkTarget through broken symlink escaping repo root, got nil")
	}
}

func TestInstallConfigLinkTargetRejectsBrokenLeafSymlink(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	// Create a broken symlink as the direct leaf target (not an intermediate directory).
	// This tests the case where LinkTarget points directly to a broken symlink
	// rather than through one (e.g., "escape" vs "escape/new.txt").
	if err := os.Symlink("/outside/missing", filepath.Join(tmpDir, "escape")); err != nil {
		t.Fatalf("failed to create test symlink: %v", err)
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		OtherFileNameList: nil,
		DeleteOnly:        false,
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		Content:           nil,
		Scope:             config.ScopeGitRoot,
		LinkTarget:        "escape",
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "link.md", cfg, false)

	if result.Error == nil {
		t.Error("expected error for linkTarget that is a broken leaf symlink escaping repo root, got nil")
	}
}

func TestInstallConfigOtherFileNameListSkipsMainFile(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	// Create the main file
	mainFile := filepath.Join(tmpDir, "main.yml")
	if err := os.WriteFile(mainFile, []byte("original content"), 0o644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "new content"
	})
	contentFunc := vm.Get("contentFunc")

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)

	// OtherFileNameList includes the main filename — should be skipped
	cfg := config.ManagedConfig{
		ProjectTypes:      nil,
		Tools:             nil,
		Scope:             "",
		DeleteOnly:        false,
		LinkTarget:        "",
		ExpectChainHash:   "",
		Ejectable:         false,
		Placement:         "",
		Render:            nil,
		OtherFileNameList: []string{"main.yml", "alt.yml"},
		Content:           contentFunc,
	}

	ctx := context.Background()
	result := installer.installConfig(ctx, "main.yml", cfg, false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	// Should be "patched" because the main file existed and was read before content generation
	if result.Action != "patched" {
		t.Errorf("Action = %q, want %q (main file should not be deleted by OtherFileNameList)", result.Action, "patched")
	}

	// main.yml should not appear in DeletedFiles
	for _, d := range result.DeletedFiles {
		if d == mainFile {
			t.Error("main file should not be in DeletedFiles")
		}
	}
}

func TestGenerateContentDatamitsuDir(t *testing.T) {
	tests := []struct {
		name        string
		cwdRelPath  string
		expectedDir string
	}{
		{
			name:        "cwd is root",
			cwdRelPath:  "",
			expectedDir: ".datamitsu",
		},
		{
			name:        "cwd is one level deep",
			cwdRelPath:  "project",
			expectedDir: filepath.Join("..", ".datamitsu"),
		},
		{
			name:        "cwd is two levels deep",
			cwdRelPath:  filepath.Join("packages", "frontend"),
			expectedDir: filepath.Join("..", "..", ".datamitsu"),
		},
		{
			name:        "cwd is three levels deep",
			cwdRelPath:  filepath.Join("packages", "frontend", "src"),
			expectedDir: filepath.Join("..", "..", "..", ".datamitsu"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			cwdDir := tmpDir
			if tt.cwdRelPath != "" {
				cwdDir = filepath.Join(tmpDir, tt.cwdRelPath)
				_ = os.MkdirAll(cwdDir, 0o755)
			}

			vm := goja.New()

			_ = vm.Set("contentFunc", func(ctx goja.Value) string {
				obj := ctx.ToObject(vm)
				datamitsuDir := obj.Get("datamitsuDir")
				if datamitsuDir == nil || goja.IsUndefined(datamitsuDir) {
					return "UNDEFINED"
				}
				return datamitsuDir.String()
			})
			contentFunc := vm.Get("contentFunc")

			installer := NewInstaller(tmpDir, cwdDir, []string{}, nil, config.MapOfManagedConfigs{}, vm, nil)
			cfg := config.ManagedConfig{
				ProjectTypes:      nil,
				Tools:             nil,
				Scope:             "",
				OtherFileNameList: nil,
				DeleteOnly:        false,
				LinkTarget:        "",
				ExpectChainHash:   "",
				Ejectable:         false,
				Placement:         "",
				Render:            nil,
				Content:           contentFunc,
			}

			content, skip, err := installer.generateContent(context.Background(), cfg, "", nil, nil, nil)
			if err != nil {
				t.Fatalf("generateContent() error = %v", err)
			}
			if skip {
				t.Fatal("generateContent() unexpectedly signaled skip")
			}

			if content != tt.expectedDir {
				t.Errorf("datamitsuDir = %q, want %q", content, tt.expectedDir)
			}
		})
	}
}

func TestNewInstallerWithLayerMap(t *testing.T) {
	rootPath := "/tmp/root"
	cwdPath := "/tmp/root/project"
	projectTypes := []string{"node"}
	configs := config.MapOfManagedConfigs{}
	vm := goja.New()

	layerMap := &config.ManagedConfigLayerMap{}

	installer := NewInstaller(rootPath, cwdPath, projectTypes, nil, configs, vm, layerMap)

	if installer == nil {
		t.Fatal("NewInstaller() returned nil")
	}
	if installer.layerMap != layerMap {
		t.Error("layerMap not stored in installer")
	}
}

func TestInstallConfigPreservesFileCreatedAfterLayerEvaluation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.yml")
	if err := os.WriteFile(path, []byte("new local content"), 0o600); err != nil {
		t.Fatal(err)
	}
	cached := "rendered before the file appeared"
	layers := config.ManagedConfigLayerMap{
		"main.yml": {Layers: []config.ManagedConfigLayerEntry{{LayerName: "default", GeneratedContent: &cached}}, FileName: "main.yml", OriginalContent: nil, FinalConfig: config.ManagedConfig{ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil}, PristineContent: nil, RenderFailed: false, SourceLayers: nil},
	}
	i := NewInstaller(dir, dir, nil, nil, nil, goja.New(), &layers)
	result := i.installConfig(context.Background(), "main.yml", config.ManagedConfig{Scope: config.ScopeGitRoot, ProjectTypes: nil, Tools: nil, OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil}, false)
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "new local content" || result.Error == nil {
		t.Fatalf("expected conflict and preserved file; got %q, read error %v, install error %v", got, err, result.Error)
	}
}

func TestInstallConfigPreservesAlternateWhenMainIsSkipped(t *testing.T) {
	dir := t.TempDir()
	alt := filepath.Join(dir, "alternate.yml")
	if err := os.WriteFile(alt, []byte("keep this config"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("alternate.yml", filepath.Join(dir, "main.yml")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	i := NewInstaller(dir, dir, nil, nil, nil, goja.New(), nil)
	cfg := config.ManagedConfig{OtherFileNameList: []string{"alternate.yml"}, ProjectTypes: nil, Tools: nil, Scope: "", DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil}
	for _, dryRun := range []bool{true, false} {
		result := i.installConfig(context.Background(), "main.yml", cfg, dryRun)
		got, err := os.ReadFile(alt)
		if result.Error != nil || result.Action != "skipped" || len(result.DeletedFiles) != 0 || err != nil || string(got) != "keep this config" {
			t.Fatalf("dry run %v: expected untouched alternate; got result %+v, content %q, read error %v", dryRun, result, got, err)
		}
	}
}

func TestInstallConfigPreservesMainThroughAlternateAlias(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.yml")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".", filepath.Join(dir, "alias")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	vm := goja.New()
	render, err := vm.RunString(`() => "new"`)
	if err != nil {
		t.Fatal(err)
	}
	i := NewInstaller(dir, dir, nil, nil, nil, vm, nil)
	cfg := config.ManagedConfig{Content: render, OtherFileNameList: []string{"alias/main.yml"}, ProjectTypes: nil, Tools: nil, Scope: "", DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil}
	result := i.installConfig(context.Background(), "main.yml", cfg, false)
	got, err := os.ReadFile(path)
	if result.Error != nil || len(result.DeletedFiles) != 0 || err != nil || string(got) != "new" {
		t.Fatalf("expected published main file; got %q, read error %v, result %+v", got, err, result)
	}
}

func TestInstallConfigPreservesAlternateChangedDuringRender(t *testing.T) {
	for _, exists := range []bool{false, true} {
		t.Run(fmt.Sprintf("exists=%t", exists), func(t *testing.T) {
			dir := t.TempDir()
			alt := filepath.Join(dir, "alternate.yml")
			mainPath := filepath.Join(dir, "main.yml")
			pristine := "pristine"
			if exists {
				if err := os.WriteFile(mainPath, []byte("original main"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(alt, []byte(pristine), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			vm := goja.New()
			render := vm.ToValue(func() string {
				if err := os.WriteFile(alt, []byte("local edit"), 0o600); err != nil {
					t.Fatal(err)
				}
				return pristine
			})
			layers := config.ManagedConfigLayerMap{"main.yml": {PristineContent: &pristine, FileName: "main.yml", OriginalContent: nil, Layers: nil, FinalConfig: config.ManagedConfig{ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil}, RenderFailed: false, SourceLayers: nil}}
			i := NewInstaller(dir, dir, nil, nil, nil, vm, &layers)
			cfg := config.ManagedConfig{Ejectable: true, Content: render, OtherFileNameList: []string{"alternate.yml"}, ProjectTypes: nil, Tools: nil, Scope: "", DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Placement: "", Render: nil}
			result := i.installConfig(context.Background(), "main.yml", cfg, false)
			got, err := os.ReadFile(alt)
			if result.Error == nil || len(result.DeletedFiles) != 0 || err != nil || string(got) != "local edit" {
				t.Fatalf("expected conflict and preserved alternate; got %q, read error %v, result %+v", got, err, result)
			}
			main, err := os.ReadFile(mainPath)
			if exists && (err != nil || string(main) != "original main") {
				t.Fatalf("main changed on conflict: %q, read error %v", main, err)
			}
			if !exists && !os.IsNotExist(err) {
				t.Fatalf("main should not be created on conflict: %q, read error %v", main, err)
			}
		})
	}
}

func TestInstallConfigRejectsLateHardLinkBeforePublication(t *testing.T) {
	dir := t.TempDir()
	mainPath, alt := filepath.Join(dir, "main.yml"), filepath.Join(dir, "alt.yml")
	if err := os.WriteFile(mainPath, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	vm := goja.New()
	render := vm.ToValue(func() string {
		if err := os.Link(mainPath, alt); err != nil {
			t.Fatal(err)
		}
		return "replacement"
	})
	pristine := "original"
	layers := config.ManagedConfigLayerMap{"main.yml": {PristineContent: &pristine, FileName: "main.yml", OriginalContent: nil, Layers: nil, FinalConfig: config.ManagedConfig{ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil}, RenderFailed: false, SourceLayers: nil}}
	i := NewInstaller(dir, dir, nil, nil, nil, vm, &layers)
	cfg := config.ManagedConfig{Scope: config.ScopeGitRoot, Ejectable: true, Content: render, OtherFileNameList: []string{"alt.yml"}, ProjectTypes: nil, Tools: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Placement: "", Render: nil}
	result := i.installConfig(context.Background(), "main.yml", cfg, false)
	if result.Error == nil || len(result.DeletedFiles) != 0 {
		t.Fatalf("expected alternate conflict, got %+v", result)
	}
	for _, path := range []string{mainPath, alt} {
		if got, err := os.ReadFile(path); err != nil || string(got) != "original" {
			t.Fatalf("expected unchanged %s, got %q, %v", path, got, err)
		}
	}
}

func TestInstallConfigRejectsAlternateDirectoryBeforePublication(t *testing.T) {
	dir := t.TempDir()
	alt := filepath.Join(dir, "alt.yml")
	if err := os.Mkdir(alt, 0o700); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(alt, "keep")
	if err := os.WriteFile(child, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	vm := goja.New()
	i := NewInstaller(dir, dir, nil, nil, nil, vm, nil)
	cfg := config.ManagedConfig{Content: vm.ToValue(func() string { return "new" }), OtherFileNameList: []string{"alt.yml"}, ProjectTypes: nil, Tools: nil, Scope: "", DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil}
	for _, dryRun := range []bool{false, true} {
		result := i.installConfig(context.Background(), "main.yml", cfg, dryRun)
		if result.Error == nil || len(result.DeletedFiles) != 0 {
			t.Fatalf("dry run %v: expected directory conflict, got %+v", dryRun, result)
		}
		if _, err := os.Lstat(filepath.Join(dir, "main.yml")); !os.IsNotExist(err) {
			t.Fatalf("dry run %v: unexpected main file: %v", dryRun, err)
		}
		if got, err := os.ReadFile(child); err != nil || string(got) != "keep" {
			t.Fatalf("expected unchanged alternate, got %q, %v", got, err)
		}
	}
	if err := os.Remove(child); err != nil {
		t.Fatal(err)
	}
	result := i.installConfig(context.Background(), "main.yml", cfg, false)
	if result.Error == nil || len(result.DeletedFiles) != 0 {
		t.Fatalf("expected empty directory conflict, got %+v", result)
	}
	if info, err := os.Lstat(alt); err != nil || !info.IsDir() {
		t.Fatalf("expected unchanged directory: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "main.yml")); !os.IsNotExist(err) {
		t.Fatalf("unexpected main file: %v", err)
	}
}

func TestInstallConfigPreviewsApprovedHardLinkRemoval(t *testing.T) {
	dir := t.TempDir()
	mainPath, alt := filepath.Join(dir, "main.yml"), filepath.Join(dir, "alt.yml")
	pristine := "original"
	if err := os.WriteFile(mainPath, []byte(pristine), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(mainPath, alt); err != nil {
		t.Fatal(err)
	}
	vm := goja.New()
	layers := config.ManagedConfigLayerMap{"main.yml": {PristineContent: &pristine, FileName: "main.yml", OriginalContent: nil, Layers: nil, FinalConfig: config.ManagedConfig{ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil}, RenderFailed: false, SourceLayers: nil}}
	i := NewInstaller(dir, dir, nil, nil, nil, vm, &layers)
	cfg := config.ManagedConfig{Scope: config.ScopeGitRoot, Ejectable: true, Content: vm.ToValue(func() string { return "replacement" }), OtherFileNameList: []string{"alt.yml"}, ProjectTypes: nil, Tools: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Placement: "", Render: nil}
	for _, dryRun := range []bool{true, false} {
		result := i.installConfig(context.Background(), "main.yml", cfg, dryRun)
		if result.Error != nil || len(result.DeletedFiles) != 1 || result.DeletedFiles[0] != alt {
			t.Fatalf("dry run %v: expected alternate removal, got %+v", dryRun, result)
		}
		_, err := os.Lstat(alt)
		if (dryRun && err != nil) || (!dryRun && !os.IsNotExist(err)) {
			t.Fatalf("dry run %v: unexpected alternate state: %v", dryRun, err)
		}
	}
}

func TestInstallConfigRejectsAbsentAlternateAncestor(t *testing.T) {
	dir := t.TempDir()
	vm := goja.New()
	i := NewInstaller(dir, dir, nil, nil, nil, vm, nil)
	cfg := config.ManagedConfig{Content: vm.ToValue(func() string { return "new" }), OtherFileNameList: []string{"nested"}, ProjectTypes: nil, Tools: nil, Scope: "", DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil}
	for _, dryRun := range []bool{true, false} {
		result := i.installConfig(context.Background(), "nested/main.yml", cfg, dryRun)
		if result.Error == nil || len(result.DeletedFiles) != 0 {
			t.Fatalf("dry run %v: expected overlapping path conflict, got %+v", dryRun, result)
		}
		if _, err := os.Lstat(filepath.Join(dir, "nested")); !os.IsNotExist(err) {
			t.Fatalf("dry run %v: unexpected parent state: %v", dryRun, err)
		}
	}
}

func TestInstallConfigRejectsAmbiguousAlternateParents(t *testing.T) {
	for _, tc := range []struct {
		name string
		main string
		alt  string
	}{
		{"case-folded missing ancestor", "nested/main.yml", "Nested"},
		{"aliased missing ancestor", "real/nested/main.yml", "alias/nested"},
		{"required symlink", "alias/main.yml", "./alias"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "real"), 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.name != "case-folded missing ancestor" {
				if err := os.Symlink("real", filepath.Join(dir, "alias")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			}
			vm := goja.New()
			i := NewInstaller(dir, dir, nil, nil, nil, vm, nil)
			cfg := config.ManagedConfig{Content: vm.ToValue(func() string { return "new" }), OtherFileNameList: []string{tc.alt}, ProjectTypes: nil, Tools: nil, Scope: "", DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil}
			for _, dryRun := range []bool{true, false} {
				result := i.installConfig(context.Background(), tc.main, cfg, dryRun)
				if result.Error == nil || len(result.DeletedFiles) != 0 {
					t.Fatalf("dry run %v: expected path conflict, got %+v", dryRun, result)
				}
				if _, err := os.Lstat(filepath.Join(dir, tc.main)); !os.IsNotExist(err) {
					t.Fatalf("dry run %v: unexpected main file: %v", dryRun, err)
				}
			}
			for _, parent := range []string{"nested", "real/nested", "real/main.yml"} {
				if _, err := os.Lstat(filepath.Join(dir, parent)); !os.IsNotExist(err) {
					t.Fatalf("unexpected published path %s: %v", parent, err)
				}
			}
			if tc.name != "case-folded missing ancestor" {
				if target, err := os.Readlink(filepath.Join(dir, "alias")); err != nil || target != "real" {
					t.Fatalf("symlink changed: %q, %v", target, err)
				}
			}
		})
	}
}

func TestInstallConfigRejectsAmbiguousHardLinkSpelling(t *testing.T) {
	dir := t.TempDir()
	mainPath, alt := filepath.Join(dir, "Main.yml"), filepath.Join(dir, "Alt.yml")
	if err := os.WriteFile(mainPath, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(mainPath, alt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "main.yml")); os.IsNotExist(err) {
		t.Skip("requires a case-insensitive filesystem")
	} else if err != nil {
		t.Fatal(err)
	}
	vm := goja.New()
	i := NewInstaller(dir, dir, nil, nil, nil, vm, nil)
	cfg := config.ManagedConfig{Content: vm.ToValue(func() string { return "replacement" }), OtherFileNameList: []string{"alt.yml"}, ProjectTypes: nil, Tools: nil, Scope: "", DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil}
	for _, dryRun := range []bool{true, false} {
		result := i.installConfig(context.Background(), "main.yml", cfg, dryRun)
		if result.Error == nil || len(result.DeletedFiles) != 0 {
			t.Fatalf("dry run %v: expected ambiguous hard-link conflict, got %+v", dryRun, result)
		}
		for _, path := range []string{mainPath, alt} {
			if got, err := os.ReadFile(path); err != nil || string(got) != "original" {
				t.Fatalf("dry run %v: expected unchanged %s, got %q, %v", dryRun, path, got, err)
			}
		}
	}
}

func TestInstallConfigUsesLayerHistoryWhenPresent(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	// Set up a content function that should NOT be called when layer history is used
	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "should not be called"
	})
	contentFunc := vm.Get("contentFunc")

	layerContent := "content from layer history"
	layerMap := config.ManagedConfigLayerMap{
		"test.yml": &config.ManagedConfigLayerHistory{
			OriginalContent: nil,
			PristineContent: nil,
			RenderFailed:    false,
			SourceLayers:    nil,
			FileName:        "test.yml",
			Layers: []config.ManagedConfigLayerEntry{
				{
					LayerName:        "default",
					GeneratedContent: &layerContent,
				},
			},
			FinalConfig: config.ManagedConfig{
				ProjectTypes:      nil,
				Tools:             nil,
				Scope:             "",
				OtherFileNameList: nil,
				DeleteOnly:        false,
				LinkTarget:        "",
				ExpectChainHash:   "",
				Ejectable:         false,
				Placement:         "",
				Render:            nil,
				Content:           contentFunc,
			},
		},
	}

	configs := config.MapOfManagedConfigs{
		"test.yml": {ProjectTypes: nil, Tools: nil, OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: contentFunc, Scope: config.ScopeGitRoot},
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, configs, vm, &layerMap)

	ctx := context.Background()
	result := installer.installConfig(ctx, "test.yml", configs["test.yml"], false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	if result.Action != "created" {
		t.Errorf("Action = %q, want %q", result.Action, "created")
	}

	filePath := filepath.Join(tmpDir, "test.yml")
	content, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}

	if string(content) != layerContent {
		t.Errorf("content = %q, want %q", string(content), layerContent)
	}
}

func TestInstallConfigProjectScopedSkipsLayerHistory(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	// Content function that WILL be called because project-scoped entries don't use layer history
	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "generated per-project"
	})
	contentFunc := vm.Get("contentFunc")

	layerContent := "content from layer history"
	layerMap := config.ManagedConfigLayerMap{
		"tsconfig.json": &config.ManagedConfigLayerHistory{
			OriginalContent: nil,
			PristineContent: nil,
			RenderFailed:    false,
			SourceLayers:    nil,
			FileName:        "tsconfig.json",
			Layers: []config.ManagedConfigLayerEntry{
				{
					LayerName:        "default",
					GeneratedContent: &layerContent,
				},
			},
			FinalConfig: config.ManagedConfig{
				ProjectTypes:      nil,
				Tools:             nil,
				Scope:             "",
				OtherFileNameList: nil,
				DeleteOnly:        false,
				LinkTarget:        "",
				ExpectChainHash:   "",
				Ejectable:         false,
				Placement:         "",
				Render:            nil,
				Content:           contentFunc,
			},
		},
	}

	configs := config.MapOfManagedConfigs{
		"tsconfig.json": {ProjectTypes: nil, Tools: nil, OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: contentFunc, Scope: config.ScopeProject},
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, configs, vm, &layerMap)

	ctx := context.Background()
	result := installer.installConfig(ctx, "tsconfig.json", configs["tsconfig.json"], false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	filePath := filepath.Join(tmpDir, "tsconfig.json")
	content, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}

	// Should use generateContent(), not layer history
	if string(content) != "generated per-project" {
		t.Errorf("content = %q, want %q (project-scoped should not use layer history)", string(content), "generated per-project")
	}
}

func TestInstallConfigFallsToDiskWhenNoLayerHistory(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "generated by content function"
	})
	contentFunc := vm.Get("contentFunc")

	// layerMap exists but has no entry for "other.yml"
	layerMap := config.ManagedConfigLayerMap{
		"test.yml": &config.ManagedConfigLayerHistory{
			OriginalContent: nil,
			FinalConfig:     config.ManagedConfig{ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil},
			PristineContent: nil,
			RenderFailed:    false,
			SourceLayers:    nil,
			FileName:        "test.yml",
			Layers:          []config.ManagedConfigLayerEntry{},
		},
	}

	configs := config.MapOfManagedConfigs{
		"other.yml": {ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: contentFunc},
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, configs, vm, &layerMap)

	ctx := context.Background()
	result := installer.installConfig(ctx, "other.yml", configs["other.yml"], false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	filePath := filepath.Join(tmpDir, "other.yml")
	content, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}

	if string(content) != "generated by content function" {
		t.Errorf("content = %q, want %q", string(content), "generated by content function")
	}
}

func TestInstallConfigUsesGetLastGeneratedContent(t *testing.T) {
	tmpDir := t.TempDir()
	vm := goja.New()

	_ = vm.Set("contentFunc", func(ctx goja.Value) string {
		return "should not be called"
	})
	contentFunc := vm.Get("contentFunc")

	firstContent := "first layer"
	secondContent := "second layer override"
	layerMap := config.ManagedConfigLayerMap{
		"test.yml": &config.ManagedConfigLayerHistory{
			OriginalContent: nil,
			PristineContent: nil,
			RenderFailed:    false,
			SourceLayers:    nil,
			FileName:        "test.yml",
			Layers: []config.ManagedConfigLayerEntry{
				{
					LayerName:        "default",
					GeneratedContent: &firstContent,
				},
				{
					LayerName:        "auto",
					GeneratedContent: &secondContent,
				},
			},
			FinalConfig: config.ManagedConfig{
				ProjectTypes:      nil,
				Tools:             nil,
				Scope:             "",
				OtherFileNameList: nil,
				DeleteOnly:        false,
				LinkTarget:        "",
				ExpectChainHash:   "",
				Ejectable:         false,
				Placement:         "",
				Render:            nil,
				Content:           contentFunc,
			},
		},
	}

	configs := config.MapOfManagedConfigs{
		"test.yml": {ProjectTypes: nil, Tools: nil, OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: contentFunc, Scope: config.ScopeGitRoot},
	}

	installer := NewInstaller(tmpDir, tmpDir, []string{}, nil, configs, vm, &layerMap)

	ctx := context.Background()
	result := installer.installConfig(ctx, "test.yml", configs["test.yml"], false)

	if result.Error != nil {
		t.Fatalf("installConfig() error = %v", result.Error)
	}

	filePath := filepath.Join(tmpDir, "test.yml")
	content, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}

	if string(content) != secondContent {
		t.Errorf("content = %q, want %q (should use last layer's content)", string(content), secondContent)
	}
}
