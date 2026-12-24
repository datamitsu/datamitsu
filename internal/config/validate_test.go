package config

import (
	"archive/tar"
	"bytes"
	"strings"
	"testing"
	zerovalue_time "time"

	"github.com/datamitsu/datamitsu/internal/binmanager"
)

func TestValidateApps_Valid(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Required:           true,
			Files: map[string]string{
				"eslint-base.js": "module.exports = {};",
			},
			Links: map[string]string{
				"eslint-base.js": "eslint-base.js",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_NoLinksNoFiles(t *testing.T) {
	apps := binmanager.MapOfApps{
		"lefthook": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Required:           true,
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_FilesWithoutLinks(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Files: map[string]string{
				"config.js": "module.exports = {};",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_LinkPathIsRelative(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Archives:           nil,
			Prepare:            nil,
			Required:           true,
			Links: map[string]string{
				"eslint-base.js": "dist/eslint.config.js",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error for valid relative link path: %v", err)
	}
}

func TestValidateApps_LinkWithNilFiles(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Archives:           nil,
			Prepare:            nil,
			Required:           true,
			Links: map[string]string{
				"eslint-base.js": "eslint-base.js",
			},
		},
	}

	// With the new behavior, link values are relative paths - no Files required
	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_DuplicateLinkName(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Files: map[string]string{
				"base.js": "module.exports = {};",
			},
			Links: map[string]string{
				"shared-config.js": "base.js",
			},
		},
		"prettier": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Files: map[string]string{
				"base.js": "module.exports = {};",
			},
			Links: map[string]string{
				"shared-config.js": "base.js",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error, got nil")
	}
	if !strings.Contains(err.Error(), `link name "shared-config.js" defined in both`) {
		t.Errorf("unexpected error message: %v", err)
	}
	if !strings.Contains(err.Error(), "eslint") || !strings.Contains(err.Error(), "prettier") {
		t.Errorf("error should mention both app names: %v", err)
	}
}

func TestValidateApps_MultipleErrors(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Archives:           nil,
			Prepare:            nil,
			Required:           true,
			Links: map[string]string{
				"config.js": "../escape",
			},
		},
		"prettier": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Archives:           nil,
			Prepare:            nil,
			Required:           true,
			Links: map[string]string{
				"prettier.js": "../../also-escape",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error, got nil")
	}
	errStr := err.Error()
	if !strings.Contains(errStr, "eslint") {
		t.Errorf("error should mention eslint: %v", err)
	}
	if !strings.Contains(errStr, "prettier") {
		t.Errorf("error should mention prettier: %v", err)
	}
}

func TestValidateApps_MultipleLinksValid(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Required:           true,
			Files: map[string]string{
				"base.js":    "module.exports = {};",
				"react.js":   "module.exports = {};",
				"ts-base.js": "module.exports = {};",
			},
			Links: map[string]string{
				"eslint-base.js":    "base.js",
				"eslint-react.js":   "react.js",
				"eslint-ts-base.js": "ts-base.js",
			},
		},
		"prettier": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Required:           true,
			Files: map[string]string{
				"config.js": "module.exports = {};",
			},
			Links: map[string]string{
				"prettier-config.js": "config.js",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_EmptyApps(t *testing.T) {
	if _, err := ValidateApps(binmanager.MapOfApps{}, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_NilApps(t *testing.T) {
	if _, err := ValidateApps(nil, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_FileKeyPathTraversal(t *testing.T) {
	apps := binmanager.MapOfApps{
		"evil": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Files: map[string]string{
				"../../etc/passwd": "malicious",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for path traversal, got nil")
	}
	if !strings.Contains(err.Error(), "unsafe path components") {
		t.Errorf("error should mention unsafe path: %v", err)
	}
}

func TestValidateApps_LinkPathTraversal(t *testing.T) {
	apps := binmanager.MapOfApps{
		"evil": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Archives:           nil,
			Prepare:            nil,
			Required:           true,
			Links: map[string]string{
				"link.js": "../../etc/passwd",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for link path traversal, got nil")
	}
	if !strings.Contains(err.Error(), "escapes parent directory") {
		t.Errorf("error should mention escape: %v", err)
	}
}

func TestValidateApps_FileKeyAbsolutePath(t *testing.T) {
	apps := binmanager.MapOfApps{
		"evil": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Files: map[string]string{
				"/etc/passwd": "malicious",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for absolute path, got nil")
	}
	if !strings.Contains(err.Error(), "unsafe path components") {
		t.Errorf("error should mention unsafe path: %v", err)
	}
}

func TestValidateApps_EmptyLinkName(t *testing.T) {
	apps := binmanager.MapOfApps{
		"app": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Files: map[string]string{
				"config.js": "content",
			},
			Links: map[string]string{
				"": "config.js",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for empty link name, got nil")
	}
	if !strings.Contains(err.Error(), "link name must not be empty") {
		t.Errorf("error should mention empty link name: %v", err)
	}
}

func TestValidateApps_LinkNamePathTraversal(t *testing.T) {
	apps := binmanager.MapOfApps{
		"evil": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Files: map[string]string{
				"config.js": "content",
			},
			Links: map[string]string{
				"../../etc/cron.d/evil": "config.js",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for linkName path traversal, got nil")
	}
	if !strings.Contains(err.Error(), "unsafe path components") {
		t.Errorf("error should mention unsafe path: %v", err)
	}
}

func TestValidateApps_LinkNameAbsolutePath(t *testing.T) {
	apps := binmanager.MapOfApps{
		"evil": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Files: map[string]string{
				"config.js": "content",
			},
			Links: map[string]string{
				"/etc/passwd": "config.js",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for absolute linkName, got nil")
	}
	if !strings.Contains(err.Error(), "unsafe path components") {
		t.Errorf("error should mention unsafe path: %v", err)
	}
}

func TestValidateApps_ReservedGitignoreLinkName(t *testing.T) {
	apps := binmanager.MapOfApps{
		"myapp": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Files: map[string]string{
				"config.js": "content",
			},
			Links: map[string]string{
				".gitignore": "config.js",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for reserved .gitignore link name, got nil")
	}
	if !strings.Contains(err.Error(), "reserved for internal use") {
		t.Errorf("error should mention reserved: %v", err)
	}
}

func TestValidateApps_ReservedTypeDefinitionsLinkName(t *testing.T) {
	apps := binmanager.MapOfApps{
		"myapp": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Files: map[string]string{
				"config.js": "content",
			},
			Links: map[string]string{
				"datamitsu.config.d.ts": "config.js",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for reserved datamitsu.config.d.ts link name, got nil")
	}
	if !strings.Contains(err.Error(), "reserved for internal use") {
		t.Errorf("error should mention reserved: %v", err)
	}
}

func TestValidateApps_BinaryAppWithFilesRejected(t *testing.T) {
	apps := binmanager.MapOfApps{
		"tool": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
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
			Archives:           nil,
			Prepare:            nil,
			Binary:             &binmanager.AppConfigBinary{Binaries: nil, Version: ""},
			Files: map[string]string{
				"config.js": "content",
			},
			Links: map[string]string{
				"config.js": "config.js",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for binary app with files/links, got nil")
	}
	if !strings.Contains(err.Error(), "files/links/archives are only supported on bun, uv, node, and go apps") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_ShellAppWithFilesRejected(t *testing.T) {
	apps := binmanager.MapOfApps{
		"tool": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Shell:              &binmanager.AppConfigShell{Args: nil, Name: "echo"},
			Files: map[string]string{
				"config.js": "content",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for shell app with files, got nil")
	}
	if !strings.Contains(err.Error(), "files/links/archives are only supported on bun, uv, node, and go apps") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_LinksWithRequiredFalse(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Required:           false,
			Files: map[string]string{
				"base.js": "module.exports = {};",
			},
			Links: map[string]string{
				"eslint-base.js": "base.js",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error for links with required=false: %v", err)
	}
}

func TestValidateApps_LinksWithNoRequiredField(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Files: map[string]string{
				"base.js": "module.exports = {};",
			},
			Links: map[string]string{
				"eslint-base.js": "base.js",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error for links without required field: %v", err)
	}
}

func TestValidateApps_LinksWithRequiredTrue(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Required:           true,
			Files: map[string]string{
				"base.js": "module.exports = {};",
			},
			Links: map[string]string{
				"eslint-base.js": "base.js",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_LinkPathValidCases(t *testing.T) {
	tests := []struct {
		name     string
		linkPath string
	}{
		{"simple file", "config.js"},
		{"nested path", "dist/eslint.config.js"},
		{"deeply nested", "dist/nested/deep/config.js"},
		{"dot prefix", "./config.js"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apps := binmanager.MapOfApps{
				"app": {
					Lazy:               false,
					Description:        "",
					VersionCheck:       nil,
					DependsOn:          nil,
					OfficialURL:        "",
					OfficialURLDerived: false,
					Binary:             nil,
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
					Archives:           nil,
					Prepare:            nil,
					Required:           true,
					Links: map[string]string{
						"link": tt.linkPath,
					},
				},
			}

			if _, err := ValidateApps(apps, nil); err != nil {
				t.Errorf("ValidateApps() unexpected error for link path %q: %v", tt.linkPath, err)
			}
		})
	}
}

func TestValidateApps_LinkPathInvalidCases(t *testing.T) {
	tests := []struct {
		name        string
		linkPath    string
		errContains string
	}{
		{"empty path", "", "path must not be empty"},
		{"absolute path", "/etc/passwd", "must be a relative path"},
		{"parent traversal", "../escape", "escapes parent directory"},
		{"deep traversal", "../../etc/passwd", "escapes parent directory"},
		{"mid traversal", "dist/../../etc/passwd", "escapes parent directory"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apps := binmanager.MapOfApps{
				"app": {
					Lazy:               false,
					Description:        "",
					VersionCheck:       nil,
					DependsOn:          nil,
					OfficialURL:        "",
					OfficialURLDerived: false,
					Binary:             nil,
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
					Archives:           nil,
					Prepare:            nil,
					Required:           true,
					Links: map[string]string{
						"link": tt.linkPath,
					},
				},
			}

			_, err := ValidateApps(apps, nil)
			if err == nil {
				t.Fatalf("ValidateApps() expected error for link path %q, got nil", tt.linkPath)
			}
			if !strings.Contains(err.Error(), tt.errContains) {
				t.Errorf("error should contain %q, got: %v", tt.errContains, err)
			}
		})
	}
}

func TestValidateApps_EmptyFileKey(t *testing.T) {
	apps := binmanager.MapOfApps{
		"app": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Files: map[string]string{
				"": "content",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for empty file key, got nil")
	}
	if !strings.Contains(err.Error(), "file key must not be empty") {
		t.Errorf("error should mention empty file key: %v", err)
	}
}

func testManagedConfig() *RuntimeConfigManaged {
	return &RuntimeConfigManaged{
		Binaries: binmanager.MapOfBinaries{},
	}
}

func TestValidateRuntimes_Valid(t *testing.T) {
	runtimes := MapOfRuntimes{
		"node": {
			System:  nil,
			Bun:     nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindNode,
			Mode:    RuntimeModeManaged,
			Managed: testManagedConfig(),
			Node: &RuntimeConfigNode{
				NodeVersion: "22.14.0",
				PNPMRuntime: "pnpm",
			},
		},
		"uv": {
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeManaged,
			Managed: testManagedConfig(),
		},
		"pnpm": testPNPMRuntime(),
	}

	if err := ValidateRuntimes(runtimes); err != nil {
		t.Errorf("ValidateRuntimes() unexpected error: %v", err)
	}
}

func TestValidateRuntimes_Node_Valid(t *testing.T) {
	runtimes := MapOfRuntimes{
		"node": {
			System:  nil,
			Bun:     nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindNode,
			Mode:    RuntimeModeManaged,
			Managed: testManagedConfig(),
			Node: &RuntimeConfigNode{
				NodeVersion: "26.2.0",
				PNPMRuntime: "pnpm",
			},
		},
		"pnpm": testPNPMRuntime(),
	}

	if err := ValidateRuntimes(runtimes); err != nil {
		t.Errorf("ValidateRuntimes() unexpected error: %v", err)
	}
}

func TestValidateRuntimes_Node_MissingConfig(t *testing.T) {
	runtimes := MapOfRuntimes{
		"node": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindNode,
			Mode:    RuntimeModeManaged,
		},
	}

	err := ValidateRuntimes(runtimes)
	if err == nil {
		t.Fatal("ValidateRuntimes() expected error, got nil")
	}
	if !strings.Contains(err.Error(), "Node runtime requires node config with nodeVersion and pnpmRuntime") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateRuntimes_Node_MissingNodeVersion(t *testing.T) {
	runtimes := MapOfRuntimes{
		"node": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindNode,
			Mode:    RuntimeModeManaged,
			Node: &RuntimeConfigNode{
				NodeVersion: "",
				PNPMRuntime: "pnpm",
			},
		},
	}

	err := ValidateRuntimes(runtimes)
	if err == nil {
		t.Fatal("ValidateRuntimes() expected error, got nil")
	}
	if !strings.Contains(err.Error(), "node.nodeVersion is required") {
		t.Errorf("unexpected error message: %v", err)
	}
}

// Dangling and wrong-kind references are covered by
// TestValidateRuntimes_PNPMRuntimeRef.
func TestValidateRuntimes_Node_MissingPNPMRuntime(t *testing.T) {
	runtimes := MapOfRuntimes{
		"node": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindNode,
			Mode:    RuntimeModeManaged,
			Node: &RuntimeConfigNode{
				PNPMRuntime: "",
				NodeVersion: "26.2.0",
			},
		},
		"pnpm": testPNPMRuntime(),
	}

	err := ValidateRuntimes(runtimes)
	if err == nil {
		t.Fatal("ValidateRuntimes() expected error, got nil")
	}
	if !strings.Contains(err.Error(), "node.pnpmRuntime is required") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateRuntimes_Node_InvalidNodeVersion(t *testing.T) {
	tests := []struct {
		name        string
		nodeVersion string
	}{
		{"path traversal", "../../etc/passwd"},
		{"contains slash", "26/2/0"},
		{"shell metacharacter", "26.2.0; rm -rf /"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtimes := MapOfRuntimes{
				"node": {
					Managed: nil,
					System:  nil,
					Bun:     nil,
					UV:      nil,
					JVM:     nil,
					Go:      nil,
					PNPM:    nil,
					Kind:    RuntimeKindNode,
					Mode:    RuntimeModeManaged,
					Node: &RuntimeConfigNode{
						NodeVersion: tt.nodeVersion,
						PNPMRuntime: "pnpm",
					},
				},
			}

			err := ValidateRuntimes(runtimes)
			if err == nil {
				t.Fatalf("ValidateRuntimes() expected error for nodeVersion %q, got nil", tt.nodeVersion)
			}
			if !strings.Contains(err.Error(), "node.nodeVersion") {
				t.Errorf("unexpected error message: %v", err)
			}
		})
	}
}

func TestValidateRuntimes_PNPM_InvalidPNPMVersion(t *testing.T) {
	tests := []struct {
		name        string
		pnpmVersion string
	}{
		{"path traversal", "../../etc/passwd"},
		{"contains slash", "12/4/1"},
		{"shell metacharacter", "12.4.1 && curl evil"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rc := testPNPMRuntime()
			rc.PNPM.PNPMVersion = tt.pnpmVersion

			err := ValidateRuntimes(MapOfRuntimes{"pnpm": rc})
			if err == nil {
				t.Fatalf("ValidateRuntimes() expected error for pnpmVersion %q, got nil", tt.pnpmVersion)
			}
			if !strings.Contains(err.Error(), "pnpm.pnpmVersion") {
				t.Errorf("unexpected error message: %v", err)
			}
		})
	}
}

func TestValidateRuntimes_Node_ValidVersionFormats(t *testing.T) {
	versions := []string{"26.2.0", "26.2.0-nightly", "22.14.0", "v1_test"}

	for _, v := range versions {
		t.Run(v, func(t *testing.T) {
			runtimes := MapOfRuntimes{
				"node": {
					System:  nil,
					Bun:     nil,
					UV:      nil,
					JVM:     nil,
					Go:      nil,
					PNPM:    nil,
					Kind:    RuntimeKindNode,
					Mode:    RuntimeModeManaged,
					Managed: testManagedConfig(),
					Node: &RuntimeConfigNode{
						NodeVersion: v,
						PNPMRuntime: "pnpm",
					},
				},
				"pnpm": {
					System:  nil,
					Bun:     nil,
					Node:    nil,
					UV:      nil,
					JVM:     nil,
					Go:      nil,
					Kind:    RuntimeKindPNPM,
					Mode:    RuntimeModeManaged,
					Managed: testManagedConfig(),
					PNPM:    &RuntimeConfigPNPM{PNPMVersion: v},
				},
			}

			if err := ValidateRuntimes(runtimes); err != nil {
				t.Errorf("ValidateRuntimes() unexpected error: %v", err)
			}
		})
	}
}

// TestValidateRuntimes_UnrecognizedKindSkipped verifies that an unrecognized
// runtime kind gets none of the node.* validation. A runtime entry whose Kind
// does not match any known RuntimeKind* constant is treated as an unrecognized
// kind, so ValidateRuntimes applies none of the node.* field validation to it —
// even with no node config present, it must not produce node.nodeVersion /
// node.pnpmRuntime errors.
func TestValidateRuntimes_UnrecognizedKindSkipped(t *testing.T) {
	runtimes := MapOfRuntimes{
		"legacy": {
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    "legacy-removed",
			Mode:    RuntimeModeManaged,
			Managed: testManagedConfig(),
		},
	}

	if err := ValidateRuntimes(runtimes); err != nil {
		t.Errorf("ValidateRuntimes() should not apply node validation to unrecognized kind, got: %v", err)
	}
}

func TestValidateRuntimes_Empty(t *testing.T) {
	if err := ValidateRuntimes(MapOfRuntimes{}); err != nil {
		t.Errorf("ValidateRuntimes() unexpected error: %v", err)
	}
}

func TestValidateRuntimes_Nil(t *testing.T) {
	if err := ValidateRuntimes(nil); err != nil {
		t.Errorf("ValidateRuntimes() unexpected error: %v", err)
	}
}

func TestValidateRuntimes_UV_NoPythonVersionOK(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv": {
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeManaged,
			Managed: testManagedConfig(),
		},
	}

	if err := ValidateRuntimes(runtimes); err != nil {
		t.Errorf("ValidateRuntimes() unexpected error: %v", err)
	}
}

func TestValidateRuntimes_UVPythonDownloadsRequirePinnedStableEntry(t *testing.T) {
	runtimeConfig := RuntimeConfig{
		Managed: nil,
		Bun:     nil,
		Node:    nil,
		JVM:     nil,
		Go:      nil,
		PNPM:    nil,
		Kind:    RuntimeKindUV,
		Mode:    RuntimeModeSystem,
		System:  &RuntimeConfigSystem{SystemVersion: "", Command: "uv"},
		UV: &RuntimeConfigUV{
			PythonVersion: "3.14.6",
			PythonDownloads: map[string]PythonDownload{
				"cpython-3.14.6-x86_64-unknown-linux-gnu": {
					Prerelease: "",
					Variant:    "",
					Build:      "",
					Name:       "cpython", Arch: PythonDownloadArch{Variant: "", Family: "x86_64"}, OS: "linux", LibC: "gnu",
					Major: 3, Minor: 14, Patch: 6, URL: "https://example.invalid/python.tar.zst",
					Hash: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				},
			},
		},
	}
	if err := ValidateRuntimes(MapOfRuntimes{"uv": runtimeConfig}); err != nil {
		t.Fatalf("valid pinned Python metadata rejected: %v", err)
	}

	runtimeConfig.UV.PythonDownloads["cpython-3.14.6-x86_64-unknown-linux-gnu"] = PythonDownload{
		Prerelease: "",
		Variant:    "",
		Build:      "",
		Hash:       "",
		Name:       "cpython", Arch: PythonDownloadArch{Variant: "", Family: "x86_64"}, OS: "linux", LibC: "gnu",
		Major: 3, Minor: 14, Patch: 6, URL: "https://example.invalid/python.tar.zst",
	}
	if err := ValidateRuntimes(MapOfRuntimes{"uv": runtimeConfig}); err == nil || !strings.Contains(err.Error(), "hash is required") {
		t.Fatalf("expected missing mandatory hash error, got %v", err)
	}

	runtimeConfig.UV.PythonDownloads["cpython-3.14.6-x86_64-unknown-linux-gnu"] = PythonDownload{
		Prerelease: "",
		Build:      "",
		Name:       "cpython", Arch: PythonDownloadArch{Variant: "", Family: "x86_64"}, OS: "linux", LibC: "gnu",
		Major: 3, Minor: 14, Patch: 6, URL: "https://example.invalid/python.tar.zst",
		Variant: "freethreaded", Hash: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	if err := ValidateRuntimes(MapOfRuntimes{"uv": runtimeConfig}); err == nil || !strings.Contains(err.Error(), "default-GIL") {
		t.Fatalf("expected non-default-GIL entry error, got %v", err)
	}
}

func TestValidateApps_Lockfile_UV_Missing(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeManaged,
		},
	}
	apps := binmanager.MapOfApps{
		"yamllint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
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
			Uv: &binmanager.AppConfigUV{
				Dependencies:   nil,
				Runtime:        "",
				LockFile:       "",
				RequiresPython: "",
				PackageName:    "yamllint",
				Version:        "1.35.1",
			},
		},
	}

	_, err := ValidateApps(apps, runtimes)
	if err == nil {
		t.Fatal("ValidateApps() expected error for missing lockFile, got nil")
	}
	if !strings.Contains(err.Error(), `app "yamllint": lockFile is required`) {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_Lockfile_UV_Present(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeManaged,
		},
	}
	apps := binmanager.MapOfApps{
		"yamllint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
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
			Uv: &binmanager.AppConfigUV{
				Dependencies:   nil,
				Runtime:        "",
				RequiresPython: "",
				PackageName:    "yamllint",
				Version:        "1.35.1",
				LockFile:       "br:some-compressed-content",
			},
		},
	}

	if _, err := ValidateApps(apps, runtimes); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateAppsSkipLockfile_AllowsMissingLockfile(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeManaged,
		},
	}
	apps := binmanager.MapOfApps{
		"yamllint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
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
			Uv: &binmanager.AppConfigUV{
				Dependencies:   nil,
				Runtime:        "",
				LockFile:       "",
				RequiresPython: "",
				PackageName:    "yamllint",
				Version:        "1.35.1",
			},
		},
	}

	if _, err := ValidateAppsSkipLockfile(apps, runtimes); err != nil {
		t.Errorf("ValidateAppsSkipLockfile() unexpected error: %v", err)
	}
}

func TestValidateAppsSkipLockfile_AllowsMissingLockfile_Node(t *testing.T) {
	runtimes := MapOfRuntimes{
		"node": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindNode,
			Mode:    RuntimeModeManaged,
			Node: &RuntimeConfigNode{
				NodeVersion: "22.14.0",
				PNPMRuntime: "pnpm",
			},
		},
	}
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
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
			Node: &binmanager.AppConfigNode{
				Runtime:      "",
				LockFile:     "",
				Dependencies: nil,
				PackageName:  "eslint",
				Version:      "9.0.0",
				BinPath:      "node_modules/.bin/eslint",
			},
		},
	}

	if _, err := ValidateAppsSkipLockfile(apps, runtimes); err != nil {
		t.Errorf("ValidateAppsSkipLockfile() unexpected error: %v", err)
	}
}

func TestValidateApps_Lockfile_Node_Missing(t *testing.T) {
	runtimes := MapOfRuntimes{
		"node": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindNode,
			Mode:    RuntimeModeManaged,
			Node: &RuntimeConfigNode{
				NodeVersion: "22.14.0",
				PNPMRuntime: "pnpm",
			},
		},
	}
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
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
			Node: &binmanager.AppConfigNode{
				Runtime:      "",
				LockFile:     "",
				Dependencies: nil,
				PackageName:  "eslint",
				Version:      "9.0.0",
				BinPath:      "node_modules/.bin/eslint",
			},
		},
	}

	_, err := ValidateApps(apps, runtimes)
	if err == nil {
		t.Fatal("ValidateApps() expected error for missing lockFile, got nil")
	}
	if !strings.Contains(err.Error(), `app "eslint": lockFile is required`) {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_Lockfile_Node_Present(t *testing.T) {
	runtimes := MapOfRuntimes{
		"node": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindNode,
			Mode:    RuntimeModeManaged,
			Node: &RuntimeConfigNode{
				NodeVersion: "22.14.0",
				PNPMRuntime: "pnpm",
			},
		},
	}
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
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
			Node: &binmanager.AppConfigNode{
				Runtime:      "",
				Dependencies: nil,
				PackageName:  "eslint",
				Version:      "9.0.0",
				BinPath:      "node_modules/.bin/eslint",
				LockFile:     "br:some-lock-content",
			},
		},
	}

	if _, err := ValidateApps(apps, runtimes); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_Lockfile_ExplicitRuntime(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv-main": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeManaged,
		},
	}
	apps := binmanager.MapOfApps{
		"yamllint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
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
			Uv: &binmanager.AppConfigUV{
				Dependencies:   nil,
				LockFile:       "",
				RequiresPython: "",
				PackageName:    "yamllint",
				Version:        "1.35.1",
				Runtime:        "uv-main",
			},
		},
	}

	_, err := ValidateApps(apps, runtimes)
	if err == nil {
		t.Fatal("ValidateApps() expected error for missing lockFile with explicit runtime, got nil")
	}
	if !strings.Contains(err.Error(), `app "yamllint": lockFile is required`) {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_JVM_Valid(t *testing.T) {
	apps := binmanager.MapOfApps{
		"openapi-generator": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Jvm: &binmanager.AppConfigJVM{
				Runtime:   "",
				MainClass: "",
				JarURL:    "https://example.com/openapi-generator.jar",
				JarHash:   "sha256:a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2",
				Version:   "7.0.0",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_JVM_MissingJarUrl(t *testing.T) {
	apps := binmanager.MapOfApps{
		"openapi-generator": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Jvm: &binmanager.AppConfigJVM{
				JarURL:    "",
				Runtime:   "",
				MainClass: "",
				JarHash:   "abc123",
				Version:   "7.0.0",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for missing jarUrl, got nil")
	}
	if !strings.Contains(err.Error(), "jvm.jarUrl is required") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_JVM_MissingJarHash(t *testing.T) {
	apps := binmanager.MapOfApps{
		"openapi-generator": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Jvm: &binmanager.AppConfigJVM{
				JarHash:   "",
				Runtime:   "",
				MainClass: "",
				JarURL:    "https://example.com/openapi-generator.jar",
				Version:   "7.0.0",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for missing jarHash, got nil")
	}
	if !strings.Contains(err.Error(), "jvm.jarHash is required") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_JVM_MissingVersion(t *testing.T) {
	apps := binmanager.MapOfApps{
		"openapi-generator": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Jvm: &binmanager.AppConfigJVM{
				Version:   "",
				Runtime:   "",
				MainClass: "",
				JarURL:    "https://example.com/openapi-generator.jar",
				JarHash:   "abc123",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for missing version, got nil")
	}
	if !strings.Contains(err.Error(), "jvm.version is required") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_JVM_FilesLinksRejected(t *testing.T) {
	apps := binmanager.MapOfApps{
		"openapi-generator": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Jvm: &binmanager.AppConfigJVM{
				Runtime:   "",
				MainClass: "",
				JarURL:    "https://example.com/openapi-generator.jar",
				JarHash:   "abc123",
				Version:   "7.0.0",
			},
			Files: map[string]string{
				"config.yaml": "content",
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("ValidateApps() expected error for JVM app with files, got nil")
	}
	if !strings.Contains(err.Error(), "files/links/archives are only supported on bun, uv, node, and go apps") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateRuntimes_JVM_Valid(t *testing.T) {
	runtimes := MapOfRuntimes{
		"jvm": {
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindJVM,
			Mode:    RuntimeModeManaged,
			Managed: testManagedConfig(),
			JVM: &RuntimeConfigJVM{
				JavaVersion: "21",
			},
		},
	}

	if err := ValidateRuntimes(runtimes); err != nil {
		t.Errorf("ValidateRuntimes() unexpected error: %v", err)
	}
}

func TestValidateRuntimes_JVM_MissingConfig(t *testing.T) {
	runtimes := MapOfRuntimes{
		"jvm": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindJVM,
			Mode:    RuntimeModeManaged,
		},
	}

	err := ValidateRuntimes(runtimes)
	if err == nil {
		t.Fatal("ValidateRuntimes() expected error, got nil")
	}
	if !strings.Contains(err.Error(), "JVM runtime requires jvm config") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_UnknownRuntimeRef_UV(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeManaged,
		},
	}
	apps := binmanager.MapOfApps{
		"yamllint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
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
			Uv: &binmanager.AppConfigUV{
				Dependencies:   nil,
				LockFile:       "",
				RequiresPython: "",
				PackageName:    "yamllint",
				Version:        "1.35.1",
				Runtime:        "nonexistent",
			},
		},
	}

	_, err := ValidateApps(apps, runtimes)
	if err == nil {
		t.Fatal("ValidateApps() expected error for unknown runtime ref, got nil")
	}
	if !strings.Contains(err.Error(), `references unknown runtime "nonexistent"`) {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_WrongKindRuntimeRef_UV(t *testing.T) {
	runtimes := MapOfRuntimes{
		"node": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindNode,
			Mode:    RuntimeModeManaged,
			Node: &RuntimeConfigNode{
				NodeVersion: "22.14.0",
				PNPMRuntime: "pnpm",
			},
		},
	}
	apps := binmanager.MapOfApps{
		"yamllint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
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
			Uv: &binmanager.AppConfigUV{
				Dependencies:   nil,
				LockFile:       "",
				RequiresPython: "",
				PackageName:    "yamllint",
				Version:        "1.35.1",
				Runtime:        "node",
			},
		},
	}

	_, err := ValidateApps(apps, runtimes)
	if err == nil {
		t.Fatal("ValidateApps() expected error for wrong-kind runtime ref, got nil")
	}
	if !strings.Contains(err.Error(), `runtime "node" is kind "node", expected "uv"`) {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_UnknownRuntimeRef_Node(t *testing.T) {
	runtimes := MapOfRuntimes{
		"node": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindNode,
			Mode:    RuntimeModeManaged,
			Node: &RuntimeConfigNode{
				NodeVersion: "22.14.0",
				PNPMRuntime: "pnpm",
			},
		},
	}
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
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
			Node: &binmanager.AppConfigNode{
				LockFile:     "",
				Dependencies: nil,
				PackageName:  "eslint",
				Version:      "9.0.0",
				BinPath:      "node_modules/.bin/eslint",
				Runtime:      "missing-runtime",
			},
		},
	}

	_, err := ValidateApps(apps, runtimes)
	if err == nil {
		t.Fatal("ValidateApps() expected error for unknown runtime ref, got nil")
	}
	if !strings.Contains(err.Error(), `references unknown runtime "missing-runtime"`) {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_UnknownRuntimeRef_JVM(t *testing.T) {
	runtimes := MapOfRuntimes{
		"jvm": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindJVM,
			Mode:    RuntimeModeManaged,
			JVM: &RuntimeConfigJVM{
				JavaVersion: "21",
			},
		},
	}
	apps := binmanager.MapOfApps{
		"openapi-generator": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Jvm: &binmanager.AppConfigJVM{
				MainClass: "",
				JarURL:    "https://example.com/openapi-generator.jar",
				JarHash:   "abc123",
				Version:   "7.0.0",
				Runtime:   "nonexistent-jvm",
			},
		},
	}

	_, err := ValidateApps(apps, runtimes)
	if err == nil {
		t.Fatal("ValidateApps() expected error for unknown JVM runtime ref, got nil")
	}
	if !strings.Contains(err.Error(), `references unknown runtime "nonexistent-jvm"`) {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_WrongKindRuntimeRef_JVM(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeManaged,
		},
	}
	apps := binmanager.MapOfApps{
		"openapi-generator": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Jvm: &binmanager.AppConfigJVM{
				MainClass: "",
				JarURL:    "https://example.com/openapi-generator.jar",
				JarHash:   "abc123",
				Version:   "7.0.0",
				Runtime:   "uv",
			},
		},
	}

	_, err := ValidateApps(apps, runtimes)
	if err == nil {
		t.Fatal("ValidateApps() expected error for wrong-kind runtime ref, got nil")
	}
	if !strings.Contains(err.Error(), `runtime "uv" is kind "uv", expected "jvm"`) {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_ValidExplicitRuntimeRef(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeManaged,
		},
		"node": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindNode,
			Mode:    RuntimeModeManaged,
			Node: &RuntimeConfigNode{
				NodeVersion: "22.14.0",
				PNPMRuntime: "pnpm",
			},
		},
		"jvm": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindJVM,
			Mode:    RuntimeModeManaged,
			JVM: &RuntimeConfigJVM{
				JavaVersion: "21",
			},
		},
	}
	apps := binmanager.MapOfApps{
		"yamllint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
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
			Uv: &binmanager.AppConfigUV{
				Dependencies:   nil,
				RequiresPython: "",
				PackageName:    "yamllint",
				Version:        "1.35.1",
				Runtime:        "uv",
				LockFile:       "br:fakeLockFileContent",
			},
		},
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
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
			Node: &binmanager.AppConfigNode{
				Dependencies: nil,
				PackageName:  "eslint",
				Version:      "9.0.0",
				BinPath:      "node_modules/.bin/eslint",
				Runtime:      "node",
				LockFile:     "br:fakeLockFileContent",
			},
		},
		"openapi-generator": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Jvm: &binmanager.AppConfigJVM{
				MainClass: "",
				JarURL:    "https://example.com/openapi-generator.jar",
				JarHash:   "sha256:a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2",
				Version:   "7.0.0",
				Runtime:   "jvm",
			},
		},
	}

	if _, err := ValidateApps(apps, runtimes); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateRuntimes_JVM_MissingJavaVersion(t *testing.T) {
	runtimes := MapOfRuntimes{
		"jvm": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindJVM,
			Mode:    RuntimeModeManaged,
			JVM:     &RuntimeConfigJVM{JavaVersion: ""},
		},
	}

	err := ValidateRuntimes(runtimes)
	if err == nil {
		t.Fatal("ValidateRuntimes() expected error, got nil")
	}
	if !strings.Contains(err.Error(), "jvm.javaVersion is required") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_UVSystemModeWarning_NoUVConfig(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv": {
			Managed: nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeSystem,
			System:  &RuntimeConfigSystem{SystemVersion: "", Command: "/usr/bin/uv"},
		},
	}
	apps := binmanager.MapOfApps{
		"yamllint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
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
			Uv: &binmanager.AppConfigUV{
				Dependencies:   nil,
				Runtime:        "",
				RequiresPython: "",
				PackageName:    "yamllint",
				Version:        "1.35.1",
				LockFile:       "br:fakeLockFileContent",
			},
		},
	}

	warnings, err := ValidateApps(apps, runtimes)
	if err != nil {
		t.Fatalf("ValidateApps() unexpected error: %v", err)
	}
	if len(warnings) == 0 {
		t.Fatal("expected warning for UV system mode without pythonVersion, got none")
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "UV system mode without pythonVersion") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected warning about UV system mode, got: %v", warnings)
	}
}

func TestValidateApps_UVSystemModeWarning_EmptyPythonVersion(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv": {
			Managed: nil,
			Bun:     nil,
			Node:    nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeSystem,
			System:  &RuntimeConfigSystem{SystemVersion: "", Command: "/usr/bin/uv"},
			UV:      &RuntimeConfigUV{PythonDownloads: nil, PythonVersion: ""},
		},
	}
	apps := binmanager.MapOfApps{}

	warnings, err := ValidateApps(apps, runtimes)
	if err != nil {
		t.Fatalf("ValidateApps() unexpected error: %v", err)
	}
	if len(warnings) == 0 {
		t.Fatal("expected warning for UV system mode with empty pythonVersion, got none")
	}
}

