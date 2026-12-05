package binmanager

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/datamitsu/datamitsu/internal/digest"
	"github.com/datamitsu/datamitsu/internal/env"
	"github.com/datamitsu/datamitsu/internal/installstate"
	"github.com/datamitsu/datamitsu/internal/storelock"
)

// dependencyLink is one entry of an app's dependency PATH directory: the command name the app
// finds on PATH, and the exact store executable behind it.
type dependencyLink struct {
	name   string
	target string
}

// DependencyPathApps returns the apps that share the root's PATH directory,
// including transitive helpers that run without a PATH directory of their own.
func DependencyPathApps(apps MapOfApps, root string) ([]string, error) {
	closure, err := AppDependencyClosure(apps, []string{root})
	if err != nil {
		return nil, err
	}
	members := closure[:0]
	for _, name := range closure {
		app := apps[name]
		if name != root && (app.Binary != nil || app.Uv != nil || app.Go != nil) {
			members = append(members, name)
		}
	}
	slices.Sort(members)
	return members, nil
}

func (bm *BinManager) dependencyLinks(appName string, resolve func(string) (string, error)) ([]dependencyLink, error) {
	members, err := DependencyPathApps(bm.mapOfApps, appName)
	if err != nil || len(members) == 0 {
		return nil, err
	}
	links := make([]dependencyLink, 0, len(members))
	for _, dep := range members {
		path, err := resolve(dep)
		if err != nil {
			return nil, fmt.Errorf("dependency %q: %w", dep, err)
		}
		// A relative DATAMITSU_CACHE_DIR yields a relative store path, and a relative symlink target
		// resolves against the link's own directory, not the working directory.
		if path, err = filepath.Abs(path); err != nil {
			return nil, fmt.Errorf("dependency %q: %w", dep, err)
		}
		links = append(links, dependencyLink{name: commandName(dep), target: path})
	}
	return links, nil
}

// commandName is the file name under which a dependency is found on PATH. Windows resolves a bare
// command through PATHEXT, so the entry carries .exe, like the store file it links to.
func commandName(app string) string {
	return BinaryCommandFileName(app, runtime.GOOS)
}

// dependencyPathDir is content-addressed by every name and target it holds, so a dependency bump
// produces a new directory instead of rewriting one that a running process may still be using.
func dependencyPathDir(links []dependencyLink) (string, error) {
	parts := make([][]byte, 0, 2*len(links))
	for _, link := range links {
		parts = append(parts, []byte(link.name), []byte(link.target))
	}
	// Absolute for the same reason as the targets: a relative PATH entry is resolved against
	// whatever directory the tool happens to run in.
	root, err := filepath.Abs(env.GetDependencyPathRoot())
	if err != nil {
		return "", fmt.Errorf("dependency PATH directory: %w", err)
	}
	return filepath.Join(root, digest.XXH3Multi(parts...).Hex()), nil
}

func dependencyPathEntries(dir string, links []dependencyLink) []string {
	entries := make([]string, 0, len(links))
	for _, link := range links {
		entries = append(entries, filepath.Join(dir, link.name))
	}
	return entries
}

