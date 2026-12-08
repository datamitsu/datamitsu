package traverser

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/datamitsu/datamitsu/internal/repository"
)

func TestNewGitIgnore(t *testing.T) {
	root := "/tmp/test"
	gi := NewGitIgnore(root)

	if gi == nil {
		t.Fatal("NewGitIgnore() returned nil")
	}

	if gi.root != root {
		t.Errorf("root = %q, want %q", gi.root, root)
	}

	if gi.isCompiled {
		t.Error("isCompiled should be false initially")
	}
}

func TestNewGitIgnoreAppliesRepoExcludeFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	home := t.TempDir()
	configHome := filepath.Join(home, ".config")
	if err := os.MkdirAll(filepath.Join(configHome, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The global excludes file lives at git's default location and is also
	// named explicitly, so either resolution path finds the same test-local file.
	globalExcludes := filepath.Join(configHome, "git", "ignore")
	if err := os.WriteFile(globalExcludes, []byte("*.global\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitConfig := filepath.Join(home, ".gitconfig")
	if err := os.WriteFile(gitConfig, []byte("[core]\n\texcludesFile = "+filepath.ToSlash(globalExcludes)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("GIT_CONFIG_GLOBAL", gitConfig)
	// cspell:words NOSYSTEM
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	root := t.TempDir()
	cmd := exec.Command("git", "init", "-q", root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	infoDir := filepath.Join(root, ".git", "info")
	if err := os.MkdirAll(infoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(infoDir, "exclude"), []byte("*.local\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	matcher := NewGitIgnore(root)
	if matcher.repoContext.Kind != repository.KindGit {
		t.Fatalf("NewGitIgnore() kind = %q, want %q", matcher.repoContext.Kind, repository.KindGit)
	}
	if err := matcher.CollectRules(context.Background(), root); err != nil {
		t.Fatalf("CollectRules() error = %v", err)
	}
	if err := matcher.Compile(); err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	for _, path := range []string{"a.global", "nested/b.global", "a.local", "nested/b.local"} {
		if !matcher.IsIgnored(path, false) {
			t.Errorf("IsIgnored(%q) = false, want true", path)
		}
	}
	if matcher.IsIgnored("a.txt", false) {
		t.Error("IsIgnored(\"a.txt\") = true, want false")
	}
}

func TestAddGitIgnoreFile(t *testing.T) {
	gi := NewGitIgnore("/tmp/test")

	content := []byte("*.log\n")
	absPath := "/tmp/test/.gitignore"

	gi.AddGitIgnoreFile(absPath, content)

	if len(gi.list) != 1 {
		t.Errorf("len(list) = %d, want 1", len(gi.list))
	}

	if gi.list[0].absPath != absPath {
		t.Errorf("absPath = %q, want %q", gi.list[0].absPath, absPath)
	}

	if string(gi.list[0].content) != string(content) {
		t.Errorf("content = %q, want %q", string(gi.list[0].content), string(content))
	}
}

func TestAddGitIgnoreFilePanicsWhenCompiled(t *testing.T) {
	gi := NewGitIgnore("/tmp/test")
	gi.isCompiled = true

	defer func() {
		if r := recover(); r == nil {
			t.Error("AddGitIgnoreFile() should panic when already compiled")
		}
	}()

	gi.AddGitIgnoreFile("/tmp/.gitignore", []byte("test"))
}

func TestCompile(t *testing.T) {
	tmpDir := t.TempDir()
	gi := NewGitIgnore(tmpDir)

	content := []byte("*.log\nnode_modules/\n# comment\n")
	gitignorePath := filepath.Join(tmpDir, ".gitignore")

	gi.AddGitIgnoreFile(gitignorePath, content)

	err := gi.Compile()
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}

	if !gi.isCompiled {
		t.Error("isCompiled should be true after Compile()")
	}

	if len(gi.patterns) != 2 {
		t.Errorf("len(patterns) = %d, want 2", len(gi.patterns))
	}
}

func TestCountPatterns(t *testing.T) {
	tmpDir := t.TempDir()
	gi := NewGitIgnore(tmpDir)

	t.Run("not compiled", func(t *testing.T) {
		_, err := gi.CountPatterns()
		if err == nil {
			t.Error("CountPatterns() should return error when not compiled")
		}
	})

	t.Run("compiled", func(t *testing.T) {
		content := []byte("*.log\nnode_modules/\n")
		gitignorePath := filepath.Join(tmpDir, ".gitignore")
		gi.AddGitIgnoreFile(gitignorePath, content)
		_ = gi.Compile()

		count, err := gi.CountPatterns()
		if err != nil {
			t.Fatalf("CountPatterns() error = %v", err)
		}

		if count != 2 {
			t.Errorf("count = %d, want 2", count)
		}
	})
}

func TestIsIgnored(t *testing.T) {
	tmpDir := t.TempDir()
	gi := NewGitIgnore(tmpDir)

	content := []byte("*.log\nnode_modules/\nbuild/\n")
	gitignorePath := filepath.Join(tmpDir, ".gitignore")
	gi.AddGitIgnoreFile(gitignorePath, content)
	_ = gi.Compile()

	tests := []struct {
		name     string
		path     string
		isDir    bool
		expected bool
	}{
		{
			name:     "ignored log file",
			path:     "test.log",
			isDir:    false,
			expected: true,
		},
		{
			name:     "not ignored txt file",
			path:     "test.txt",
			isDir:    false,
			expected: false,
		},
		{
			name:     "ignored node_modules dir",
			path:     "node_modules",
			isDir:    true,
			expected: true,
		},
		{
			name:     "ignored build dir",
			path:     "build",
			isDir:    true,
			expected: true,
		},
		{
			name:     "not ignored src dir",
			path:     "src",
			isDir:    true,
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := gi.IsIgnored(tt.path, tt.isDir)
			if result != tt.expected {
				t.Errorf("IsIgnored(%q, %v) = %v, want %v", tt.path, tt.isDir, result, tt.expected)
			}
		})
	}
}

func TestIsIgnoredPanicsWhenNotCompiled(t *testing.T) {
	gi := NewGitIgnore("/tmp/test")

	defer func() {
		if r := recover(); r == nil {
			t.Error("IsIgnored() should panic when not compiled")
		}
	}()

	gi.IsIgnored("test.txt", false)
}

func TestIsIgnoredWithAbsolutePath(t *testing.T) {
	tmpDir := t.TempDir()
	gi := NewGitIgnore(tmpDir)

	content := []byte("*.log\n")
	gitignorePath := filepath.Join(tmpDir, ".gitignore")
	gi.AddGitIgnoreFile(gitignorePath, content)
	_ = gi.Compile()

	absPath := filepath.Join(tmpDir, "test.log")
	result := gi.IsIgnored(absPath, false)

	if !result {
		t.Error("IsIgnored() should work with absolute paths")
	}
}

func TestClone(t *testing.T) {
	tmpDir := t.TempDir()
	gi := NewGitIgnore(tmpDir)

	content := []byte("*.log\n")
	gitignorePath := filepath.Join(tmpDir, ".gitignore")
	gi.AddGitIgnoreFile(gitignorePath, content)

	cloned := gi.Clone()

	if cloned.root != gi.root {
		t.Errorf("cloned root = %q, want %q", cloned.root, gi.root)
	}

	if len(cloned.list) != len(gi.list) {
		t.Errorf("len(cloned.list) = %d, want %d", len(cloned.list), len(gi.list))
	}

	if cloned.isCompiled {
		t.Error("cloned should not be compiled")
	}
}

func TestCollectRules(t *testing.T) {
	tmpDir := t.TempDir()

	rootGitignore := filepath.Join(tmpDir, ".gitignore")
	_ = os.WriteFile(rootGitignore, []byte("*.log\n"), 0o644)

	subdir := filepath.Join(tmpDir, "subdir")
	_ = os.MkdirAll(subdir, 0o755)
	subdirGitignore := filepath.Join(subdir, ".gitignore")
	_ = os.WriteFile(subdirGitignore, []byte("*.tmp\n"), 0o644)

	gi := NewGitIgnore(tmpDir)
	ctx := context.Background()

	err := gi.CollectRules(ctx, subdir)
	if err != nil {
		t.Fatalf("CollectRules() error = %v", err)
	}

	if len(gi.list) < 2 {
		t.Errorf("len(list) = %d, want at least 2", len(gi.list))
	}
}

func TestCollectRulesPanicsWhenCompiled(t *testing.T) {
	gi := NewGitIgnore("/tmp/test")
	gi.isCompiled = true
	ctx := context.Background()

	defer func() {
		if r := recover(); r == nil {
			t.Error("CollectRules() should panic when already compiled")
		}
	}()

	_ = gi.CollectRules(ctx, "/tmp/test")
}

func TestCollectRulesTargetOutsideRoot(t *testing.T) {
	tmpDir := t.TempDir()
	gi := NewGitIgnore(tmpDir)
	ctx := context.Background()

	err := gi.CollectRules(ctx, "/some/other/path")
	if err != nil {
		t.Fatalf("CollectRules() error = %v", err)
	}

	if len(gi.list) != 0 {
		t.Error("list should be empty when target is outside root")
	}
}

func TestIsIgnoredEmptyPatterns(t *testing.T) {
	tmpDir := t.TempDir()
	gi := NewGitIgnore(tmpDir)
	_ = gi.Compile()

	result := gi.IsIgnored("test.txt", false)
	if result {
		t.Error("IsIgnored() should return false when no patterns")
	}
}

func TestCompileWithSubdirectoryGitignore(t *testing.T) {
	tmpDir := t.TempDir()
	subdir := filepath.Join(tmpDir, "a", "b")
	_ = os.MkdirAll(subdir, 0o755)

	gi := NewGitIgnore(tmpDir)

	subdirGitignore := filepath.Join(subdir, ".gitignore")
	content := []byte("*.test\n")
	gi.AddGitIgnoreFile(subdirGitignore, content)

	err := gi.Compile()
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}

	if len(gi.patterns) != 1 {
		t.Errorf("len(patterns) = %d, want 1", len(gi.patterns))
	}
}

func TestCollectMercurialIgnoredPathsWithoutHgBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := t.TempDir()
	writeFakeHg(t, "printf 'I ignored\\000I nested/file\\000M modified\\000I .\\000'")
	matcher := NewGitIgnore(root)
	matcher.repoContext = repository.Context{Root: root, Kind: repository.KindHg, GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""}
	if err := matcher.CollectRules(context.Background(), root); err != nil {
		t.Fatalf("CollectRules() error = %v", err)
	}
	if err := matcher.Compile(); err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	for _, path := range []string{"ignored", "nested/file"} {
		if !matcher.IsIgnored(path, false) {
			t.Errorf("IsIgnored(%q) = false, want true", path)
		}
	}
	for _, path := range []string{"modified", "."} {
		if matcher.IsIgnored(path, false) {
			t.Errorf("IsIgnored(%q) = true, want false", path)
		}
	}
	clone := matcher.Clone()
	if err := clone.Compile(); err != nil {
		t.Fatal(err)
	}
	if !clone.IsIgnored("nested/file", false) {
		t.Error("Clone() lost the Mercurial ignored paths")
	}
}

func TestCollectMercurialIgnoredPathsReportsCommandFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := t.TempDir()
	writeFakeHg(t, "exit 1")
	matcher := NewGitIgnore(root)
	matcher.repoContext = repository.Context{Root: root, Kind: repository.KindHg, GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""}
	if err := matcher.CollectRules(context.Background(), root); err == nil || !strings.Contains(err.Error(), "list Mercurial ignored paths") {
		t.Fatalf("CollectRules() error = %v, want Mercurial command failure", err)
	}
}

func writeFakeHg(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "hg")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestNewBuildsMatcherForSelectedGitRoot(t *testing.T) {
	root := initRepo(t)
	target := filepath.Join(root, "packages", "app")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("generated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := New(context.Background(), target)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	target = filepath.Join(root, "packages", "app")
	if got.rootPath != root || got.cwdPath != target || !got.git.isCompiled || !got.git.IsIgnored("generated", false) {
		t.Fatalf("New() = root %q, cwd %q, compiled %v, ignored %v", got.rootPath, got.cwdPath, got.git.isCompiled, got.git.IsIgnored("generated", false))
	}
	if err := got.Walk(context.Background()); err != nil {
		t.Fatalf("Walk() error = %v", err)
	}
}

func TestNewRejectsDirectoryOutsideRepository(t *testing.T) {
	if _, err := New(context.Background(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "no repository root found") {
		t.Fatalf("New() error = %v, want no-repository error", err)
	}
}

func TestNewRepositoryIgnoreCompilesForGit(t *testing.T) {
	root := initRepo(t)
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("generated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	matcher, err := NewRepositoryIgnore(context.Background(), root, root)
	if err != nil {
		t.Fatalf("NewRepositoryIgnore() error = %v", err)
	}
	if !matcher.IsIgnored("generated", false) {
		t.Error("NewRepositoryIgnore() did not apply the root .gitignore")
	}
}

func TestNewRepositoryIgnoreReportsMercurialFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	tests := []struct {
		name   string
		script string
		want   string
	}{
		{
			name:   "root resolution",
			script: "exit 1",
			want:   "resolve Mercurial working-copy root",
		},
		{
			name:   "ignored paths",
			script: `if [ "$3" = root ]; then printf '%s\n' "$2"; else exit 1; fi`,
			want:   "list Mercurial ignored paths",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, ".hg"), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFakeHg(t, tt.script)
			if _, err := NewRepositoryIgnore(context.Background(), root, root); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("NewRepositoryIgnore() error = %v; want %q", err, tt.want)
			}
		})
	}
}

func TestNewReportsMercurialIgnoreFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake hg command uses a POSIX shell")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".hg"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	hg := filepath.Join(dir, "hg")
	script := "#!/bin/sh\nif [ \"$3\" = root ]; then printf '%s\\n' \"$2\"; else exit 1; fi\n"
	if err := os.WriteFile(hg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := New(context.Background(), root); err == nil || !strings.Contains(err.Error(), "list Mercurial ignored paths") {
		t.Fatalf("New() error = %v; want Mercurial ignore failure", err)
	}
}