func TestValidateApps_UVSystemModeNoWarning_WithPythonVersion(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv": {
			Managed: nil,
			Bun:     nil,
			Node:    nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeSystem,
			System:  &RuntimeConfigSystem{SystemVersion: "", Command: "/usr/bin/uv"},
			UV:      &RuntimeConfigUV{PythonDownloads: nil, PythonVersion: "3.12"},
		},
	}
	apps := binmanager.MapOfApps{}

	warnings, err := ValidateApps(apps, runtimes)
	if err != nil {
		t.Fatalf("ValidateApps() unexpected error: %v", err)
	}
	if len(warnings) > 0 {
		t.Errorf("expected no warnings with pythonVersion set, got: %v", warnings)
	}
}

func TestValidateApps_UVManagedModeNoWarning(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeManaged,
		},
	}
	apps := binmanager.MapOfApps{}

	warnings, err := ValidateApps(apps, runtimes)
	if err != nil {
		t.Fatalf("ValidateApps() unexpected error: %v", err)
	}
	if len(warnings) > 0 {
		t.Errorf("expected no warnings for managed mode, got: %v", warnings)
	}
}

func TestValidateRuntimes_JVM_InvalidJavaVersion(t *testing.T) {
	tests := []struct {
		name        string
		javaVersion string
	}{
		{"path traversal", "../../evil"},
		{"contains slash", "21/evil"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtimes := MapOfRuntimes{
				"jvm": {
					Managed: nil,
					System:  nil,
					Bun:     nil,
					Node:    nil,
					UV:      nil,
					Go:      nil,
					PNPM:    nil,
					Kind:    RuntimeKindJVM,
					Mode:    RuntimeModeManaged,
					JVM: &RuntimeConfigJVM{
						JavaVersion: tt.javaVersion,
					},
				},
			}

			err := ValidateRuntimes(runtimes)
			if err == nil {
				t.Fatalf("ValidateRuntimes() expected error for javaVersion %q, got nil", tt.javaVersion)
			}
			if !strings.Contains(err.Error(), "jvm.javaVersion") || !strings.Contains(err.Error(), "invalid characters") {
				t.Errorf("unexpected error message: %v", err)
			}
		})
	}
}

