// Package facts collects information about the current project environment
// (OS, arch, libc, git repository layout, environment variables) for use by
// tool configuration and cache keys.
package facts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/datamitsu/datamitsu/internal/cienv"
	"github.com/datamitsu/datamitsu/internal/env"
	"github.com/datamitsu/datamitsu/internal/gitenv"
	"github.com/datamitsu/datamitsu/internal/ldflags"
	"github.com/datamitsu/datamitsu/internal/managedconfig"
	"github.com/datamitsu/datamitsu/internal/repository"
	"github.com/datamitsu/datamitsu/internal/target"

	"golang.org/x/sync/errgroup"
)

// Facts contains information about the project environment.
// Path-related fields (CWD, GitRoot, ProjectRoot, ProjectCachePath) have been
// removed. Use template placeholders ({cwd}, {root}, {toolCache}) in tool
// configs instead.
type Facts struct {
	// PackageName is the name of this package from ldflags
	PackageName string `json:"packageName"`
	// Version is the running build's version string, verbatim from ldflags.
	// Diagnostics only: a config that needs a minimum core declares it through
	// getMinVersion(), which is enforced for stable releases.
	Version string `json:"version"`
	// BinaryCommand is the command to run this binary (can be overridden via env or flag)
	BinaryCommand string `json:"binaryCommand"`
	// BinaryPath is the absolute path to the currently running binary
	BinaryPath string `json:"binaryPath"`
	// OS is the operating system (darwin, linux, windows, etc.)
	OS string `json:"os"`
	// Arch is the CPU architecture (amd64, arm64, etc.)
	Arch string `json:"arch"`
	// Libc is the libc implementation on the host system ("glibc", "musl", or "unknown").
	// On non-Linux systems, this is always "unknown".
	Libc string `json:"libc"`
	// IsInGitRepo indicates whether we're inside a git repository
	IsInGitRepo bool `json:"isInGitRepo"`
	// IsMonorepo indicates whether we're in a subdirectory of git root (potential monorepo)
	IsMonorepo bool `json:"isMonorepo"`
	// Env contains all environment variables
	Env map[string]string `json:"env"`
	// CI is the continuous-integration system the process runs under, read
	// from Env: a function of the environment, which the config-eval key
	// already hashes whole.
	CI cienv.Info `json:"ci"`
}

// CollectOptions tweaks fact collection for special-purpose callers.
type CollectOptions struct {
	// TolerateGitFailure degrades a broken git context (a .git directory
	// exists but git cannot run) to "not in a git repository" instead of
	// failing. Store-level commands set it — they operate on the global
	// store, so a wrong project root cannot poison a project cache key.
	// Project commands keep the hard error. A failure caused by a cancelled
	// or expired context is never tolerated.
	TolerateGitFailure bool
}

// Collect gathers all facts about the current environment.
// Returns Facts, the git root path (empty if not in a git repo), and any error.
func Collect(ctx context.Context, binaryCommandOverride string) (*Facts, string, error) {
	return CollectWithOptions(ctx, binaryCommandOverride, CollectOptions{TolerateGitFailure: false})
}

