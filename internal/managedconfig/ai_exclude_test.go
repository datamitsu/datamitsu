package managedconfig

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/datamitsu/datamitsu/internal/repository"
)

func TestEnsureAIExclude(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "init", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	path := filepath.Join(root, ".git", "info", "exclude")
	original := []byte("# existing\n/custom\n")
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := ensureAIExclude(context.Background(), root)
	if err != nil || !changed {
		t.Fatalf("ensureAIExclude() = %v, %v; want true, nil", changed, err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(got, original) {
		t.Fatalf("exclude contents lost existing bytes: %q", got)
	}
	for _, name := range []string{".agents/skills/dm-example/SKILL.md", ".codex/agents/dm-review.toml", ".codex/agents/.datamitsu-owned-dm-review.toml.marker"} {
		cmd := exec.Command("git", "-C", root, "check-ignore", "--", name)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("expected %s to be ignored: %v: %s", name, err, out)
		}
	}
	cmd := exec.Command("git", "-C", root, "check-ignore", "--", "dm-notes.md")
	if err := cmd.Run(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("expected root dm-notes.md not to be ignored: %v", err)
	}
	changed, err = ensureAIExclude(context.Background(), root)
	if err != nil || changed {
		t.Fatalf("second ensureAIExclude() = %v, %v; want false, nil", changed, err)
	}
}

func TestJJExcludesApplyToBackendAndColocatedGit(t *testing.T) {
	for _, colocated := range []bool{false, true} {
		t.Run(strconv.FormatBool(colocated), func(t *testing.T) {
			root := newAIGitFixture(t)
			backend := filepath.Join(t.TempDir(), "backend")
			if out, err := exec.Command("git", "init", "--bare", "-q", backend).CombinedOutput(); err != nil {
				t.Fatalf("git init backend: %v: %s", err, out)
			}
			repo := repository.Context{Root: root, Kind: repository.KindJJ, GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: backend, StatePath: ""}
			targets := []string{backend}
			if colocated {
				repo.GitRoot, repo.GitWorktreeRoot = root, root
				targets = append(targets, filepath.Join(root, ".git"))
			}
			changed, err := ensureRepositoryAIExclude(context.Background(), repo)
			if err != nil || !changed {
				t.Fatalf("ensureRepositoryAIExclude = %v, %v", changed, err)
			}
			for _, target := range targets {
				cmd := exec.Command("git", "--git-dir", target, "--work-tree", root, "check-ignore", "--no-index", "--", ".codex/agents/dm-review.toml")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("backend %s did not ignore generated profile: %v: %s", target, err, out)
				}
			}
			changed, err = ensureRepositoryAIExclude(context.Background(), repo)
			if err != nil || changed {
				t.Fatalf("repeat exclusion = %v, %v", changed, err)
			}
		})
	}
}