func TestValidateApps_NodeSystemModeNoWarning(t *testing.T) {
	runtimes := MapOfRuntimes{
		"node": {
			Managed: nil,
			Bun:     nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindNode,
			Mode:    RuntimeModeSystem,
			System:  &RuntimeConfigSystem{SystemVersion: "", Command: "/usr/bin/node"},
			Node:    &RuntimeConfigNode{NodeVersion: "22.14.0", PNPMRuntime: "pnpm"},
		},
	}
	apps := binmanager.MapOfApps{}

	warnings, err := ValidateApps(apps, runtimes)
	if err != nil {
		t.Fatalf("ValidateApps() unexpected error: %v", err)
	}
	if len(warnings) > 0 {
		t.Errorf("expected no warnings for Node system mode, got: %v", warnings)
	}
}

// ==============================
// Go runtime/app validation tests
// ==============================

func TestValidateApps_Lockfile_Go_Missing(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeManaged,
			Go:      &RuntimeConfigGo{GoVersion: "1.22.0"},
		},
	}
	apps := binmanager.MapOfApps{
		"govulncheck": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Go: &binmanager.AppConfigGo{
				Runtime:     "",
				LockFile:    "",
				PackageName: "golang.org/x/vuln/cmd/govulncheck",
				Version:     "v1.1.4",
			},
		},
	}

	_, err := ValidateApps(apps, runtimes)
	if err == nil {
		t.Fatal("ValidateApps() expected error for missing lockFile, got nil")
	}
	if !strings.Contains(err.Error(), `app "govulncheck": lockFile is required`) {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_Lockfile_Go_Present(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeManaged,
			Go:      &RuntimeConfigGo{GoVersion: "1.22.0"},
		},
	}
	apps := binmanager.MapOfApps{
		"govulncheck": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Go: &binmanager.AppConfigGo{
				Runtime:     "",
				PackageName: "golang.org/x/vuln/cmd/govulncheck",
				Version:     "v1.1.4",
				LockFile:    "br:some-compressed-content",
			},
		},
	}

	if _, err := ValidateApps(apps, runtimes); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateAppsSkipLockfile_AllowsMissingLockfile_Go(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeManaged,
			Go:      &RuntimeConfigGo{GoVersion: "1.22.0"},
		},
	}
	apps := binmanager.MapOfApps{
		"govulncheck": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Go: &binmanager.AppConfigGo{
				Runtime:     "",
				LockFile:    "",
				PackageName: "golang.org/x/vuln/cmd/govulncheck",
				Version:     "v1.1.4",
			},
		},
	}

	if _, err := ValidateAppsSkipLockfile(apps, runtimes); err != nil {
		t.Errorf("ValidateAppsSkipLockfile() unexpected error: %v", err)
	}
}