// ensureDependencyPathDir materializes dir. A new directory is staged and renamed into place, so a
// concurrent run never observes it half-populated.
//
// An existing directory is never removed, even an incomplete one (a partial store restore): a tool
// started from it may still be running, and a second process repairing the same directory would
// otherwise delete the copy the first had just finished. The name fixes the content, so the missing
// entries are added in place instead, and one another process created meanwhile counts as done.
func ensureDependencyPathDir(dir string, links []dependencyLink) (err error) {
	parent := filepath.Dir(dir)
	store, err := os.OpenRoot(filepath.Dir(parent))
	if err != nil {
		return fmt.Errorf("open dependency PATH store: %w", err)
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	parentName := filepath.Base(parent)
	if err := store.MkdirAll(parentName, 0o755); err != nil {
		return fmt.Errorf("create dependency PATH parent: %w", err)
	}
	root, err := store.OpenRoot(parentName)
	if err != nil {
		return fmt.Errorf("open dependency PATH parent: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	dirName := filepath.Base(dir)
	if _, err := root.Stat(dirName); err == nil {
		return repairDependencyPathRoot(store, root, parentName, dirName, links)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect dependency PATH directory: %w", err)
	}
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return fmt.Errorf("stage dependency PATH directory: %w", err)
	}
	stageName := ".staging-" + hex.EncodeToString(id[:])
	if err := root.Mkdir(stageName, 0o700); err != nil {
		return fmt.Errorf("stage dependency PATH directory: %w", err)
	}
	defer func() { _ = root.RemoveAll(stageName) }()
	if err := root.Chmod(stageName, 0o755); err != nil {
		return fmt.Errorf("stage dependency PATH directory: %w", err)
	}
	for _, link := range links {
		entry := filepath.Join(parentName, stageName, link.name)
		if err := linkDependencyAt(store, link.target, entry); err != nil {
			return fmt.Errorf("link dependency %q: %w", link.name, err)
		}
	}
	if root.Rename(stageName, dirName) == nil {
		return nil
	}
	return repairDependencyPathRoot(store, root, parentName, dirName, links)
}

func repairDependencyPathRoot(store, parent *os.Root, parentName, dirName string, links []dependencyLink) error {
	if _, err := parent.Stat(dirName); err != nil {
		return fmt.Errorf("inspect dependency PATH directory: %w", err)
	}
	for _, link := range links {
		entry := filepath.Join(parentName, dirName, link.name)
		if pathExistsInRoot(store, entry) {
			continue
		}
		if err := linkDependencyAt(store, link.target, entry); err != nil && !pathExistsInRoot(store, entry) {
			return fmt.Errorf("repair dependency %q: %w", link.name, err)
		}
	}
	return nil
}

func linkDependencyAt(store *os.Root, target, entry string) error {
	err := store.Symlink(target, entry)
	if err == nil {
		return nil
	}
	if runtime.GOOS != "windows" {
		return fmt.Errorf("symlink %s: %w", entry, err)
	}
	relTarget, err := filepath.Rel(store.Name(), target)
	if err != nil {
		return fmt.Errorf("relative dependency target: %w", err)
	}
	if err := store.Link(relTarget, entry); err != nil {
		return fmt.Errorf("link %s: %w", entry, err)
	}
	return nil
}

// addDependencyPath puts appName's binary dependencies on PATH under their app names and returns
// the directory's entries (nil when the app has no binary dependency).
//
// The exec path materializes the directory and composes the full PATH, as the runtime managers
// do. The resolve-only path never writes and records the directory as a PATH prefix, which the
// source-mode shim prepends to the caller's PATH.
func (bm *BinManager) dependencyPathInfo(appName string, cmdInfo *CommandInfo, resolve func(string) (string, error), inherited string) ([]string, string, []dependencyLink, error) {
	links, err := bm.dependencyLinks(appName, resolve)
	if err != nil || len(links) == 0 {
		return nil, "", nil, err
	}
	dir, err := dependencyPathDir(links)
	if err != nil {
		return nil, "", nil, err
	}
	if cmdInfo.Env == nil {
		cmdInfo.Env = make(map[string]string, 1)
	}
	runtimePath, set := cmdInfo.Env["PATH"]
	cmdInfo.Env["PATH"] = composeDependencyPath(runtimePath, set, dir, inherited)
	return dependencyPathEntries(dir, links), dir, links, nil
}

func (bm *BinManager) addDependencyPath(ctx context.Context, appName string, cmdInfo *CommandInfo, resolve func(string) (string, error), materialize bool) ([]string, error) {
	inherited := ""
	if materialize {
		inherited = os.Getenv("PATH") //nolint:forbidigo // standard PATH for child process env, not a datamitsu env var
	}
	entries, dir, links, err := bm.dependencyPathInfo(appName, cmdInfo, resolve, inherited)
	if err != nil || !materialize || len(links) == 0 {
		return entries, err
	}
	storeRoot := env.GetStorePath()
	relative, err := filepath.Rel(storeRoot, dir)
	if err != nil {
		return nil, fmt.Errorf("resolve dependency PATH target: %w", err)
	}
	leaseCtx, releaseLease, err := storelock.WithStore(ctx, storeRoot)
	if err != nil {
		return nil, err
	}
	defer releaseLease()
	if _, err := storelock.ValidateTarget(storeRoot, relative); err != nil {
		return nil, err
	}
	_, releaseTarget, err := installstate.Acquire(leaseCtx, storeRoot, relative, "dependency PATH")
	if err != nil {
		return nil, err
	}
	defer releaseTarget()
	if err := ensureDependencyPathDir(dir, links); err != nil {
		return nil, err
	}
	return entries, nil
}

// composeDependencyPath places dir after the runtime-owned PATH prefix and before the inherited
// PATH. Runtime-owned entries keep precedence: a node or bun app finds its pinned interpreter
// through that prefix, and a dependency that happens to be named `node` must not displace it.
//
// runtimePath is what the runtime manager put in the app env: on the exec path its own prefix
// followed by the inherited PATH, on the resolve path the prefix alone (inherited is empty there,
// since the shim supplies the caller's PATH).
func composeDependencyPath(runtimePath string, set bool, dir, inherited string) string {
	join := func(parts ...string) string {
		kept := slices.DeleteFunc(parts, func(part string) bool { return part == "" })
		return strings.Join(kept, string(os.PathListSeparator))
	}
	if !set || runtimePath == inherited {
		return join(dir, inherited)
	}
	if inherited == "" {
		return join(runtimePath, dir)
	}
	if prefix, ok := strings.CutSuffix(runtimePath, string(os.PathListSeparator)+inherited); ok {
		return join(prefix, dir, inherited)
	}
	// A runtime PATH that does not end in the inherited one was composed some other way; keep it
	// whole and in front, so the runtime still wins.
	return join(runtimePath, dir)
}
