package managedconfig

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/datamitsu/datamitsu/internal/gitenv"
	"github.com/datamitsu/datamitsu/internal/repository"
)

func ensureRepositoryAIExclude(ctx context.Context, repoContext repository.Context) (bool, error) {
	switch repoContext.Kind {
	case repository.KindGit:
		return ensureAIExclude(ctx, repoContext.Root)
	case repository.KindJJ:
		if repoContext.GitBackendRoot == "" {
			return false, errors.New("jujutsu workspace has no Git backend root")
		}
		jjPath := filepath.Join(repoContext.GitBackendRoot, "info", "exclude")
		targets := []string{jjPath}
		if repoContext.GitWorktreeRoot == repoContext.Root && repoContext.GitWorktreeRoot != "" {
			gitPath, err := gitExcludePath(ctx, repoContext.GitWorktreeRoot)
			if err != nil {
				return false, err
			}
			targets = append(targets, gitPath)
		}
		seen := make(map[string]struct{}, len(targets))
		changed := false
		for _, path := range targets {
			path = filepath.Clean(path)
			if _, ok := seen[path]; ok {
				continue
			}
			seen[path] = struct{}{}
			updated, err := ensureExcludeAt(path, "Git exclude")
			changed = changed || updated
			if err != nil {
				return changed, err
			}
		}
		return changed, nil
	case repository.KindHg:
		return ensureHgAIExclude(repoContext.Root)
	default:
		return false, fmt.Errorf("cannot exclude managed AI files for repository kind %q", repoContext.Kind)
	}
}

func gitExcludePath(ctx context.Context, gitRoot string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--git-path", "info/exclude")
	cmd.Dir = gitRoot
	cmd.Env = gitenv.Environ()
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("resolve git exclude path: %w", err)
	}
	name := strings.TrimSpace(string(out))
	if name == "" {
		return "", errors.New("git returned an empty exclude path")
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(gitRoot, name)
	}
	return filepath.Clean(name), nil
}

func ensureExcludeAt(name, label string) (bool, error) {
	name = filepath.Clean(name)
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return false, fmt.Errorf("create %s directory: %w", label, err)
	}
	return updateAIManagedFile(name, label, os.Rename, func(current []byte) ([]byte, error) {
		updated := append([]byte(nil), current...)
		for _, pattern := range aiExcludePatterns() {
			if hasAnchoredPattern(current, pattern) {
				continue
			}
			if len(updated) > 0 && updated[len(updated)-1] != '\n' {
				updated = append(updated, '\n')
			}
			updated = append(updated, []byte("/"+pattern+"\n")...)
		}
		return updated, nil
	})
}

func aiExcludePatterns() []string {
	var patterns []string
	for _, root := range sortedAIKeys(aiRoots) {
		suffix := aiRoots[root]
		if suffix == "" {
			patterns = append(patterns, root+"/dm-*/")
		} else {
			patterns = append(patterns, root+"/dm-*"+suffix, root+"/.datamitsu-owned-dm-*"+suffix+".marker")
		}
	}
	return patterns
}

// ensureAIExclude adds stable excludes for datamitsu's generated AI files to
// the shared Git exclude file. It returns true only when it publishes a change.
func ensureAIExclude(ctx context.Context, gitRoot string) (bool, error) {
	name, err := gitExcludePath(ctx, gitRoot)
	if err != nil {
		return false, err
	}
	return ensureExcludeAt(name, "Git exclude")
}

func updateAIExclude(name string, rename func(string, string) error) (bool, error) {
	return updateAIManagedFile(name, "Git exclude", rename, func(current []byte) ([]byte, error) {
		updated := append([]byte(nil), current...)
		for _, pattern := range aiExcludePatterns() {
			if hasAnchoredPattern(current, pattern) {
				continue
			}
			if len(updated) > 0 && updated[len(updated)-1] != '\n' {
				updated = append(updated, '\n')
			}
			updated = append(updated, []byte("/"+pattern+"\n")...)
		}
		return updated, nil
	})
}

func updateAIManagedFile(name, label string, rename func(string, string) error, build func([]byte) ([]byte, error)) (bool, error) {
	lock, err := os.OpenFile(name+".lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, fmt.Errorf("lock %s: %w", label, err)
	}
	ownsLock := true
	defer func() {
		_ = lock.Close()
		if ownsLock {
			_ = os.Remove(name + ".lock")
		}
	}()

	info, err := os.Lstat(name)
	var current []byte
	mode := os.FileMode(0o644)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return false, fmt.Errorf("%s is not a regular file: %s", label, name)
		}
		mode = info.Mode().Perm()
		current, err = os.ReadFile(name)
		if err != nil {
			return false, fmt.Errorf("read %s: %w", label, err)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return false, fmt.Errorf("inspect %s: %w", label, err)
	}

	updated, err := build(current)
	if err != nil {
		return false, err
	}
	if bytes.Equal(current, updated) {
		return false, nil
	}
	if err := lock.Chmod(mode); err != nil {
		return false, fmt.Errorf("set %s permissions: %w", label, err)
	}
	if _, err := lock.Write(updated); err != nil {
		return false, fmt.Errorf("write %s lock: %w", label, err)
	}
	if err := lock.Sync(); err != nil {
		return false, fmt.Errorf("sync %s lock: %w", label, err)
	}
	if err := lock.Close(); err != nil {
		return false, fmt.Errorf("close %s lock: %w", label, err)
	}
	if err := rename(name+".lock", name); err != nil {
		return false, fmt.Errorf("publish %s: %w", label, err)
	}
	ownsLock = false
	return true, nil
}

func hasAnchoredPattern(data []byte, pattern string) bool {
	for len(data) > 0 {
		line, rest, _ := bytes.Cut(data, []byte{'\n'})
		data = rest
		if bytes.Equal(line, []byte("/"+pattern)) {
			return true
		}
	}
	return false
}