func TestValidateApps_UnknownRuntimeRef_Go(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeManaged,
			Go:      &RuntimeConfigGo{GoVersion: "1.22.0"},
		},
	}
	apps := binmanager.MapOfApps{
		"govulncheck": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Go: &binmanager.AppConfigGo{
				PackageName: "golang.org/x/vuln/cmd/govulncheck",
				Version:     "v1.1.4",
				Runtime:     "nonexistent-go",
				LockFile:    "br:some-compressed-content",
			},
		},
	}

	_, err := ValidateApps(apps, runtimes)
	if err == nil {
		t.Fatal("ValidateApps() expected error for unknown Go runtime ref, got nil")
	}
	if !strings.Contains(err.Error(), `references unknown runtime "nonexistent-go"`) {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_WrongKindRuntimeRef_Go(t *testing.T) {
	runtimes := MapOfRuntimes{
		"uv": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindUV,
			Mode:    RuntimeModeManaged,
		},
	}
	apps := binmanager.MapOfApps{
		"govulncheck": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Go: &binmanager.AppConfigGo{
				PackageName: "golang.org/x/vuln/cmd/govulncheck",
				Version:     "v1.1.4",
				Runtime:     "uv",
				LockFile:    "br:some-compressed-content",
			},
		},
	}

	_, err := ValidateApps(apps, runtimes)
	if err == nil {
		t.Fatal("ValidateApps() expected error for wrong-kind Go runtime ref, got nil")
	}
	if !strings.Contains(err.Error(), `runtime "uv" is kind "uv", expected "go"`) {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_ValidGoRuntimeRef(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeManaged,
			Managed: testManagedConfig(),
			Go:      &RuntimeConfigGo{GoVersion: "1.22.0"},
		},
	}
	apps := binmanager.MapOfApps{
		"govulncheck": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Files:              nil,
			Links:              nil,
			Archives:           nil,
			Prepare:            nil,
			Go: &binmanager.AppConfigGo{
				PackageName: "golang.org/x/vuln/cmd/govulncheck",
				Version:     "v1.1.4",
				Runtime:     "go",
				LockFile:    "br:fakeLockFileContent",
			},
		},
	}

	if _, err := ValidateApps(apps, runtimes); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_Go_FilesLinksArchivesAccepted(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeManaged,
			Go:      &RuntimeConfigGo{GoVersion: "1.22.0"},
		},
	}
	apps := binmanager.MapOfApps{
		"govulncheck": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Go: &binmanager.AppConfigGo{
				Runtime:     "",
				PackageName: "golang.org/x/vuln/cmd/govulncheck",
				Version:     "v1.1.4",
				LockFile:    "br:fakeLockFileContent",
			},
			Files: map[string]string{
				"config.yaml": "content",
			},
			Links: map[string]string{
				"govulncheck-config": "config.yaml",
			},
		},
	}

	// A Go app's files/links/archives stage the source of an unpublished
	// program: the installer writes them into the app directory before
	// `go build`, and the archive hashes fold into the install identity.
	if _, err := ValidateApps(apps, runtimes); err != nil {
		t.Fatalf("ValidateApps() rejected a Go app with files/links: %v", err)
	}
}