// contextCaused reports whether err came from ctx being cancelled or expired
// rather than from the repository layout.
func contextCaused(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// CollectWithOptions is Collect with explicit CollectOptions.
func CollectWithOptions(ctx context.Context, binaryCommandOverride string, opts CollectOptions) (*Facts, string, error) {
	// Through HostTarget, not DetectLibc: the memo runs the `ldd` probe once per
	// process rather than once per engine (four engines are built per config
	// load), and it is the only path that honours the DATAMITSU_LIBC override.
	// Calling DetectLibc here made facts().libc disagree with the libc used for
	// store paths and OCI bundle selection whenever the override was set.
	host := target.HostTarget()

	facts := &Facts{
		BinaryCommand: "",
		BinaryPath:    "",
		IsInGitRepo:   false,
		IsMonorepo:    false,
		Env:           nil,
		CI:            cienv.Info{Vendor: "", IsCI: false, IsPR: false, SHA: "", Ref: "", BaseRef: "", PRNumber: ""},
		PackageName:   ldflags.PackageName,
		Version:       ldflags.Version,
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		Libc:          string(host.Libc),
	}

	// Get binary path
	ex, err := os.Executable()
	if err != nil {
		return nil, "", fmt.Errorf("determine executable path: %w", err)
	}
	facts.BinaryPath = ex

	// Get current working directory (needed for monorepo detection)
	cwd, err := os.Getwd()
	if err != nil {
		return nil, "", fmt.Errorf("determine working directory: %w", err)
	}

	repoContext, err := GetRepoContextAt(ctx, cwd)
	if err != nil {
		if !opts.TolerateGitFailure || contextCaused(ctx, err) {
			if errors.Is(err, repository.ErrGitRootResolution) {
				return nil, "", fmt.Errorf("failed to determine git root (a .git directory exists but git command failed): %w", err)
			}
			return nil, "", fmt.Errorf("failed to determine repository root: %w", err)
		}
		repoContext = repository.Context{Root: "", Kind: "", GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""}
	}
	gitRoot := repoContext.GitRoot
	facts.IsInGitRepo = repoContext.Kind == repository.KindGit || repoContext.GitWorktreeRoot != ""
	if facts.IsInGitRepo && gitRoot != "" {
		relPath, err := filepath.Rel(resolveSymlinks(gitRoot), resolveSymlinks(cwd))
		if err == nil && relPath != "." && relPath != "" {
			facts.IsMonorepo = true
		}
	}

	// Set binary command (override, env, the launcher marker init wrote, or
	// the executable itself)
	facts.BinaryCommand, facts.BinaryPath = ResolveBinaryCommand(binaryCommandOverride, repoContext.Root)

	// Collect all environment variables
	facts.Env = collectAllEnv()
	facts.CI, _ = cienv.Detect(func(name string) string { return facts.Env[name] })

	return facts, gitRoot, nil
}

// collectAllEnv collects all environment variables except the observation-only
// ones.
//
// This map is facts().env, the whole environment config JS can branch on, and
// the config-evaluation cache key hashes env.EnvironAll(), which drops exactly
// these variables. Leaving one visible here would make it a config input that
// cannot move the key, so a traced run could be served an untraced run's config.
func collectAllEnv() map[string]string {
	envMap := make(map[string]string)

	for _, kv := range os.Environ() {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) != 2 {
			continue
		}

		key := parts[0]
		value := parts[1]

		if env.ObservationOnly(key) {
			continue
		}

		envMap[key] = value
	}

	return envMap
}

// ResolveBinaryCommandForInit returns the command init records into the
// launcher marker: the --binary-command flag, then DATAMITSU_BINARY_COMMAND,
// then the verified PATH command or executable path. Deliberately WITHOUT the marker
// fallback: init records how THIS invocation was launched, so switching
// install channels (say, wrapper to a global binary) takes effect on the
// next init instead of re-recording a stale command forever.
func ResolveBinaryCommandForInit(override string) (command, binaryPath string) {
	ex, err := os.Executable()
	if err != nil {
		return override, ""
	}
	binaryPath = resolveSymlinks(ex)
	if override != "" {
		return override, binaryPath
	}
	if envOverride := env.GetBinaryCommandOverride(); envOverride != "" {
		return envOverride, binaryPath
	}
	return nativeBinaryCommand(binaryPath), binaryPath
}

// ResolveBinaryCommand selects the launcher command from the overrides and the selected project root.
func ResolveBinaryCommand(override, repoRoot string) (command, binaryPath string) {
	ex, err := os.Executable()
	if err != nil {
		return override, ""
	}
	binaryPath = resolveSymlinks(ex)
	if override != "" {
		return override, binaryPath
	}
	if envOverride := env.GetBinaryCommandOverride(); envOverride != "" {
		return envOverride, binaryPath
	}
	if repoRoot != "" {
		if marker, ok := managedconfig.ReadLauncherMarker(repoRoot); ok {
			return marker.Command, binaryPath
		}
	}
	return nativeBinaryCommand(binaryPath), binaryPath
}