func TestJJExcludeFailurePreservesBackendBlocker(t *testing.T) {
	root := t.TempDir()
	backend := t.TempDir()
	repo := repository.Context{Root: root, Kind: repository.KindJJ, GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""}
	if changed, err := ensureRepositoryAIExclude(context.Background(), repo); err == nil || changed {
		t.Fatalf("missing backend = %v, %v", changed, err)
	}
	repo.GitBackendRoot = backend
	blocker := filepath.Join(backend, "info")
	if err := os.WriteFile(blocker, []byte("user file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := ensureRepositoryAIExclude(context.Background(), repo); err == nil || changed {
		t.Fatalf("blocked backend = %v, %v", changed, err)
	}
	if data, err := os.ReadFile(blocker); err != nil || string(data) != "user file" {
		t.Fatalf("backend blocker = %q, %v", data, err)
	}
}

// cspell:words hgrc
// cspell:words hgrc rootglob
func TestEnsureHgAIExcludeWithoutMercurialBinary(t *testing.T) {
	root := t.TempDir()
	hgDir := filepath.Join(root, ".hg")
	if err := os.Mkdir(hgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sharedConfig := filepath.Join(hgDir, "hgrc")
	userConfig := []byte("[ui]\nusername = user\n")
	if err := os.WriteFile(sharedConfig, userConfig, 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := ensureHgAIExclude(root)
	if err != nil || !changed {
		t.Fatalf("ensureHgAIExclude() = %v, %v; want true, nil", changed, err)
	}
	gotShared, err := os.ReadFile(sharedConfig)
	if err != nil || !bytes.Equal(gotShared, userConfig) {
		t.Fatalf("shared hgrc changed: %q, %v", gotShared, err)
	}
	localConfig, err := os.ReadFile(filepath.Join(hgDir, "hgrc-not-shared"))
	if err != nil || !bytes.Contains(localConfig, []byte("ignore.datamitsu = .hg/datamitsu-ai.ignore")) {
		t.Fatalf("local config = %q, %v; want managed ignore entry", localConfig, err)
	}
	ignoreFile, err := os.ReadFile(filepath.Join(hgDir, "datamitsu-ai.ignore"))
	if err != nil || !bytes.Contains(ignoreFile, []byte("syntax: rootglob\n")) || !bytes.Contains(ignoreFile, []byte(".codex/agents/dm-*.toml")) {
		t.Fatalf("ignore file = %q, %v; want Mercurial rootglob patterns", ignoreFile, err)
	}
	if changed, err := ensureHgAIExclude(root); err != nil || changed {
		t.Fatalf("second ensureHgAIExclude() = %v, %v; want false, nil", changed, err)
	}
}

func TestEnsureHgAIExcludeRejectsInvalidMetadata(t *testing.T) {
	if _, err := ensureHgAIExclude(t.TempDir()); err == nil {
		t.Fatal("ensureHgAIExclude() accepted a root without .hg metadata")
	}
	root := t.TempDir()
	marker := filepath.Join(root, ".hg")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureHgAIExclude(root); err == nil {
		t.Fatal("ensureHgAIExclude() accepted a non-directory .hg marker")
	}
}

// cspell:words hgrc
func TestReadHgHgrcSurfacesInspectionError(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readHgHgrc(filepath.Join(blocker, "hgrc")); err == nil {
		t.Fatal("readHgHgrc() ignored an inspection error")
	}
}

func TestReadHgHgrcRejectsNonRegularPaths(t *testing.T) {
	dir := t.TempDir()
	if _, err := readHgHgrc(dir); err == nil {
		t.Fatal("readHgHgrc() accepted a directory")
	}
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("[ui]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := readHgHgrc(link); err == nil {
		t.Fatal("readHgHgrc() followed a symlink")
	}
}

func TestEnsureHgAIExcludeRejectsUnsafeLocalConfig(t *testing.T) {
	root := t.TempDir()
	hgDir := filepath.Join(root, ".hg")
	if err := os.Mkdir(hgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "user-config")
	if err := os.WriteFile(target, []byte("[ui]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(hgDir, "hgrc-not-shared")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := ensureHgAIExclude(root); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("ensureHgAIExclude() error = %v; want unsafe local-config refusal", err)
	}
}

func TestEnsureHgAIExcludeAppendsToExistingLocalConfig(t *testing.T) {
	root := t.TempDir()
	hgDir := filepath.Join(root, ".hg")
	if err := os.Mkdir(hgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(hgDir, "hgrc-not-shared")
	original := []byte("[ui]\nusername = user")
	if err := os.WriteFile(configPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := ensureHgAIExclude(root)
	if err != nil || !changed {
		t.Fatalf("ensureHgAIExclude() = %v, %v; want true, nil", changed, err)
	}
	got, err := os.ReadFile(configPath)
	if err != nil || !bytes.HasPrefix(got, original) || !bytes.Contains(got, []byte("\n\n[ui]\nignore.datamitsu = .hg/datamitsu-ai.ignore\n")) {
		t.Fatalf("local config = %q, %v; want preserved content and new setting", got, err)
	}
}

func TestEnsureHgAIExcludeRejectsSharedConfigInspectionFailure(t *testing.T) {
	root := t.TempDir()
	hgDir := filepath.Join(root, ".hg")
	if err := os.Mkdir(hgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(hgDir, "hgrc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureHgAIExclude(root); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("ensureHgAIExclude() error = %v; want shared-config refusal", err)
	}
}

func TestEnsureHgAIExcludeReportsLocalConfigLock(t *testing.T) {
	root := t.TempDir()
	hgDir := filepath.Join(root, ".hg")
	if err := os.Mkdir(hgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hgDir, "hgrc-not-shared.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureHgAIExclude(root); err == nil || !strings.Contains(err.Error(), "lock Mercurial local config") {
		t.Fatalf("ensureHgAIExclude() error = %v; want local-config lock error", err)
	}
}

func TestEnsureHgAIExcludePreservesExistingManagedFiles(t *testing.T) {
	root := t.TempDir()
	hgDir := filepath.Join(root, ".hg")
	if err := os.Mkdir(hgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ignorePath := filepath.Join(hgDir, "datamitsu-ai.ignore")
	block := []byte("# datamitsu managed AI artifacts\nsyntax: rootglob\n" + strings.Join(aiExcludePatterns(), "\n") + "\n")
	if err := os.WriteFile(ignorePath, block, 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(hgDir, "hgrc-not-shared")
	if err := os.WriteFile(configPath, []byte("[ui]\nignore.datamitsu = .hg/datamitsu-ai.ignore\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := ensureHgAIExclude(root)
	if err != nil || changed {
		t.Fatalf("ensureHgAIExclude() = %v, %v; want no change", changed, err)
	}
}

func TestEnsureHgAIExcludeReportsLockedIgnoreFile(t *testing.T) {
	root := t.TempDir()
	hgDir := filepath.Join(root, ".hg")
	if err := os.Mkdir(hgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(hgDir, "datamitsu-ai.ignore.lock")
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureHgAIExclude(root); err == nil {
		t.Fatal("ensureHgAIExclude() ignored an existing ignore-file lock")
	}
}

func TestEnsureHgAIExcludeRejectsConflictingIgnore(t *testing.T) {
	root := t.TempDir()
	hgDir := filepath.Join(root, ".hg")
	if err := os.Mkdir(hgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(hgDir, "hgrc")
	if err := os.WriteFile(configPath, []byte("[ui]\nignore.datamitsu = .hg/other.ignore\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureHgAIExclude(root); err == nil || !strings.Contains(err.Error(), "already points") {
		t.Fatalf("ensureHgAIExclude() error = %v; want conflicting ignore refusal", err)
	}
}

func TestHgAISettingIgnoresOtherSectionsAndComments(t *testing.T) {
	data := []byte("[paths]\nignore.datamitsu = other\n; comment\n[ui]\n# comment\nignore.datamitsu = .hg/datamitsu-ai.ignore\nignore.datamitsu = .hg/datamitsu-ai.ignore\n")
	got, found, err := hgAISetting(data)
	if err != nil || !found || got != ".hg/datamitsu-ai.ignore" {
		t.Fatalf("hgAISetting() = %q, %v, %v; want configured UI path", got, found, err)
	}
}

func TestHgAISettingRejectsConflictingValues(t *testing.T) {
	data := []byte("[ui]\nignore.datamitsu = .hg/one\nignore.datamitsu = .hg/two\n")
	if _, _, err := hgAISetting(data); err == nil {
		t.Fatal("hgAISetting() accepted conflicting values")
	}
}

// cspell:words hgrc
func TestEnsureHgAIExcludeUsesNotSharedConfig(t *testing.T) {
	if _, err := exec.LookPath("hg"); err != nil {
		t.Skip("hg is not available")
	}
	source := t.TempDir()
	if out, err := exec.Command("hg", "init", source).CombinedOutput(); err != nil {
		t.Fatalf("hg init: %v: %s", err, out)
	}
	sharedConfig := filepath.Join(source, ".hg", "hgrc")
	userConfig := []byte("[ui]\nusername = user\n")
	if err := os.WriteFile(sharedConfig, userConfig, 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := ensureHgAIExclude(source); err != nil || !changed {
		t.Fatalf("ensureHgAIExclude(source) = %v, %v; want true, nil", changed, err)
	}
	gotShared, err := os.ReadFile(sharedConfig)
	if err != nil || !bytes.Equal(gotShared, userConfig) {
		t.Fatalf("shared hgrc changed: %q, %v", gotShared, err)
	}
	notSharedConfig := filepath.Join(source, ".hg", "hgrc-not-shared")
	gotLocal, err := os.ReadFile(notSharedConfig)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(gotLocal, []byte("ignore.datamitsu = .hg/datamitsu-ai.ignore")) {
		t.Fatalf("local config has no managed ignore entry: %q", gotLocal)
	}
	if changed, err := ensureHgAIExclude(source); err != nil || changed {
		t.Fatalf("second ensureHgAIExclude(source) = %v, %v; want false, nil", changed, err)
	}

	share := t.TempDir()
	if out, err := exec.Command("hg", "--config", "extensions.share=", "share", source, share).CombinedOutput(); err != nil {
		t.Fatalf("hg share: %v: %s", err, out)
	}
	sharedLocal := filepath.Join(share, ".hg", "hgrc-not-shared")
	if _, err := os.Stat(sharedLocal); !os.IsNotExist(err) {
		t.Fatalf("fresh share has hgrc-not-shared: %v", err)
	}
	cmd := exec.Command("hg", "--cwd", share, "config", "ui.ignore.datamitsu")
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("fresh share inherited generated ignore config: %q", output)
	}
	if changed, err := ensureHgAIExclude(share); err != nil || !changed {
		t.Fatalf("ensureHgAIExclude(share) = %v, %v; want true, nil", changed, err)
	}
	if changed, err := ensureHgAIExclude(share); err != nil || changed {
		t.Fatalf("second ensureHgAIExclude(share) = %v, %v; want false, nil", changed, err)
	}
	cmd = exec.Command("hg", "--cwd", share, "config", "ui.ignore.datamitsu")
	if output, err := cmd.CombinedOutput(); err != nil || string(bytes.TrimSpace(output)) != ".hg/datamitsu-ai.ignore" {
		t.Fatalf("share's local ignore config = %q, %v", output, err)
	}
}

func TestEnsureAIExcludeRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "init", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	target := filepath.Join(root, "exclude")
	if err := os.WriteFile(target, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".git", "info", "exclude")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if changed, err := ensureAIExclude(context.Background(), root); err == nil || changed {
		t.Fatalf("ensureAIExclude() = %v, %v; want false, error", changed, err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "keep\n" {
		t.Fatalf("symlink target changed: %q, %v", got, err)
	}
}

func TestUpdateAIExcludePreservesPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exclude")
	if err := os.WriteFile(path, []byte("/existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := updateAIExclude(path, os.Rename); err != nil || !changed {
		t.Fatalf("update exclude: changed=%v, err=%v", changed, err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Mode().Perm() != before.Mode().Perm() {
		t.Fatalf("permissions changed: %o -> %o", before.Mode().Perm(), after.Mode().Perm())
	}
}

func TestUpdateAIExcludePreservesSuccessorLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exclude")
	changed, err := updateAIExclude(path, func(src, dst string) error {
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		next, err := os.OpenFile(src, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		return next.Close()
	})
	if err != nil || !changed {
		t.Fatalf("publish exclude: changed=%v, err=%v", changed, err)
	}
	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatalf("successor lock did not survive publication cleanup: %v", err)
	}
}

func TestMercurialContentBuildersValidateAndAppend(t *testing.T) {
	block := []byte("managed\n")
	gotIgnore := appendHgAIExclude([]byte("user"), block)
	if string(gotIgnore) != "user\nmanaged\n" {
		t.Fatalf("appendHgAIExclude() = %q; want preserved content and separator", gotIgnore)
	}
	if gotIgnore := appendHgAIExclude(gotIgnore, block); string(gotIgnore) != "user\nmanaged\n" {
		t.Fatalf("appendHgAIExclude() duplicated its block: %q", gotIgnore)
	}

	entry := "ignore.datamitsu = .hg/datamitsu-ai.ignore"
	updated, err := appendHgAISetting([]byte("[ui]\nusername = user"), entry)
	if err != nil || !bytes.Contains(updated, []byte("username = user\n\n[ui]\n"+entry+"\n")) {
		t.Fatalf("appendHgAISetting() = %q, %v; want retained settings and managed entry", updated, err)
	}
	for _, current := range [][]byte{
		[]byte("[ui]\nignore.datamitsu = .hg/other.ignore\n"),
		[]byte("[ui]\nignore.datamitsu = .hg/one\nignore.datamitsu = .hg/two\n"),
	} {
		if _, err := appendHgAISetting(current, entry); err == nil {
			t.Errorf("appendHgAISetting(%q) accepted a conflicting setting", current)
		}
	}
}

// cspell:words hgrc rootglob
func TestEnsureHgAIExcludePreservesPartialIgnoreFile(t *testing.T) {
	root := t.TempDir()
	hgDir := filepath.Join(root, ".hg")
	if err := os.Mkdir(hgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ignorePath := filepath.Join(hgDir, "datamitsu-ai.ignore")
	original := []byte("user pattern")
	if err := os.WriteFile(ignorePath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureHgAIExclude(root); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(ignorePath)
	if err != nil || !bytes.HasPrefix(got, append(append([]byte(nil), original...), '\n')) || !bytes.Contains(got, []byte("syntax: rootglob\n")) {
		t.Fatalf("ignore file = %q, %v; want original bytes, newline, and managed patterns", got, err)
	}
}

// cspell:words hgrc
func TestEnsureHgAIExcludeRejectsConflictingSharedValues(t *testing.T) {
	root := t.TempDir()
	hgDir := filepath.Join(root, ".hg")
	if err := os.Mkdir(hgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(hgDir, "hgrc")
	data := []byte("[ui]\nignore.datamitsu = .hg/one\nignore.datamitsu = .hg/two\n")
	if err := os.WriteFile(shared, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureHgAIExclude(root); err == nil || !strings.Contains(err.Error(), "conflicting local values") {
		t.Fatalf("ensureHgAIExclude() error = %v; want conflicting shared settings", err)
	}
	if _, err := os.Stat(filepath.Join(hgDir, "datamitsu-ai.ignore")); !os.IsNotExist(err) {
		t.Fatalf("ignore file exists after shared-config refusal: %v", err)
	}
}

func TestReadHgHgrcReportsPermissionError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hgrc")
	if err := os.WriteFile(path, []byte("[ui]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := readHgHgrc(path); err == nil {
		t.Skip("filesystem permits reads despite zero mode")
	}
}

// cspell:words hgrc
func TestEnsureHgAIExcludeSeparatesPartialIgnoreFile(t *testing.T) {
	root := t.TempDir()
	hgDir := filepath.Join(root, ".hg")
	if err := os.Mkdir(hgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ignore := filepath.Join(hgDir, "datamitsu-ai.ignore")
	if err := os.WriteFile(ignore, []byte("user pattern"), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, err := ensureHgAIExclude(root); err != nil || !changed {
		t.Fatalf("ensureHgAIExclude() = %v, %v; want true, nil", changed, err)
	}
	got, err := os.ReadFile(ignore)
	if err != nil || !bytes.HasPrefix(got, []byte("user pattern\n")) || !bytes.Contains(got, []byte("syntax: rootglob\n")) {
		t.Fatalf("ignore file = %q, %v; want user rule, separator, and managed block", got, err)
	}
}