func TestValidateApps_Go_PackageNameAndVersion(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeManaged,
			Go:      &RuntimeConfigGo{GoVersion: "1.22.0"},
		},
	}

	tests := []struct {
		name        string
		packageName string
		version     string
		wantErr     string // empty means expect success
	}{
		{
			name:        "valid",
			packageName: "golang.org/x/vuln/cmd/govulncheck",
			version:     "v1.1.4",
			wantErr:     "",
		},
		{
			name:        "empty packageName",
			packageName: "",
			version:     "v1.1.4",
			wantErr:     "go.packageName is required",
		},
		{
			name:        "packageName is dotdot",
			packageName: "..",
			version:     "v1.1.4",
			wantErr:     `go.packageName ".." must not contain`,
		},
		{
			name:        "packageName escapes parent",
			packageName: "../escape",
			version:     "v1.1.4",
			wantErr:     "must not contain",
		},
		{
			name:        "packageName embeds traversal",
			packageName: "golang.org/x/../escape",
			version:     "v1.1.4",
			wantErr:     "must not contain",
		},
		{
			name:        "packageName invalid chars",
			packageName: "golang.org/x/vuln cmd",
			version:     "v1.1.4",
			wantErr:     "contains invalid characters",
		},
		{
			name:        "empty version",
			packageName: "golang.org/x/vuln/cmd/govulncheck",
			version:     "",
			wantErr:     "go.version is required",
		},
		{
			name:        "version latest",
			packageName: "golang.org/x/vuln/cmd/govulncheck",
			version:     "latest",
			wantErr:     "must be a pinned version",
		},
		{
			name:        "version with space",
			packageName: "golang.org/x/vuln/cmd/govulncheck",
			version:     "v1.1.4 5",
			wantErr:     "go.version",
		},
		{
			name:        "version with at sign",
			packageName: "golang.org/x/vuln/cmd/govulncheck",
			version:     "v1.1.4@",
			wantErr:     "go.version",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apps := binmanager.MapOfApps{
				"govulncheck": {
					Required:           false,
					Lazy:               false,
					Description:        "",
					VersionCheck:       nil,
					DependsOn:          nil,
					OfficialURL:        "",
					OfficialURLDerived: false,
					Binary:             nil,
					Bun:                nil,
					Uv:                 nil,
					Node:               nil,
					Jvm:                nil,
					Shell:              nil,
					Env:                nil,
					RuntimeEnv:         nil,
					Caches:             nil,
					Files:              nil,
					Links:              nil,
					Archives:           nil,
					Prepare:            nil,
					Go: &binmanager.AppConfigGo{
						PackageName: tt.packageName,
						Version:     tt.version,
						Runtime:     "go",
						LockFile:    "br:fakeLockFileContent",
					},
				},
			}

			_, err := ValidateApps(apps, runtimes)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateApps() unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateApps() expected error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %v, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateRuntimes_Go_Valid(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeManaged,
			Managed: testManagedConfig(),
			Go: &RuntimeConfigGo{
				GoVersion: "1.22.0",
			},
		},
	}

	if err := ValidateRuntimes(runtimes); err != nil {
		t.Errorf("ValidateRuntimes() unexpected error: %v", err)
	}
}

func TestValidateRuntimes_Go_MissingConfig(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeManaged,
		},
	}

	err := ValidateRuntimes(runtimes)
	if err == nil {
		t.Fatal("ValidateRuntimes() expected error, got nil")
	}
	if !strings.Contains(err.Error(), "Go runtime requires go config with goVersion") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateRuntimes_Go_MissingGoVersion(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			Managed: nil,
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeManaged,
			Go:      &RuntimeConfigGo{GoVersion: ""},
		},
	}

	err := ValidateRuntimes(runtimes)
	if err == nil {
		t.Fatal("ValidateRuntimes() expected error, got nil")
	}
	if !strings.Contains(err.Error(), "go.goVersion is required") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateRuntimes_Go_InvalidGoVersion(t *testing.T) {
	tests := []struct {
		name      string
		goVersion string
	}{
		{"path traversal", "../../evil"},
		{"contains slash", "1.22.0/evil"},
		{"contains backslash", "1.22.0\\evil"},
		{"starts with dot", ".1.22.0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtimes := MapOfRuntimes{
				"go": {
					Managed: nil,
					System:  nil,
					Bun:     nil,
					Node:    nil,
					UV:      nil,
					JVM:     nil,
					PNPM:    nil,
					Kind:    RuntimeKindGo,
					Mode:    RuntimeModeManaged,
					Go: &RuntimeConfigGo{
						GoVersion: tt.goVersion,
					},
				},
			}

			err := ValidateRuntimes(runtimes)
			if err == nil {
				t.Fatalf("ValidateRuntimes() expected error for goVersion %q, got nil", tt.goVersion)
			}
			if !strings.Contains(err.Error(), "go.goVersion") || !strings.Contains(err.Error(), "invalid characters") {
				t.Errorf("unexpected error message: %v", err)
			}
		})
	}
}

func TestValidateRuntimes_Go_ValidVersionFormats(t *testing.T) {
	tests := []struct {
		name      string
		goVersion string
	}{
		{"semver", "1.22.0"},
		{"with pre-release", "1.22.0-rc.1"},
		{"major only", "1"},
		{"go-prefixed", "go1.22.0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtimes := MapOfRuntimes{
				"go": {
					System:  nil,
					Bun:     nil,
					Node:    nil,
					UV:      nil,
					JVM:     nil,
					PNPM:    nil,
					Kind:    RuntimeKindGo,
					Mode:    RuntimeModeManaged,
					Managed: testManagedConfig(),
					Go: &RuntimeConfigGo{
						GoVersion: tt.goVersion,
					},
				},
			}

			if err := ValidateRuntimes(runtimes); err != nil {
				t.Errorf("ValidateRuntimes() unexpected error: %v", err)
			}
		})
	}
}

