// Package repository resolves the project working-copy root and its VCS identity.
package repository

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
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

// runProvider runs a Jujutsu or Mercurial root query. It is a variable so tests
// can observe whether, and how, a provider is invoked.
var runProvider = runRoot

// Resolve chooses the nearest working-copy boundary before invoking its VCS.
//
// The marker walk (see Probe.Nearest) never leaves the filesystem cwd is on and
// never climbs past a marker it cannot read. A Jujutsu or Mercurial workspace is
// handed to its VCS only after Probe.CheckWorkspace accepts it, and the root the
// VCS reports must be the marker directory itself.
//
// Git keeps its own rules. The resolver is asked from the physical cwd, so git's
// discovery and safe.directory decide, and its topmost-superproject answer
// stands. When that answer climbed out of a submodule, the superproject root —
// that exact directory, nothing above it — is classified, so a plain submodule
// of a colocated Jujutsu or Mercurial superproject gets exactly the context
// resolving at the superproject would give. A nested repository git reports as
// its own root stays an independent Git workspace.
func Resolve(ctx context.Context, cwd string, gitRootResolver GitRootResolver) (Context, error) {
	return resolve(ctx, cwd, gitRootResolver, SystemProbe())
}

func resolve(ctx context.Context, cwd string, gitRootResolver GitRootResolver, probe Probe) (Context, error) {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return Context{}, fmt.Errorf("resolve working directory: %w", err)
	}
	cwd = physicalPath(abs)
	selected, err := probe.Nearest(cwd)
	if err != nil {
		return Context{}, err
	}
	gitFromCwd := func() (string, error) {
		return resolveGit(ctx, cwd, gitRootResolver)
	}

	switch selected.Kind {
	case "":
		return Context{Root: "", Kind: "", GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""}, nil
	case KindJJ, KindHg:
		return resolveWorkspace(ctx, probe, selected, gitFromCwd)
	case KindGit:
		return resolveGitWorkspace(ctx, probe, cwd, selected, gitFromCwd)
	default:
		return Context{}, fmt.Errorf("unknown repository kind %q", selected.Kind)
	}
}

// resolveGitWorkspace answers for a nearest Git marker. Git's root is
// authoritative; only when it lies strictly above the nearest marker — a climb
// out of a submodule — is that exact root classified for a colocated Jujutsu or
// Mercurial workspace.
func resolveGitWorkspace(ctx context.Context, probe Probe, cwd string, selected Marker, gitRoot func() (string, error)) (Context, error) {
	root, err := gitRoot()
	if err != nil {
		return Context{}, fmt.Errorf("%w: %w", ErrGitRootResolution, err)
	}
	if containsStrictly(root, selected.Root) {
		top, err := probe.SuperprojectMarker(cwd, root)
		if err != nil {
			return Context{}, err
		}
		if top.Kind == KindJJ || top.Kind == KindHg {
			// root is already the topmost superproject, so it is the Git root
			// resolving there would report too.
			return resolveWorkspace(ctx, probe, top, func() (string, error) { return root, nil })
		}
	}
	return Context{Root: root, Kind: KindGit, GitRoot: root, GitWorktreeRoot: selected.Root, GitBackendRoot: "", StatePath: ""}, nil
}

// resolveWorkspace resolves a Jujutsu or Mercurial workspace at exactly m.Root.
func resolveWorkspace(ctx context.Context, probe Probe, m Marker, gitRoot func() (string, error)) (Context, error) {
	if err := probe.CheckWorkspace(m); err != nil {
		return Context{}, err
	}
	switch m.Kind {
	case KindJJ:
		if err := verifyProviderRoot(ctx, m, "Jujutsu workspace", "jj", "--repository", m.Root, "root", "--ignore-working-copy"); err != nil {
			return Context{}, err
		}
		backend, err := runProvider(ctx, "jj", "--repository", m.Root, "git", "root", "--ignore-working-copy")
		if err != nil {
			return Context{}, fmt.Errorf("unsupported Jujutsu backend: datamitsu requires a Git-backed workspace: %w", err)
		}
		result := Context{
			Root:            m.Root,
			Kind:            KindJJ,
			GitRoot:         "",
			GitWorktreeRoot: "",
			GitBackendRoot:  physicalPath(backend),
			StatePath:       filepath.Join(m.Root, ".jj", "working_copy", "checkout"),
		}
		if m.Colocated {
			root, err := gitRoot()
			if err != nil {
				return Context{}, fmt.Errorf("resolve colocated Git root: %w", err)
			}
			result.GitRoot, result.GitWorktreeRoot = root, m.Root
		}
		return result, nil
	case KindHg:
		if err := verifyProviderRoot(ctx, m, "Mercurial working-copy", "hg", "--repository", m.Root, "root"); err != nil {
			return Context{}, err
		}
		result := Context{Root: m.Root, Kind: KindHg, GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: filepath.Join(m.Root, ".hg", "branch")}
		if m.Colocated {
			root, err := gitRoot()
			if err != nil {
				return Context{}, fmt.Errorf("resolve Git root at Mercurial working copy: %w", err)
			}
			result.GitRoot, result.GitWorktreeRoot = root, m.Root
		}
		return result, nil
	case KindGit:
		return resolveGitWorkspace(ctx, probe, m.Root, m, gitRoot)
	default:
		return Context{}, fmt.Errorf("unknown repository kind %q", m.Kind)
	}
}

// verifyProviderRoot runs a provider's root query and requires its normalized
// answer to be the marker directory: a provider that resolves somewhere else is
// describing a workspace the walk did not select and check.
func verifyProviderRoot(ctx context.Context, m Marker, label, binary string, args ...string) error {
	reported, err := runProvider(ctx, binary, args...)
	if err != nil {
		return fmt.Errorf("resolve %s root: %w", label, err)
	}
	if got := physicalPath(reported); !samePath(got, m.Root) {
		return fmt.Errorf("resolve %s root: %s reported %s, expected the marker directory %s", label, binary, got, m.Root)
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

// containsStrictly reports whether path lies strictly below ancestor.
func containsStrictly(ancestor, path string) bool {
	rel, err := filepath.Rel(ancestor, path)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, "../")
}

// samePath compares two normalized paths the way the platform's filesystem
// does by default.
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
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
