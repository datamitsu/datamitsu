// Package repository resolves the project working-copy root and its VCS identity.
package repository

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Kind identifies the VCS that owns the selected project workspace.
type Kind string

const (
	// KindGit identifies a Git working tree.
	KindGit Kind = "git"
	// KindJJ identifies a Git-backed Jujutsu workspace.
	KindJJ Kind = "jj"
	// KindHg identifies a Mercurial working copy.
	KindHg Kind = "hg"
)

// ErrGitRootResolution marks failures in the selected Git workspace resolver.
var ErrGitRootResolution = errors.New("git root resolution")

// GitRootResolver resolves Git's existing topmost-superproject root contract.
type GitRootResolver func(context.Context, string) (string, error)

// Context separates the selected project root from any Git workspace in scope.
type Context struct {
	Root            string
	Kind            Kind
	GitRoot         string
	GitWorktreeRoot string
	GitBackendRoot  string
	StatePath       string
}

// Resolve chooses the nearest working-copy boundary before invoking its VCS.
func Resolve(ctx context.Context, cwd string, gitRootResolver GitRootResolver) (Context, error) {
	cwd, err := filepath.Abs(cwd)
	if err != nil {
		return Context{}, fmt.Errorf("resolve working directory: %w", err)
	}
	cwd = physicalPath(cwd)
	selected, gitMarker, err := nearestMarker(cwd)
	if err != nil {
		return Context{}, err
	}
	if selected.root == "" {
		return Context{Root: "", Kind: "", GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""}, nil
	}

	switch selected.kind {
	case KindJJ:
		if err := requireDirectoryMarker(selected.root, ".jj"); err != nil {
			return Context{}, err
		}
		root, err := runRoot(ctx, "jj", "--repository", selected.root, "root", "--ignore-working-copy")
		if err != nil {
			return Context{}, fmt.Errorf("resolve Jujutsu workspace root: %w", err)
		}
		backend, err := runRoot(ctx, "jj", "--repository", selected.root, "git", "root", "--ignore-working-copy")
		if err != nil {
			return Context{}, fmt.Errorf("unsupported Jujutsu backend: datamitsu requires a Git-backed workspace: %w", err)
		}
		root = physicalPath(root)
		result := Context{
			Root:            root,
			Kind:            KindJJ,
			GitRoot:         "",
			GitWorktreeRoot: "",
			GitBackendRoot:  physicalPath(backend),
			StatePath:       filepath.Join(root, ".jj", "working_copy", "checkout"),
		}
		if gitMarker == selected.root {
			result.GitRoot, err = resolveGit(ctx, selected.root, gitRootResolver)
			if err != nil {
				return Context{}, fmt.Errorf("resolve colocated Git root: %w", err)
			}
			result.GitWorktreeRoot = selected.root
		}
		return result, nil
	case KindHg:
		if err := requireDirectoryMarker(selected.root, ".hg"); err != nil {
			return Context{}, err
		}
		root, err := runRoot(ctx, "hg", "--repository", selected.root, "root")
		if err != nil {
			return Context{}, fmt.Errorf("resolve Mercurial working-copy root: %w", err)
		}
		root = physicalPath(root)
		result := Context{Root: root, Kind: KindHg, GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: filepath.Join(root, ".hg", "branch")}
		if gitMarker == selected.root {
			result.GitRoot, err = resolveGit(ctx, selected.root, gitRootResolver)
			if err != nil {
				return Context{}, fmt.Errorf("resolve Git root at Mercurial working copy: %w", err)
			}
			result.GitWorktreeRoot = selected.root
		}
		return result, nil
	case KindGit:
		root, err := resolveGit(ctx, selected.root, gitRootResolver)
		if err != nil {
			return Context{}, fmt.Errorf("%w: %w", ErrGitRootResolution, err)
		}
		return Context{Root: root, Kind: KindGit, GitRoot: root, GitWorktreeRoot: gitMarker, GitBackendRoot: "", StatePath: ""}, nil
	default:
		return Context{}, fmt.Errorf("unknown repository kind %q", selected.kind)
	}
}

type marker struct {
	kind  Kind
	root  string
	depth int
}

func nearestMarker(cwd string) (marker, string, error) {
	var candidates [3]marker
	var found [3]bool
	var failures []marker
	names := []string{".jj", ".hg", ".git"}
	kinds := []Kind{KindJJ, KindHg, KindGit}
	for dir, depth := cwd, 0; ; dir, depth = filepath.Dir(dir), depth+1 {
		for i, name := range names {
			if found[i] {
				continue
			}
			_, err := os.Lstat(filepath.Join(dir, name))
			if err == nil {
				candidates[i] = marker{kind: kinds[i], root: dir, depth: depth}
				found[i] = true
			} else if !errors.Is(err, os.ErrNotExist) {
				failures = append(failures, marker{kind: kinds[i], root: filepath.Join(dir, name), depth: depth})
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
	}

	var selected marker
	for i, candidate := range candidates {
		if found[i] && (selected.root == "" || candidate.depth < selected.depth || (candidate.depth == selected.depth && kindOrder(candidate.kind) < kindOrder(selected.kind))) {
			selected = candidate
		}
	}
	for _, failure := range failures {
		if selected.root == "" || failure.depth < selected.depth || (failure.depth == selected.depth && kindOrder(failure.kind) < kindOrder(selected.kind)) {
			return marker{}, "", fmt.Errorf("inspect repository marker %s: inaccessible", failure.root)
		}
	}
	if !found[2] {
		return selected, "", nil
	}
	return selected, candidates[2].root, nil
}

func kindOrder(kind Kind) int {
	switch kind {
	case KindJJ:
		return 0
	case KindHg:
		return 1
	case KindGit:
		return 2
	default:
		return 3
	}
}

func requireDirectoryMarker(root, name string) error {
	info, err := os.Lstat(filepath.Join(root, name))
	if err != nil {
		return fmt.Errorf("inspect repository marker %s: %w", filepath.Join(root, name), err)
	}
	if !info.IsDir() {
		return fmt.Errorf("repository marker %s is not a directory", filepath.Join(root, name))
	}
	return nil
}

func resolveGit(ctx context.Context, cwd string, resolve GitRootResolver) (string, error) {
	if resolve == nil {
		return "", errors.New("git root resolver is unavailable")
	}
	root, err := resolve(ctx, cwd)
	if err != nil {
		return "", err
	}
	return physicalPath(root), nil
}

func runRoot(ctx context.Context, binary string, args ...string) (string, error) {
	// The caller selects only the configured VCS executables.
	// #nosec G204 -- binary is constrained by the repository kind switch.
	cmd := exec.CommandContext(ctx, binary, args...)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s: %w", binary, err)
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return "", fmt.Errorf("%s returned an empty root", binary)
	}
	return root, nil
}

func physicalPath(path string) string {
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if physical, err := filepath.EvalSymlinks(abs); err == nil {
		return physical
	}
	return filepath.Clean(abs)
}