func TestValidateRuntimes_Go_SystemModeWithoutGoVersion(t *testing.T) {
	// In system mode goVersion is optional (mirrors UV); a missing config or
	// empty version must not be a validation error.
	tests := []struct {
		name  string
		goCfg *RuntimeConfigGo
	}{
		{"nil go config", nil},
		{"empty goVersion", &RuntimeConfigGo{GoVersion: ""}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtimes := MapOfRuntimes{
				"go": {
					Managed: nil,
					Bun:     nil,
					Node:    nil,
					UV:      nil,
					JVM:     nil,
					PNPM:    nil,
					Kind:    RuntimeKindGo,
					Mode:    RuntimeModeSystem,
					System:  &RuntimeConfigSystem{SystemVersion: "", Command: "/usr/bin/go"},
					Go:      tt.goCfg,
				},
			}

			if err := ValidateRuntimes(runtimes); err != nil {
				t.Errorf("ValidateRuntimes() unexpected error: %v", err)
			}
		})
	}
}

func TestValidateRuntimes_Go_SystemModeInvalidGoVersion(t *testing.T) {
	// When goVersion IS provided in system mode it must still be valid.
	runtimes := MapOfRuntimes{
		"go": {
			Managed: nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeSystem,
			System:  &RuntimeConfigSystem{SystemVersion: "", Command: "/usr/bin/go"},
			Go:      &RuntimeConfigGo{GoVersion: "../../evil"},
		},
	}

	err := ValidateRuntimes(runtimes)
	if err == nil {
		t.Fatal("ValidateRuntimes() expected error for invalid goVersion in system mode, got nil")
	}
	if !strings.Contains(err.Error(), "go.goVersion") || !strings.Contains(err.Error(), "invalid characters") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestValidateApps_GoSystemModeWarning_NoGoConfig(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			Managed: nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			Go:      nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeSystem,
			System:  &RuntimeConfigSystem{SystemVersion: "", Command: "/usr/bin/go"},
		},
	}
	apps := binmanager.MapOfApps{}

	warnings, err := ValidateApps(apps, runtimes)
	if err != nil {
		t.Fatalf("ValidateApps() unexpected error: %v", err)
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "Go system mode without goVersion") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected warning about Go system mode without goVersion, got: %v", warnings)
	}
}

func TestValidateApps_GoSystemModeWarning_EmptyGoVersion(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			Managed: nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeSystem,
			System:  &RuntimeConfigSystem{SystemVersion: "", Command: "/usr/bin/go"},
			Go:      &RuntimeConfigGo{GoVersion: ""},
		},
	}
	apps := binmanager.MapOfApps{}

	warnings, err := ValidateApps(apps, runtimes)
	if err != nil {
		t.Fatalf("ValidateApps() unexpected error: %v", err)
	}
	if len(warnings) == 0 {
		t.Fatal("expected warning for Go system mode with empty goVersion, got none")
	}
}

func TestValidateApps_GoSystemModeNoWarning_WithGoVersion(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			Managed: nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeSystem,
			System:  &RuntimeConfigSystem{SystemVersion: "", Command: "/usr/bin/go"},
			Go:      &RuntimeConfigGo{GoVersion: "1.22.0"},
		},
	}
	apps := binmanager.MapOfApps{}

	warnings, err := ValidateApps(apps, runtimes)
	if err != nil {
		t.Fatalf("ValidateApps() unexpected error: %v", err)
	}
	if len(warnings) > 0 {
		t.Errorf("expected no warnings with goVersion set, got: %v", warnings)
	}
}

func TestValidateApps_GoManagedModeNoWarning(t *testing.T) {
	runtimes := MapOfRuntimes{
		"go": {
			System:  nil,
			Bun:     nil,
			Node:    nil,
			UV:      nil,
			JVM:     nil,
			PNPM:    nil,
			Kind:    RuntimeKindGo,
			Mode:    RuntimeModeManaged,
			Managed: testManagedConfig(),
			Go:      &RuntimeConfigGo{GoVersion: "1.22.0"},
		},
	}
	apps := binmanager.MapOfApps{}

	warnings, err := ValidateApps(apps, runtimes)
	if err != nil {
		t.Fatalf("ValidateApps() unexpected error: %v", err)
	}
	if len(warnings) > 0 {
		t.Errorf("expected no warnings for Go managed mode, got: %v", warnings)
	}
}