func nativeBinaryCommand(binaryPath string) string {
	path, err := exec.LookPath(ldflags.PackageName)
	if err != nil {
		return binaryPath
	}
	candidate, err := os.Stat(path)
	if err != nil {
		return binaryPath
	}
	if running, err := os.Stat(binaryPath); err == nil && os.SameFile(candidate, running) {
		return ldflags.PackageName
	}
	return binaryPath
}

// resolveSymlinks returns path with every symlink resolved, or path unchanged
// when it cannot be resolved (it may not exist, or be unreadable). Used to
// compare two paths that were obtained differently — a failure to resolve just
// falls back to the textual comparison that was there before.
func resolveSymlinks(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return resolved
}

type repoContextEntry struct {
	once  sync.Once
	value repository.Context
	err   error
}

var (
	repoContextMu    sync.RWMutex
	repoContextCache = map[string]*repoContextEntry{}
)

var repoContextLookup = func(ctx context.Context, cwd string) (repository.Context, error) {
	return repository.Resolve(ctx, cwd, resolveGitRoot)
}

func resetRepoContextCache() {
	repoContextMu.Lock()
	repoContextCache = map[string]*repoContextEntry{}
	repoContextMu.Unlock()
}

// GetRepoContext resolves the current project's nearest independent VCS workspace.
func GetRepoContext(ctx context.Context) (repository.Context, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return repository.Context{}, fmt.Errorf("determine working directory: %w", err)
	}
	return GetRepoContextAt(ctx, cwd)
}

// GetRepoContextAt resolves the project workspace containing cwd.
func GetRepoContextAt(ctx context.Context, cwd string) (repository.Context, error) {
	cwd, err := filepath.Abs(cwd)
	if err != nil {
		return repository.Context{}, fmt.Errorf("resolve working directory: %w", err)
	}
	repoContextMu.RLock()
	entry := repoContextCache[cwd]
	repoContextMu.RUnlock()
	if entry == nil {
		repoContextMu.Lock()
		if entry = repoContextCache[cwd]; entry == nil {
			entry = &repoContextEntry{once: sync.Once{}, value: repository.Context{Root: "", Kind: "", GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""}, err: nil}
			repoContextCache[cwd] = entry
		}
		repoContextMu.Unlock()
	}
	entry.once.Do(func() {
		entry.value, entry.err = repoContextLookup(ctx, cwd)
		if entry.err != nil && ctx.Err() != nil {
			repoContextMu.Lock()
			if repoContextCache[cwd] == entry {
				delete(repoContextCache, cwd)
			}
			repoContextMu.Unlock()
		}
	})
	return entry.value, entry.err
}

// gitRootEntry is one memoized lookup. once collapses concurrent callers for
// the same working directory onto a single resolution.
type gitRootEntry struct {
	once sync.Once
	root string
	err  error
}

var (
	gitRootMu    sync.RWMutex
	gitRootCache = map[string]*gitRootEntry{}
)

// gitRootLookup is the uncached resolver. It is a package variable so tests can
// count how often a memoized call actually reaches git.
var gitRootLookup = resolveGitRoot

// resetGitRootCache drops every memoized lookup. Test-only: production code
// never needs it, but tests that os.Chdir between cases would otherwise read a
// previous case's answer for a reused path.
func resetGitRootCache() {
	gitRootMu.Lock()
	gitRootCache = map[string]*gitRootEntry{}
	gitRootMu.Unlock()
	resetRepoContextCache()
}