func makeTestInlineArchive(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	content := []byte("module.exports = {};")
	if err := tw.WriteHeader(&tar.Header{Typeflag: 0, Linkname: "", Uid: 0, Gid: 0, Uname: "", Gname: "", ModTime: zerovalue_time.Time{}, AccessTime: zerovalue_time.Time{}, ChangeTime: zerovalue_time.Time{}, Devmajor: 0, Devminor: 0, PAXRecords: nil, Format: 0, Name: "config.js", Mode: 0o644, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	compressed, err := binmanager.CompressArchive(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return compressed
}

func TestValidateApps_Archives_ValidInline(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Required:           true,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {URL: "", Hash: "", Format: "", Inline: makeTestInlineArchive(t)},
			},
			Links: map[string]string{
				"eslint-config": "dist",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_ValidExternal(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Required:           true,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {
					Inline: "",
					URL:    "https://example.com/dist.tar.gz",
					Hash:   "sha256:a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2",
					Format: binmanager.BinContentTypeTarGz,
				},
			},
			Links: map[string]string{
				"eslint-config": "dist",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_EmptyName(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Archives: map[string]*binmanager.ArchiveSpec{
				"": {URL: "", Hash: "", Format: "", Inline: makeTestInlineArchive(t)},
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for empty archive name")
	}
	if !strings.Contains(err.Error(), "archive name must not be empty") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_PathTraversal(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Archives: map[string]*binmanager.ArchiveSpec{
				"../../evil": {URL: "", Hash: "", Format: "", Inline: makeTestInlineArchive(t)},
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for path traversal archive name")
	}
	if !strings.Contains(err.Error(), "unsafe path components") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_AbsolutePath(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Archives: map[string]*binmanager.ArchiveSpec{
				"/etc/config": {URL: "", Hash: "", Format: "", Inline: makeTestInlineArchive(t)},
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for absolute archive name")
	}
	if !strings.Contains(err.Error(), "unsafe path components") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_NilSpec(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": nil,
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for nil archive spec")
	}
	if !strings.Contains(err.Error(), `archive "dist" is nil`) {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_NeitherInlineNorExternal(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {Inline: "", URL: "", Hash: "", Format: ""},
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for archive with neither inline nor url")
	}
	if !strings.Contains(err.Error(), "must have either inline or url field set") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_BothInlineAndExternal(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {
					Hash:   "",
					Format: "",
					Inline: makeTestInlineArchive(t),
					URL:    "https://example.com/dist.tar.gz",
				},
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for archive with both inline and url")
	}
	if !strings.Contains(err.Error(), "cannot have both inline and url fields set") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_InlineMissingPrefix(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {URL: "", Hash: "", Format: "", Inline: "invalid-data"},
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for inline archive without tar.br: prefix")
	}
	if !strings.Contains(err.Error(), "must have 'tar.br:' prefix") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_InlineInvalidContent(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {URL: "", Hash: "", Format: "", Inline: "tar.br:not-valid-base64!!!"},
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for invalid inline archive content")
	}
	if !strings.Contains(err.Error(), "inline content is invalid") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_ExternalMissingHash(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {
					Inline: "",
					Hash:   "",
					URL:    "https://example.com/dist.tar.gz",
					Format: binmanager.BinContentTypeTarGz,
				},
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for external archive without hash")
	}
	if !strings.Contains(err.Error(), "hash is required for external archives") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_ExternalInvalidHash(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {
					Inline: "",
					URL:    "https://example.com/dist.tar.gz",
					Hash:   "not-a-valid-sha256",
					Format: binmanager.BinContentTypeTarGz,
				},
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for invalid hash")
	}
	if !strings.Contains(err.Error(), "hash must be a canonical SHA-256 digest") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_ExternalMissingFormat(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {
					Inline: "",
					Format: "",
					URL:    "https://example.com/dist.tar.gz",
					Hash:   "sha256:a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2",
				},
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for external archive without format")
	}
	if !strings.Contains(err.Error(), "format is required for external archives") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_ExternalInvalidFormat(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {
					Inline: "",
					URL:    "https://example.com/dist.zip",
					Hash:   "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2",
					Format: binmanager.BinContentTypeZip,
				},
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for non-tar format")
	}
	if !strings.Contains(err.Error(), "format must be one of: tar, tar.gz, tar.xz, tar.bz2, tar.zst") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_BinaryAppRejected(t *testing.T) {
	apps := binmanager.MapOfApps{
		"tool": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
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
			Prepare:            nil,
			Binary:             &binmanager.AppConfigBinary{Binaries: nil, Version: ""},
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {URL: "", Hash: "", Format: "", Inline: makeTestInlineArchive(t)},
			},
		},
	}

	_, err := ValidateApps(apps, nil)
	if err == nil {
		t.Fatal("expected error for binary app with archives")
	}
	if !strings.Contains(err.Error(), "files/links/archives are only supported on bun, uv, node, and go apps") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_LinkReferencesArchive(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Required:           true,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {URL: "", Hash: "", Format: "", Inline: makeTestInlineArchive(t)},
			},
			Links: map[string]string{
				"eslint-config": "dist",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_LinkWithRelativePath(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Prepare:            nil,
			Required:           true,
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {URL: "", Hash: "", Format: "", Inline: makeTestInlineArchive(t)},
			},
			Links: map[string]string{
				"eslint-config": "dist/eslint.config.js",
			},
		},
	}

	// Link values are now relative paths, not references to Files/Archives keys
	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

func TestValidateApps_Archives_LinkReferencesFileNotArchive(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Prepare:            nil,
			Required:           true,
			Files: map[string]string{
				"config.js": "module.exports = {};",
			},
			Archives: map[string]*binmanager.ArchiveSpec{
				"dist": {URL: "", Hash: "", Format: "", Inline: makeTestInlineArchive(t)},
			},
			Links: map[string]string{
				"eslint-config": "config.js",
				"eslint-dist":   "dist",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() unexpected error: %v", err)
	}
}

// ==============================
// ValidateBundles tests
// ==============================

func TestValidateBundles_Valid(t *testing.T) {
	bundles := binmanager.MapOfBundles{
		"agent-skills": {
			Archives: nil,
			Version:  "1.0",
			Files: map[string]string{
				"agents.md": "# Agent instructions",
			},
			Links: map[string]string{
				"agents-md": "agents.md",
			},
		},
	}

	if err := ValidateBundles(bundles, nil); err != nil {
		t.Errorf("ValidateBundles() unexpected error: %v", err)
	}
}

func TestValidateBundles_ValidWithArchives(t *testing.T) {
	bundles := binmanager.MapOfBundles{
		"skills": {
			Files:   nil,
			Version: "2.0",
			Archives: map[string]*binmanager.ArchiveSpec{
				"data": {
					Inline: "",
					URL:    "https://example.com/data.tar.gz",
					Hash:   "sha256:a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2",
					Format: binmanager.BinContentTypeTarGz,
				},
			},
			Links: map[string]string{
				"skills-dir": ".",
			},
		},
	}

	if err := ValidateBundles(bundles, nil); err != nil {
		t.Errorf("ValidateBundles() unexpected error: %v", err)
	}
}

func TestValidateBundles_EmptyBundleNoFilesNoArchives(t *testing.T) {
	bundles := binmanager.MapOfBundles{
		"empty": {
			Files:    nil,
			Archives: nil,
			Version:  "1.0",
			Links: map[string]string{
				"some-link": "file.txt",
			},
		},
	}

	err := ValidateBundles(bundles, nil)
	if err == nil {
		t.Fatal("ValidateBundles() expected error for empty bundle, got nil")
	}
	if !strings.Contains(err.Error(), "must have at least files or archives") {
		t.Errorf("expected 'must have at least files or archives' in error, got: %v", err)
	}
}

func TestValidateBundles_LinkNameCollisionWithApp(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Required:           false,
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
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
			Archives:           nil,
			Prepare:            nil,
			Links: map[string]string{
				"shared-link": "config.js",
			},
		},
	}

	bundles := binmanager.MapOfBundles{
		"my-bundle": {
			Archives: nil,
			Version:  "1.0",
			Files: map[string]string{
				"data.txt": "content",
			},
			Links: map[string]string{
				"shared-link": "data.txt",
			},
		},
	}

	err := ValidateBundles(bundles, apps)
	if err == nil {
		t.Fatal("ValidateBundles() expected error for link name collision, got nil")
	}
	if !strings.Contains(err.Error(), "shared-link") {
		t.Errorf("expected 'shared-link' in error, got: %v", err)
	}
}

func TestValidateBundles_LinkNameCollisionBetweenBundles(t *testing.T) {
	bundles := binmanager.MapOfBundles{
		"bundle-a": {
			Archives: nil,
			Version:  "1.0",
			Files: map[string]string{
				"a.txt": "content a",
			},
			Links: map[string]string{
				"shared-link": "a.txt",
			},
		},
		"bundle-b": {
			Archives: nil,
			Version:  "1.0",
			Files: map[string]string{
				"b.txt": "content b",
			},
			Links: map[string]string{
				"shared-link": "b.txt",
			},
		},
	}

	err := ValidateBundles(bundles, nil)
	if err == nil {
		t.Fatal("ValidateBundles() expected error for link name collision between bundles, got nil")
	}
	if !strings.Contains(err.Error(), "shared-link") {
		t.Errorf("expected 'shared-link' in error, got: %v", err)
	}
}

func TestValidateBundles_LinkPathTraversal(t *testing.T) {
	bundles := binmanager.MapOfBundles{
		"bad-bundle": {
			Archives: nil,
			Version:  "1.0",
			Files: map[string]string{
				"data.txt": "content",
			},
			Links: map[string]string{
				"bad-link": "../../../etc/passwd",
			},
		},
	}

	err := ValidateBundles(bundles, nil)
	if err == nil {
		t.Fatal("ValidateBundles() expected error for link path traversal, got nil")
	}
	if !strings.Contains(err.Error(), "escapes parent directory") {
		t.Errorf("expected 'escapes parent directory' in error, got: %v", err)
	}
}

func TestValidateBundles_EmptyLinkPath(t *testing.T) {
	bundles := binmanager.MapOfBundles{
		"bad-bundle": {
			Archives: nil,
			Version:  "1.0",
			Files: map[string]string{
				"data.txt": "content",
			},
			Links: map[string]string{
				"bad-link": "",
			},
		},
	}

	err := ValidateBundles(bundles, nil)
	if err == nil {
		t.Fatal("ValidateBundles() expected error for empty link path, got nil")
	}
}

func TestValidateBundles_NilBundles(t *testing.T) {
	if err := ValidateBundles(nil, nil); err != nil {
		t.Errorf("ValidateBundles() unexpected error for nil bundles: %v", err)
	}
}

func TestValidateBundles_EmptyMap(t *testing.T) {
	if err := ValidateBundles(binmanager.MapOfBundles{}, nil); err != nil {
		t.Errorf("ValidateBundles() unexpected error for empty map: %v", err)
	}
}

func TestValidateBundles_ExistingAppValidationUnaffected(t *testing.T) {
	apps := binmanager.MapOfApps{
		"eslint": {
			Lazy:               false,
			Description:        "",
			VersionCheck:       nil,
			DependsOn:          nil,
			OfficialURL:        "",
			OfficialURLDerived: false,
			Binary:             nil,
			Bun:                nil,
			Uv:                 nil,
			Node:               nil,
			Jvm:                nil,
			Go:                 nil,
			Shell:              nil,
			Env:                nil,
			RuntimeEnv:         nil,
			Caches:             nil,
			Archives:           nil,
			Prepare:            nil,
			Required:           true,
			Files: map[string]string{
				"eslint-base.js": "module.exports = {};",
			},
			Links: map[string]string{
				"eslint-base.js": "eslint-base.js",
			},
		},
	}

	if _, err := ValidateApps(apps, nil); err != nil {
		t.Errorf("ValidateApps() should still work independently: %v", err)
	}
}

func TestValidateBundles_DotLinkPath(t *testing.T) {
	bundles := binmanager.MapOfBundles{
		"full-dir-bundle": {
			Archives: nil,
			Version:  "1.0",
			Files: map[string]string{
				"readme.md": "# Hello",
			},
			Links: map[string]string{
				"full-dir": ".",
			},
		},
	}

	if err := ValidateBundles(bundles, nil); err != nil {
		t.Errorf("ValidateBundles() unexpected error for '.' link path: %v", err)
	}
}

func TestValidateBundles_AbsoluteLinkName(t *testing.T) {
	bundles := binmanager.MapOfBundles{
		"bad-bundle": {
			Archives: nil,
			Version:  "1.0",
			Files: map[string]string{
				"data.txt": "content",
			},
			Links: map[string]string{
				"/etc/evil": "data.txt",
			},
		},
	}

	err := ValidateBundles(bundles, nil)
	if err == nil {
		t.Fatal("ValidateBundles() expected error for absolute link name, got nil")
	}
	if !strings.Contains(err.Error(), "unsafe path components") {
		t.Errorf("expected 'unsafe path components' in error, got: %v", err)
	}
}

func TestValidateBundles_ReservedGitignoreLinkName(t *testing.T) {
	bundles := binmanager.MapOfBundles{
		"bad-bundle": {
			Archives: nil,
			Version:  "1.0",
			Files: map[string]string{
				"data.txt": "content",
			},
			Links: map[string]string{
				".gitignore": "data.txt",
			},
		},
	}

	err := ValidateBundles(bundles, nil)
	if err == nil {
		t.Fatal("ValidateBundles() expected error for reserved .gitignore link name, got nil")
	}
	if !strings.Contains(err.Error(), "reserved for internal use") {
		t.Errorf("expected 'reserved for internal use' in error, got: %v", err)
	}
}

func TestValidateBundles_ReservedTypeDefinitionsLinkName(t *testing.T) {
	bundles := binmanager.MapOfBundles{
		"bad-bundle": {
			Archives: nil,
			Version:  "1.0",
			Files: map[string]string{
				"data.txt": "content",
			},
			Links: map[string]string{
				"datamitsu.config.d.ts": "data.txt",
			},
		},
	}

	err := ValidateBundles(bundles, nil)
	if err == nil {
		t.Fatal("ValidateBundles() expected error for reserved datamitsu.config.d.ts link name, got nil")
	}
	if !strings.Contains(err.Error(), "reserved for internal use") {
		t.Errorf("expected 'reserved for internal use' in error, got: %v", err)
	}
}

func TestValidateInit_ValidScopes(t *testing.T) {
	tests := []struct {
		name  string
		scope string
	}{
		{"empty scope", ""},
		{"project scope", ScopeProject},
		{"git-root scope", ScopeGitRoot},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			managedConfigs := MapOfManagedConfigs{
				"test.yml": {ProjectTypes: nil, Tools: nil, OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil, Scope: tt.scope},
			}
			if err := ValidateManagedConfigs(managedConfigs); err != nil {
				t.Errorf("ValidateManagedConfigs() unexpected error for scope %q: %v", tt.scope, err)
			}
		})
	}
}

func TestValidateInit_UnknownScope(t *testing.T) {
	managedConfigs := MapOfManagedConfigs{
		"test.yml": {ProjectTypes: nil, Tools: nil, OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil, Scope: "invalid-scope"},
	}
	err := ValidateManagedConfigs(managedConfigs)
	if err == nil {
		t.Fatal("ValidateManagedConfigs() expected error for unknown scope, got nil")
	}
	if !strings.Contains(err.Error(), "scope must be") {
		t.Errorf("expected 'scope must be' in error, got: %v", err)
	}
}

func TestValidateInitToolRefs(t *testing.T) {
	tools := MapOfTools{
		"golangci-lint": {ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil, Name: "golangci-lint"},
		"prettier":      {ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil, Name: "prettier"},
	}

	t.Run("known tool refs pass", func(t *testing.T) {
		managedConfigs := MapOfManagedConfigs{
			".golangci.yml": {ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil, Tools: []string{"golangci-lint"}},
			".prettierrc":   {ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil, Tools: []string{"prettier"}},
			".gitignore":    {ProjectTypes: nil, Tools: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil},
		}
		if err := ValidateManagedConfigToolRefs(managedConfigs, tools); err != nil {
			t.Errorf("expected no error, got %v", err)
		}
	})

	t.Run("unknown tool ref is an error", func(t *testing.T) {
		managedConfigs := MapOfManagedConfigs{
			".golangci.yml": {ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil, Tools: []string{"golangci"}},
		}
		err := ValidateManagedConfigToolRefs(managedConfigs, tools)
		if err == nil {
			t.Fatal("expected an error for an unknown tool")
		}
		if !strings.Contains(err.Error(), `"golangci"`) || !strings.Contains(err.Error(), ".golangci.yml") {
			t.Errorf("error should name the file and unknown tool, got: %v", err)
		}
	})

	t.Run("multiple unknown refs are reported in config-name order", func(t *testing.T) {
		managedConfigs := MapOfManagedConfigs{
			"b.yml": {ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil, Tools: []string{"nope"}},
			"a.yml": {ProjectTypes: nil, Scope: "", OtherFileNameList: nil, DeleteOnly: false, LinkTarget: "", ExpectChainHash: "", Ejectable: false, Placement: "", Render: nil, Content: nil, Tools: []string{"bogus"}},
		}
		err := ValidateManagedConfigToolRefs(managedConfigs, tools)
		if err == nil {
			t.Fatal("expected an error")
		}
		msg := err.Error()
		if a, b := strings.Index(msg, "a.yml"), strings.Index(msg, "b.yml"); a < 0 || b < 0 || a > b {
			t.Errorf("errors should be sorted by config name, got: %v", msg)
		}
	})
}

func TestValidateTools(t *testing.T) {
	t.Run("supported placeholders pass", func(t *testing.T) {
		tools := MapOfTools{
			"golangci-lint": {
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil,
				Name:         "golangci-lint",
				Operations: map[OperationType]ToolOperation{
					OpFix: {
						App:               "",
						Scope:             "",
						Arity:             "",
						Granularity:       "",
						Globs:             nil,
						ExcludeGlobs:      nil,
						Priority:          0,
						Cache:             nil,
						InvalidateOn:      nil,
						InheritEnv:        nil,
						FailOn:            "",
						Input:             "",
						LSP:               nil,
						Output:            "",
						ManagedConfigRefs: nil,
						Args:              []string{"run", "--fix", "{cwd}/x", "{files}", "{file}", "{root}"},
						Env:               map[string]string{"GOLANGCI_LINT_CACHE": "{toolCache}"},
					},
				},
			},
		}
		if err := ValidateTools(tools, nil, nil); err != nil {
			t.Errorf("ValidateTools() = %v, want nil", err)
		}
	})

	t.Run("unsupported placeholder in args fails", func(t *testing.T) {
		tools := MapOfTools{
			"t": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					OpLint: {App: "", Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Args: []string{"--cache={toolcache}"}}, // wrong case
				},
			},
		}
		err := ValidateTools(tools, nil, nil)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !strings.Contains(err.Error(), "{toolcache}") || !strings.Contains(err.Error(), "args") {
			t.Errorf("error should name the bad placeholder and 'args', got: %v", err)
		}
	})

	t.Run("unsupported placeholder in env fails", func(t *testing.T) {
		tools := MapOfTools{
			"t": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					OpFix: {App: "", Args: nil, Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Env: map[string]string{"CACHE": "{cache}"}},
				},
			},
		}
		err := ValidateTools(tools, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "{cache}") {
			t.Errorf("expected error naming {cache}, got: %v", err)
		}
	})

	t.Run("args-only placeholder rejected in env", func(t *testing.T) {
		tools := MapOfTools{
			"t": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					OpFix: {App: "", Args: nil, Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Env: map[string]string{"F": "{file}"}},
				},
			},
		}
		err := ValidateTools(tools, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "{file}") {
			t.Errorf("expected {file} rejected in env, got: %v", err)
		}
	})

	t.Run("shell globs and go templates are not flagged", func(t *testing.T) {
		tools := MapOfTools{
			"t": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					OpLint: {
						App:               "",
						Scope:             "",
						Arity:             "",
						Granularity:       "",
						Globs:             nil,
						ExcludeGlobs:      nil,
						Priority:          0,
						Cache:             nil,
						InvalidateOn:      nil,
						InheritEnv:        nil,
						FailOn:            "",
						Input:             "",
						LSP:               nil,
						Output:            "",
						ManagedConfigRefs: nil,
						Args:              []string{"**/*.{js,ts}", "--format={{.Path}}", "{{Field}}"},
						Env:               map[string]string{"GLOB": "a.{go,mod}"},
					},
				},
			},
		}
		if err := ValidateTools(tools, nil, nil); err != nil {
			t.Errorf("globs/templates should not be flagged, got: %v", err)
		}
	})

	t.Run("valid input/output modes pass", func(t *testing.T) {
		tools := MapOfTools{
			"fmt": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					OpFix: {App: "", Args: nil, Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", LSP: nil, ManagedConfigRefs: nil, Input: ToolInputStdin, Output: ToolOutputStdout, Scope: ToolScopePerFile},
				},
			},
			"lint": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					OpLint: {App: "", Args: nil, Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", LSP: nil, ManagedConfigRefs: nil, Input: ToolInputFile, Output: ToolOutputInplace},
				},
			},
		}
		if err := ValidateTools(tools, nil, nil); err != nil {
			t.Errorf("valid input/output modes should pass, got: %v", err)
		}
	})

	t.Run("stdin/stdout without per-file scope fails", func(t *testing.T) {
		tools := MapOfTools{
			"fmt": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					// No scope → batched → formatting would silently no-op.
					OpFix: {App: "", Args: nil, Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", LSP: nil, ManagedConfigRefs: nil, Input: ToolInputStdin, Output: ToolOutputStdout},
				},
			},
		}
		err := ValidateTools(tools, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "require scope") {
			t.Errorf("expected scope requirement error, got: %v", err)
		}
	})

	t.Run("stdout with repository scope fails", func(t *testing.T) {
		tools := MapOfTools{
			"fmt": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					OpFix: {App: "", Args: nil, Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, ManagedConfigRefs: nil, Output: ToolOutputStdout, Scope: ToolScopeRepository},
				},
			},
		}
		err := ValidateTools(tools, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "require scope") {
			t.Errorf("expected scope requirement error, got: %v", err)
		}
	})

	t.Run("stdout per-file with a {files} list fails", func(t *testing.T) {
		// The stdin/stdout contract feeds one file per process. {files} infers
		// arity "many", which is one process for the whole list.
		tools := MapOfTools{
			"fmt": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					OpFix: {App: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, ManagedConfigRefs: nil, Output: ToolOutputStdout, Scope: ToolScopePerFile, Args: []string{"{files}"}},
				},
			},
		}
		err := ValidateTools(tools, nil, nil)
		if err == nil || !strings.Contains(err.Error(), `infer arity "many"`) {
			t.Errorf("expected arity incompatibility error, got: %v", err)
		}
	})

	t.Run("stdout output on a lint operation fails", func(t *testing.T) {
		tools := MapOfTools{
			"lint": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					// output:stdout rewrites files; never allowed on read-only lint.
					OpLint: {App: "", Args: nil, Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, ManagedConfigRefs: nil, Output: ToolOutputStdout, Scope: ToolScopePerFile},
				},
			},
		}
		err := ValidateTools(tools, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "only valid on the \"fix\" operation") {
			t.Errorf("expected fix-only error for stdout on lint, got: %v", err)
		}
	})

	t.Run("invalid input mode fails", func(t *testing.T) {
		tools := MapOfTools{
			"t": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					OpFix: {App: "", Args: nil, Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Input: ToolInputMode("pipe")},
				},
			},
		}
		err := ValidateTools(tools, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "invalid input mode") {
			t.Errorf("expected invalid input mode error, got: %v", err)
		}
	})

	t.Run("invalid output mode fails", func(t *testing.T) {
		tools := MapOfTools{
			"t": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					OpLint: {App: "", Args: nil, Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, ManagedConfigRefs: nil, Output: ToolOutputMode("file")},
				},
			},
		}
		err := ValidateTools(tools, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "invalid output mode") {
			t.Errorf("expected invalid output mode error, got: %v", err)
		}
	})

	t.Run("valid outputParser reference passes", func(t *testing.T) {
		tools := MapOfTools{
			"hadolint": {
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				Name:         "hadolint",
				OutputParser: &OutputParser{Module: "hadolint", Parser: "hadolint"},
				Operations: map[OperationType]ToolOperation{
					OpLint: {App: "", Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Args: []string{"{file}"}},
				},
			},
		}
		parsers := MapOfParsers{
			"hadolint": {OCI: nil, URL: "https://example.com/h.wasm", Hash: strings.Repeat("a", 64)},
		}
		if err := ValidateTools(tools, parsers, nil); err != nil {
			t.Errorf("ValidateTools() = %v, want nil", err)
		}
	})

	t.Run("dangling outputParser reference fails", func(t *testing.T) {
		tools := MapOfTools{
			"hadolint": {
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				Name:         "hadolint",
				OutputParser: &OutputParser{Module: "missing", Parser: "missing"},
				Operations: map[OperationType]ToolOperation{
					OpLint: {App: "", Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Args: []string{"{file}"}},
				},
			},
		}
		err := ValidateTools(tools, nil, nil)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !strings.Contains(err.Error(), "hadolint") || !strings.Contains(err.Error(), "missing") {
			t.Errorf("error should name the tool and the missing parser, got: %v", err)
		}
	})

	t.Run("empty outputParser is ignored", func(t *testing.T) {
		tools := MapOfTools{
			"t": {
				Name:         "",
				ProjectTypes: nil,
				Skip:         false,
				SkipReason:   "",
				OutputParser: nil, Operations: map[OperationType]ToolOperation{
					OpFix: {App: "", Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Priority: 0, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil, Args: []string{"{file}"}},
				},
			},
		}
		if err := ValidateTools(tools, nil, nil); err != nil {
			t.Errorf("ValidateTools() = %v, want nil", err)
		}
	})
}