// GetGitRoot returns the root of the topmost repository in the submodules
// hierarchy, memoized for the lifetime of the process and keyed by the working
// directory the lookup starts from.
//
// The memo is sound because it is keyed by the directory, and which repository
// holds a directory does not change during a run. A single `datamitsu exec`
// asks for the root five times (once in the config loader, once per
// engine.New), so the memo removes four of the five — including, for the
// layouts gitRootPure declines to answer for, four pairs of forked git
// processes.
//
// Most commands never chdir. The one long-lived command, `datamitsu lsp`
// (cmd/lsp.go), does: into the workspace initialize names to resolve the root
// through this function, then into the root for every configuration load. Each
// directory is a key of its own, so the memo still answers for the directory
// the process is in.
//
// Errors are memoized alongside successes: a directory that is not a repository
// does not become one mid-run. The exception is a failure caused by a cancelled
// or expired context, which says nothing about the repository layout and is
// therefore not retained.
func GetGitRoot(ctx context.Context) (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("determine working directory: %w", err)
	}

	gitRootMu.RLock()
	entry := gitRootCache[cwd]
	gitRootMu.RUnlock()

	if entry == nil {
		gitRootMu.Lock()
		if entry = gitRootCache[cwd]; entry == nil {
			entry = &gitRootEntry{once: sync.Once{}, root: "", err: nil}
			gitRootCache[cwd] = entry
		}
		gitRootMu.Unlock()
	}

	entry.once.Do(func() {
		entry.root, entry.err = gitRootLookup(ctx, cwd)
		if entry.err != nil && ctx.Err() != nil {
			gitRootMu.Lock()
			if gitRootCache[cwd] == entry {
				delete(gitRootCache, cwd)
			}
			gitRootMu.Unlock()
		}
	})

	return entry.root, entry.err
}

// gitSubprocessLookup is the forking resolver. It is a package variable for the
// same reason gitRootLookup is: tests need to observe when the pure-Go walk
// hands over to git.
var gitSubprocessLookup = resolveGitRootViaGit

// resolveGitRoot answers from the filesystem when it can and from git when it
// cannot. The pure-Go walk returns false for every layout it is not certain
// about (see gitRootPure), and DATAMITSU_FORCE_GIT_SUBPROCESS=1 skips it
// entirely — a wrong root poisons project cache keys, so both paths exist to
// keep the fast one from ever having to guess.
//
// A cancelled context is honoured before either path runs. The subprocess path
// gets that from exec.CommandContext, but the walk touches only the filesystem
// and would otherwise let a cancelled config load carry on; GetGitRoot drops the
// resulting entry rather than memoizing it.
func resolveGitRoot(ctx context.Context, cwd string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("resolve git root: %w", err)
	}
	if !env.IsForceGitSubprocessEnabled() {
		if root, ok := gitRootPure(cwd); ok {
			return root, nil
		}
	}
	return gitSubprocessLookup(ctx, cwd)
}

// resolveGitRootViaGit climbs from ex to the topmost superproject working tree,
// forking two git processes per level.
func resolveGitRootViaGit(ctx context.Context, ex string) (string, error) {
	current := ""

	for {
		var root, parent string

		g, gctx := errgroup.WithContext(ctx)

		// Get root
		g.Go(func() error {
			args := []string{"rev-parse", "--show-toplevel"}
			if current != "" {
				args = append([]string{"-C", current}, args...)
			}
			cmd := exec.CommandContext(gctx, "git", args...)
			cmd.Env = gitenv.Environ()
			cmd.Dir = ex

			out, err := cmd.Output()
			if err != nil {
				return fmt.Errorf("run git rev-parse --show-toplevel: %w", err)
			}
			root = strings.TrimSpace(string(out))
			return nil
		})

		// Get parent
		g.Go(func() error {
			args := []string{"rev-parse", "--show-superproject-working-tree"}
			if current != "" {
				args = append([]string{"-C", current}, args...)
			}
			cmd := exec.CommandContext(gctx, "git", args...)
			cmd.Env = gitenv.Environ()
			cmd.Dir = ex

			out, err := cmd.Output()
			if err == nil {
				parent = strings.TrimSpace(string(out))
			}
			return nil
		})

		if err := g.Wait(); err != nil {
			return "", fmt.Errorf("resolve git root: %w", err)
		}

		// If no parent - we're at the top level
		if parent == "" {
			return root, nil
		}

		// Continue climbing up
		current = parent
	}
}
