// Package cache stores per-file lint/fix results so unchanged files can skip re-running tools.
package cache

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/configcache"
	"github.com/datamitsu/datamitsu/internal/digest"
	"github.com/datamitsu/datamitsu/internal/env"
	"github.com/datamitsu/datamitsu/internal/ldflags"
	"github.com/datamitsu/datamitsu/internal/parsermanager/embedded"
	"github.com/datamitsu/datamitsu/internal/trace"
	"github.com/shamaton/msgpack/v2"
	"go.uber.org/zap"
)

// Cache counters. hashFile reads and hashes a whole file, so its call count is
// the cache layer's real IO volume — a per-file span would cost more than the
// hash for a small file.
var (
	cntHashFile  = trace.NewCounter("cache.file_hashes")
	cntShouldRun = trace.NewCounter("cache.should_run_checks")
)

// Operation represents the type of operation (lint or fix)
type Operation string

// OperationLint and OperationFix identify whether a cached tool result came from
// a lint run or a fix run.
const (
	OperationLint Operation = "lint"
	OperationFix  Operation = "fix"

	cacheFileName = "toolstate.msgpack"
)

// ErrForeignKey reports a save that found the cache file owned by a different
// configuration and, in yield mode, left it untouched.
var ErrForeignKey = errors.New("cache file belongs to a different configuration")

// ForeignKeyError is the ErrForeignKey a yield-mode save returns. DiskVersion
// is the datamitsu version that wrote the file ("" for a file written before
// the field existed): a different binary is a cause that restarting the
// process cannot fix, so the caller reports it differently.
type ForeignKeyError struct {
	DiskVersion string
}

func (e *ForeignKeyError) Error() string { return ErrForeignKey.Error() }

// Is makes errors.Is(err, ErrForeignKey) hold.
func (e *ForeignKeyError) Is(target error) bool { return target == ErrForeignKey }

// FileEntry represents cache data for a single file
type FileEntry struct {
	ContentHash string   // xxh3-128 hash of file contents
	Lint        []string // tools that successfully passed lint
	Fix         []string // tools that successfully passed fix
}

// File represents the entire cache for a project
type File struct {
	InvalidationKey string               // hash(datamitsuVersion + cacheSemantics + fullConfigHash + selectedTools)
	Version         string               // datamitsu version that last wrote the file
	ProjectPath     string               // for debugging
	LastPruned      time.Time            // when we last cleaned up deleted files
	Entries         map[string]FileEntry // relativePath -> entry
	// Verdicts is nil in files written before unit-level caching existed; every
	// lookup then misses, which is the safe direction.
	Verdicts map[string]VerdictEntry // opaque identity key -> entry
}

// Stats holds statistics about cache hits and misses
type Stats struct {
	Hits   int64
	Misses int64
}

// Cache manages caching for a single project
type Cache struct {
	path            string
	projectPath     string
	invalidationKey string
	data            *File
	hits            atomic.Int64 // Cache hits counter
	misses          atomic.Int64 // Cache misses counter
	logger          *zap.Logger
	mu              sync.RWMutex // Protects data map from concurrent access
	// Tombstones for this process's deletions. Without them mergeFromDisk, which
	// can only add, re-adds everything Prune or a delete removed — so pruning was
	// a no-op and an invalidated verdict came back on the next save.
	deletedEntries  map[string]struct{}
	deletedVerdicts map[string]struct{}
	saveMu          sync.Mutex // Protects Save() from concurrent calls

	// yieldToForeignKey makes every write leave a file keyed by another
	// configuration alone (see SetYieldToForeignKey).
	yieldToForeignKey atomic.Bool
	// supersededKeys are the keys yield mode still replaces (see
	// SetSupersededKeys). Protected by mu.
	supersededKeys map[string]struct{}

	// Async save support
	dirty       atomic.Bool
	saveTimer   *time.Timer
	saveTimerMu sync.Mutex
	// flushMu is held by a debounced flush from its dirty check to the end of its
	// save, so Shutdown waits for one already running: a process that exits
	// mid-write leaves a temp file behind.
	flushMu      sync.Mutex
	shutdownCh   chan struct{}
	shutdownOnce sync.Once
}

// NewCache creates a new cache for a project
// cacheDir is the base cache directory (e.g., ~/.cache/datamitsu)
// projectPath is the absolute path to the project
// cfg is the full configuration
// selectedTools is the list of tools selected via --tools flag (for cache key)
func NewCache(
	cacheDir string,
	projectPath string,
	cfg config.Config,
	selectedTools []string,
	logger *zap.Logger,
) (*Cache, error) {
	// Create projects subdirectory
	projectsDir := filepath.Join(cacheDir, "projects")
	if err := os.MkdirAll(projectsDir, 0o755); err != nil {
		return nil, fmt.Errorf("failed to create projects cache directory: %w", err)
	}

	// Hash the project path to get cache directory name
	projectHash := env.HashProjectPath(projectPath)
	projectDir := filepath.Join(projectsDir, projectHash)
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		return nil, fmt.Errorf("failed to create project cache directory: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(projectDir, "cache"), 0o755); err != nil {
		return nil, fmt.Errorf("failed to create project tool cache directory: %w", err)
	}
	cachePath := filepath.Join(projectDir, cacheFileName)
	removeStaleTempFiles(cachePath, time.Now().Add(-staleTempAge))

	// Calculate invalidation key
	invalidationKey, err := calculateInvalidationKey(cfg, selectedTools)
	if err != nil {
		return nil, fmt.Errorf("failed to calculate invalidation key: %w", err)
	}

	c := &Cache{
		data:              nil,
		hits:              atomic.Int64{},
		misses:            atomic.Int64{},
		mu:                sync.RWMutex{},
		deletedEntries:    nil,
		deletedVerdicts:   nil,
		saveMu:            sync.Mutex{},
		yieldToForeignKey: atomic.Bool{},
		supersededKeys:    nil,
		dirty:             atomic.Bool{},
		saveTimer:         nil,
		saveTimerMu:       sync.Mutex{},
		flushMu:           sync.Mutex{},
		shutdownOnce:      sync.Once{},
		path:              cachePath,
		projectPath:       projectPath,
		invalidationKey:   invalidationKey,
		logger:            logger.With(zap.String("component", "cache")),
		shutdownCh:        make(chan struct{}),
	}

	// Load existing cache or create new one
	if err := c.Load(); err != nil {
		c.log().Warn("failed to load cache, creating new", zap.Error(err))
		c.data = &File{
			Version:         "",
			InvalidationKey: invalidationKey,
			ProjectPath:     projectPath,
			LastPruned:      time.Now(),
			Entries:         make(map[string]FileEntry),
			Verdicts:        make(map[string]VerdictEntry),
		}
	}

	return c, nil
}

// Load loads the cache from disk
func (c *Cache) Load() error {
	defer trace.Start(trace.CatCache, "cache.Load").End()

	f, err := os.Open(c.path)
	if err != nil {
		if os.IsNotExist(err) {
			// Cache doesn't exist yet, create new
			c.data = &File{
				Version:         "",
				InvalidationKey: c.invalidationKey,
				ProjectPath:     c.projectPath,
				LastPruned:      time.Now(),
				Entries:         make(map[string]FileEntry),
				Verdicts:        make(map[string]VerdictEntry),
			}
			return nil
		}
		return fmt.Errorf("failed to open cache file: %w", err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			c.log().Warn("failed to close cache file", zap.Error(closeErr))
		}
	}()

	// Read all data from file
	fileData, err := io.ReadAll(f)
	if err != nil {
		return fmt.Errorf("failed to read cache file: %w", err)
	}

	decodeSpan := trace.Start(trace.CatCache, "cache.decode")
	var data File
	err = msgpack.Unmarshal(fileData, &data)
	decodeSpan.EndWith(
		trace.A("bytes", len(fileData)),
		trace.A("entries", len(data.Entries)),
		trace.A("verdicts", len(data.Verdicts)),
	)
	if err != nil {
		return fmt.Errorf("failed to decode cache: %w", err)
	}

	// Check invalidation key
	if data.InvalidationKey != c.invalidationKey {
		c.log().Info("invalidation key mismatch, resetting cache",
			zap.String("old", data.InvalidationKey),
			zap.String("new", c.invalidationKey))
		c.data = &File{
			Version:         "",
			InvalidationKey: c.invalidationKey,
			ProjectPath:     c.projectPath,
			LastPruned:      time.Now(),
			Entries:         make(map[string]FileEntry),
			Verdicts:        make(map[string]VerdictEntry),
		}
		return nil
	}

	c.data = &data

	// Prune deleted files if it's been more than 24 hours
	if time.Since(c.data.LastPruned) > 24*time.Hour {
		c.Prune()
		c.data.LastPruned = time.Now()
		// Save after pruning
		if err := c.Save(); err != nil {
			c.log().Warn("failed to save cache after pruning", zap.Error(err))
		}
	}

	return nil
}

// SetYieldToForeignKey is for long-lived processes. Such a process holds the
// configuration it started with; after a config edit the CLI writes a new key,
// and a stale process replacing it would reset the CLI's cache, which would
// reset the process's in turn — forever. In yield mode no write replaces a file
// whose key differs from ours: Save returns ErrForeignKey instead, and the
// debounced and shutdown flushes skip. The CLI keeps the default (replace),
// because nothing else ever rewrites the on-disk key; once it writes the key
// this process holds, the two merge again.
func (c *Cache) SetYieldToForeignKey(yield bool) {
	c.yieldToForeignKey.Store(yield)
}

// SetSupersededKeys names keys yield mode replaces rather than yields to: the
// ones this process held under a configuration it has since reloaded. Such a
// key is the stale one, and no process holding the current configuration
// writes it, so yielding would only keep the cache cold until the CLI runs.
func (c *Cache) SetSupersededKeys(keys []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.supersededKeys = make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if key != c.invalidationKey {
			c.supersededKeys[key] = struct{}{}
		}
	}
}

// InvalidationKey is the key this cache reads and writes under.
func (c *Cache) InvalidationKey() string { return c.invalidationKey }

// Save saves the cache to disk atomically
func (c *Cache) Save() error {
	defer trace.Start(trace.CatCache, "cache.Save").End()

	// Prevent concurrent saves
	c.saveMu.Lock()
	defer c.saveMu.Unlock()

	// Fold in anything another process wrote since we loaded. Without this a
	// long-lived LSP session would overwrite the CLI's writes wholesale — and for
	// verdicts that is not just a lost warm cache but a resurrected verdict the
	// CLI had already invalidated.
	if err := c.mergeFromDisk(); err != nil {
		return err
	}

	c.mu.RLock()
	if c.data == nil {
		c.mu.RUnlock()
		return errors.New("cache data is nil")
	}

	snapshot := *c.data
	snapshot.Version = ldflags.Version
	encodedData, err := msgpack.Marshal(snapshot)
	c.mu.RUnlock()
	if err != nil {
		return fmt.Errorf("failed to encode cache: %w", err)
	}

	return writeFileAtomic(c.path, encodedData)
}

// staleTempAge is how old a temp file must be before it counts as abandoned. A
// save takes well under a second, so an hour never races a live writer.
const staleTempAge = time.Hour

// removeStaleTempFiles deletes the temp files of saves that never reached their
// rename, last modified before cutoff. Each save names its own, so nothing else
// ever overwrites one, and a large repository's cache is megabytes per file. The
// fixed name older builds used goes the same way. Failures are ignored: this is
// housekeeping and must not fail a cache load.
func removeStaleTempFiles(path string, cutoff time.Time) {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	prefix, legacy := tempPrefix(path), filepath.Base(path)+".tmp"
	for _, e := range entries {
		name := e.Name()
		temp := name == legacy || (strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".tmp"))
		if !temp || !e.Type().IsRegular() {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// tempPrefix starts the name of every temp file writeFileAtomic makes for path.
func tempPrefix(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(base, filepath.Ext(base)) + "-"
}

// writeFileAtomic replaces path with data through a temp file of its own. An
// editor session and a CLI run write the same cache file concurrently; with one
// fixed temp name their bytes could interleave and the rename would publish the
// mix.
func writeFileAtomic(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("failed to create cache directory: %w", err)
	}

	f, err := os.CreateTemp(dir, tempPrefix(path)+"*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temp file: %w", err)
	}
	tmpPath := f.Name()
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	// CreateTemp makes the file 0600; the cache keeps the mode os.Create gave it.
	if err := f.Chmod(0o644); err != nil {
		return fmt.Errorf("failed to set temp file mode: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("failed to write cache: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("failed to close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("failed to rename cache file: %w", err)
	}
	return nil
}

// Prune removes entries for files that no longer exist
func (c *Cache) Prune() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.data == nil {
		return
	}

	removed := 0
	for relPath := range c.data.Entries {
		absPath := filepath.Join(c.projectPath, relPath)
		if _, err := os.Stat(absPath); os.IsNotExist(err) {
			delete(c.data.Entries, relPath)
			if c.deletedEntries == nil {
				c.deletedEntries = make(map[string]struct{})
			}
			c.deletedEntries[relPath] = struct{}{}
			removed++
		}
	}

	// Verdicts are keyed on an opaque identity, so a unit that no longer exists
	// leaves an entry nothing will ever match. Age them out on the same pass.
	verdicts := c.pruneVerdicts(verdictPruneTTL)

	if removed > 0 || verdicts > 0 {
		c.log().Debug("pruned cache entries",
			zap.Int("files", removed),
			zap.Int("verdicts", verdicts))
	}
}

// Seen is what the executor read of a file before a tool ran: the hash of its
// bytes and the stat of the handle they were read through, stamped with the
// moment just before the read. A pass is recorded against exactly these bytes,
// and the stat lets the executor tell after the run, usually without reading
// the file again, whether they are still what is on disk.
type Seen struct {
	Hash     string // XXH3-128 of the bytes; "" when they could not be read
	Size     int64
	ModTime  time.Time
	Identity FileIdentity // inode number and change time, where the platform has them
	At       time.Time
}

// Check reports whether tool must run on file for op, given the bytes the
// executor is about to hand it. It compares hashes under the read lock and
// never reads the file itself: seen was taken outside the lock, and is what a
// later AfterLint records against. A seen without a hash always runs.
func (c *Cache) Check(file, tool string, op Operation, seen Seen, enabled bool) bool {
	cntShouldRun.Add(1)

	if !enabled {
		return true
	}
	if seen.Hash == "" {
		c.misses.Add(1)
		return true
	}

	relPath, err := filepath.Rel(c.projectPath, file)
	if err != nil {
		c.log().Debug("failed to get relative path",
			zap.String("file", file),
			zap.Error(err))
		c.misses.Add(1)
		return true
	}

	c.mu.RLock()
	var entry FileEntry
	ok := false
	if c.data != nil {
		entry, ok = c.data.Entries[relPath]
	}
	c.mu.RUnlock()

	if !ok || entry.ContentHash != seen.Hash {
		c.misses.Add(1)
		return true
	}

	passed := entry.Lint
	if op == OperationFix {
		passed = entry.Fix
	}
	if slices.Contains(passed, tool) {
		c.hits.Add(1)
		return false
	}

	c.misses.Add(1)
	return true
}

// AfterLint records that tool passed lint on the bytes seen describes. The
// executor checks after the run whether file still holds them and says so in
// unchanged; a file that changed while the tool ran, or bytes that could not be
// read, record nothing, because the pass would describe content the tool never
// saw. An entry for other content is replaced, not extended: its passes were
// earned by bytes the file no longer holds.
func (c *Cache) AfterLint(file, tool string, seen Seen, unchanged bool, enabled bool) error {
	if !enabled || !unchanged || seen.Hash == "" {
		return nil
	}

	relPath, err := filepath.Rel(c.projectPath, file)
	if err != nil {
		return fmt.Errorf("failed to get relative path: %w", err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.data == nil {
		return errors.New("cache data is nil")
	}

	entry, exists := c.data.Entries[relPath]
	if !exists || entry.ContentHash != seen.Hash {
		entry = FileEntry{ContentHash: seen.Hash, Lint: []string{}, Fix: []string{}}
	}
	if !slices.Contains(entry.Lint, tool) {
		entry.Lint = append(entry.Lint, tool)
	}
	c.data.Entries[relPath] = entry
	return nil
}

// AfterFix marks a tool as having successfully passed fix for a file
// If the file was modified, resets lint cache and updates content hash
// toolCacheEnabled controls whether to save the result in cache
func (c *Cache) AfterFix(file, tool string, toolCacheEnabled bool) error {
	if !toolCacheEnabled {
		return nil // Don't save to cache
	}

	relPath, err := filepath.Rel(c.projectPath, file)
	if err != nil {
		return fmt.Errorf("failed to get relative path: %w", err)
	}

	// Hashed before the lock is taken: every other goroutine's lookup waits
	// for as long as the lock is held.
	newHash, err := hashFile(file)
	if err != nil {
		return fmt.Errorf("failed to hash file: %w", err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.data == nil {
		return errors.New("cache data is nil")
	}

	entry, exists := c.data.Entries[relPath]

	// If file changed after fix, reset lint cache
	if exists && entry.ContentHash != newHash {
		c.log().Debug("file modified by fix, resetting lint cache",
			zap.String("file", relPath),
			zap.String("tool", tool))
		c.data.Entries[relPath] = FileEntry{
			ContentHash: newHash,
			Lint:        []string{},
			Fix:         []string{tool},
		}
	} else {
		// File unchanged or doesn't exist, just add to fix list
		if !exists {
			entry = FileEntry{
				ContentHash: newHash,
				Lint:        []string{},
				Fix:         []string{},
			}
		}
		if !slices.Contains(entry.Fix, tool) {
			entry.Fix = append(entry.Fix, tool)
		}
		c.data.Entries[relPath] = entry
	}

	return nil
}

// GetStats returns cache statistics
func (c *Cache) GetStats() Stats {
	return Stats{
		Hits:   c.hits.Load(),
		Misses: c.misses.Load(),
	}
}

// Clear removes all cache entries.
//
// The file is deleted before the save rather than overwritten by it. Save folds
// in whatever is on disk, and an emptied map carries no tombstones, so the merge
// used to copy every entry Clear had just dropped straight back and rewrite it —
// `datamitsu cache clear` reported success and cleared nothing. Removing the file
// leaves the merge with nothing to find.
func (c *Cache) Clear() error {
	c.mu.Lock()
	c.data = &File{
		Version:         "",
		InvalidationKey: c.invalidationKey,
		ProjectPath:     c.projectPath,
		LastPruned:      time.Now(),
		Entries:         make(map[string]FileEntry),
		Verdicts:        make(map[string]VerdictEntry),
	}
	// Tombstones describe deletions against a file that no longer exists.
	c.deletedEntries = nil
	c.deletedVerdicts = nil
	c.mu.Unlock()

	if err := os.Remove(c.path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove cache file: %w", err)
	}
	return c.Save()
}

// cacheSemantics names what a stored pass means. It changes whenever the rule
// for recording one changes: every local build reports the version "dev", so
// the version alone would let an entry recorded under the old rule be read as
// if the new one had recorded it.
//
//   - c2v1: a per-file pass is recorded against the bytes the tool was handed,
//     never against whatever the file holds afterwards.
//   - c1v1: a lint pass means "nothing to report": for a tool with an output
//     parser it is recorded only when the parser ran and found nothing, at any
//     level, whatever the exit code.
//   - d3v1: a pass comes from a tool run without the variables that switch its
//     output format and with NO_COLOR=1 (internal/toolenv), whose output the
//     parser read without ANSI sequences. A pass recorded before could stand
//     for findings printed in a format the parser read as clean.
//   - d20v1: a fix pass follows the lint rule too: the failOn gate judges what
//     a fixer leaves behind, so a fix pass recorded over a finding below one
//     threshold would hide it from a stricter one.
//   - d8v1: the output of a tool without a parser that recognized it is read
//     by the fallback built into the binary, and its findings block a pass as
//     any others do.
//   - d9v1: config hash pins are canonical "sha256:<hex>" strings and the
//     hashType field is gone; every key that folds a pin moved.
//
// d11v1 blocks passes when a parser skip cannot be attributed to a covered canonical path.
const cacheSemantics = "d11v1"

// withoutThresholds returns cfg with no operation's failOn. A pass is recorded
// only for output with no finding of any level, which holds at every
// threshold, so editing one must not cool the cache. cfg is returned as it is
// when no operation sets one, so its key does not move.
func withoutThresholds(cfg config.Config) config.Config {
	set := false
	for _, tool := range cfg.Tools {
		for _, op := range tool.Operations {
			set = set || op.FailOn != ""
		}
	}
	if !set {
		return cfg
	}
	tools := make(config.MapOfTools, len(cfg.Tools))
	for name, tool := range cfg.Tools {
		if tool.Operations == nil {
			tools[name] = tool
			continue
		}
		ops := make(map[config.OperationType]config.ToolOperation, len(tool.Operations))
		for kind, op := range tool.Operations {
			op.FailOn = ""
			ops[kind] = op
		}
		tool.Operations = ops
		tools[name] = tool
	}
	cfg.Tools = tools
	return cfg
}

// embeddedParserKey identifies the fallback parser module the binary embeds.
// Every development build reports the version "dev", and a pass recorded over
// what one build's fallback parsed must not be replayed by a build whose
// fallback parses differently.
var embeddedParserKey = embedded.ContentKey

// calculateInvalidationKey calculates an XXH3-128 hash from the datamitsu
// version, the cache semantics, the embedded fallback parser, the full config
// JSON and the selected tools.
//
// invalidateOn used to be folded in here and no longer is. It was broken —
// paths resolved against the git root, so packages/*/tsconfig.json read as
// missing and never changed the key — and even repaired it was the wrong shape:
// a global key means editing one nested config resets the entire cache file for
// every tool. It is now a per-unit guard in the verdict cache, where a changed
// input invalidates the unit it belongs to and nothing else.
func calculateInvalidationKey(
	cfg config.Config,
	selectedTools []string,
) (string, error) {
	// Build a single byte slice with all components separated by \0
	var parts [][]byte

	parts = append(parts, []byte(ldflags.Version), []byte(cacheSemantics), []byte(embeddedParserKey()))

	// Add config hash (serialize entire config)
	configBytes, err := json.Marshal(withoutThresholds(cfg))
	if err != nil {
		return "", fmt.Errorf("failed to marshal config: %w", err)
	}
	parts = append(parts, configBytes)

	// Add selected tools (sorted for deterministic key)
	if len(selectedTools) > 0 {
		sortedTools := make([]string, len(selectedTools))
		copy(sortedTools, selectedTools)
		slices.Sort(sortedTools)
		for _, tool := range sortedTools {
			parts = append(parts, []byte(tool))
		}
	}

	return digest.XXH3Multi(parts...).Hex(), nil
}

// hashFile calculates XXH3-128 hash of a file's contents
func hashFile(path string) (string, error) {
	cntHashFile.Add(1)

	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open file for hashing: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()

	d, err := digest.XXH3Reader(f)
	return d.Hex(), err
}

func pathEqualFold(a, b string) bool {
	return strings.EqualFold(a, b)
}

func validateCacheDir(cacheDir string) error {
	cleaned := filepath.Clean(cacheDir)
	if cleaned == "" || cleaned == "." || !filepath.IsAbs(cleaned) {
		return fmt.Errorf("refusing to clear: invalid cache directory %q", cacheDir)
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		home = filepath.Clean(home)
	}
	volume := filepath.VolumeName(cleaned)
	sep := string(filepath.Separator)
	if cleaned == "/" || pathEqualFold(cleaned, home) ||
		pathEqualFold(cleaned, volume+sep) ||
		(volume != "" && pathEqualFold(cleaned, volume)) ||
		(home != "" && strings.HasPrefix(strings.ToLower(home), strings.ToLower(cleaned+sep))) {
		return fmt.Errorf("refusing to clear dangerous path: %s", cleaned)
	}
	return nil
}

// ClearAll removes all project caches from the cache directory
func ClearAll(cacheDir string) error {
	if err := validateCacheDir(cacheDir); err != nil {
		return err
	}
	projectsDir := filepath.Join(cacheDir, "projects")
	if err := os.RemoveAll(projectsDir); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove projects cache directory: %w", err)
	}
	// The evaluated-config artifacts live in a sibling tree, so "clear the cache"
	// has to name it explicitly or a stale-looking config survives the clear.
	return configcache.ClearAll(cacheDir)
}

// ClearProject removes the entire project cache directory (lint/fix + tool caches)
func ClearProject(cacheDir string, projectPath string) error {
	if err := validateCacheDir(cacheDir); err != nil {
		return err
	}
	projectHash := env.HashProjectPath(projectPath)
	projectDir := filepath.Join(cacheDir, "projects", projectHash)
	if err := os.RemoveAll(projectDir); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove project directory: %w", err)
	}
	if !filepath.IsAbs(projectPath) {
		return nil // not a git root: nothing was written under the projects namespace
	}
	return configcache.ClearProject(cacheDir, projectPath)
}

// MarkDirty marks cache as needing save (non-blocking)
func (c *Cache) MarkDirty() {
	c.dirty.Store(true)
	c.debounceSave()
}

// Shutdown ensures final save before exit
func (c *Cache) Shutdown() {
	c.shutdownOnce.Do(func() {
		// A Cache built as a bare struct literal (tests) has no shutdown channel;
		// closing a nil channel panics, and Shutdown must stay callable so the
		// debounce timer can always be stopped before its owner goes away.
		if c.shutdownCh != nil {
			close(c.shutdownCh)
		}

		c.saveTimerMu.Lock()
		if c.saveTimer != nil {
			c.saveTimer.Stop()
		}
		c.saveTimerMu.Unlock()

		c.flushMu.Lock()
		defer c.flushMu.Unlock()
		if c.dirty.Swap(false) {
			if err := c.Save(); err != nil {
				c.logSaveError("final save failed", err)
			}
		}
	})
}

// logSaveError logs a failed background save. A yield is the mode working, and
// the process that turned it on reports it itself, so it stays at debug.
func (c *Cache) logSaveError(msg string, err error) {
	if errors.Is(err, ErrForeignKey) {
		c.log().Debug(msg, zap.Error(err))
		return
	}
	c.log().Warn(msg, zap.Error(err))
}

// log returns the cache logger, falling back to a no-op logger when the Cache
// was built without one. debounceSave logs from a timer goroutine that outlives
// the call that scheduled it, and a nil deref there kills the process rather
// than failing a single operation — so logging must never assume a logger.
func (c *Cache) log() *zap.Logger {
	if c.logger == nil {
		return zap.NewNop()
	}
	return c.logger
}

// debounceSave triggers delayed save (coalesces rapid changes)
func (c *Cache) debounceSave() {
	c.saveTimerMu.Lock()
	defer c.saveTimerMu.Unlock()

	if c.saveTimer != nil {
		c.saveTimer.Stop()
	}

	c.saveTimer = time.AfterFunc(100*time.Millisecond, func() {
		c.flushMu.Lock()
		defer c.flushMu.Unlock()
		if c.dirty.Swap(false) {
			if err := c.Save(); err != nil {
				c.logSaveError("async save failed", err)
			}
		}
	})
}

// mergeFromDisk reconciles in-memory state with whatever is on disk now.
// Read-modify-write is not atomic across processes, so interleaving can still
// lose a write; correctness rests on the mismatch rules below, not on mutual
// exclusion.
func (c *Cache) mergeFromDisk() error {
	defer trace.Start(trace.CatCache, "cache.mergeFromDisk").End()

	f, err := os.Open(c.path)
	if err != nil {
		return nil // no file yet: nothing to merge
	}
	defer func() { _ = f.Close() }()

	onDisk, err := io.ReadAll(f)
	if err != nil {
		return nil // unreadable is not fatal; we still write ours
	}
	var disk File
	if err := msgpack.Unmarshal(onDisk, &disk); err != nil {
		return nil // corrupt on disk: ours replaces it
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	// A different key means the file belongs to another config. Load already
	// discarded it in memory, so this process owns the file now: skip the merge
	// and let our data replace it. Refusing instead would wedge every later save,
	// because nothing ever rewrites the on-disk key — one version bump or config
	// edit and the cache never warms again. A long-lived process opts out: its
	// key is the stale one, and the CLI owns the file (SetYieldToForeignKey).
	if disk.InvalidationKey != "" && disk.InvalidationKey != c.invalidationKey {
		if _, superseded := c.supersededKeys[disk.InvalidationKey]; c.yieldToForeignKey.Load() && !superseded {
			return &ForeignKeyError{DiskVersion: disk.Version}
		}
		return nil
	}

	for path, diskEntry := range disk.Entries {
		if _, gone := c.deletedEntries[path]; gone {
			continue
		}
		ours, ok := c.data.Entries[path]
		if !ok {
			c.data.Entries[path] = diskEntry
			continue
		}
		if ours.ContentHash != diskEntry.ContentHash {
			// Two views of one file's content cannot be reconciled: FileEntry
			// carries no timestamp, so "newer" is undecidable, and keeping either
			// list would attribute passing tools to content they never saw.
			delete(c.data.Entries, path)
			continue
		}
		ours.Lint = unionStrings(ours.Lint, diskEntry.Lint)
		ours.Fix = unionStrings(ours.Fix, diskEntry.Fix)
		c.data.Entries[path] = ours
	}

	if c.data.Verdicts == nil {
		c.data.Verdicts = make(map[string]VerdictEntry)
	}
	now := time.Now()
	for key, diskEntry := range disk.Verdicts {
		if _, gone := c.deletedVerdicts[key]; gone {
			continue
		}
		// Clamp a future timestamp: a backwards clock jump would otherwise let a
		// stale entry win every comparison and never expire.
		if diskEntry.ValidatedAt.After(now) {
			diskEntry.ValidatedAt = now
		}
		ours, ok := c.data.Verdicts[key]
		if !ok || diskEntry.ValidatedAt.After(ours.ValidatedAt) {
			c.data.Verdicts[key] = diskEntry
		}
	}

	return nil
}

func unionStrings(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, v := range list {
			if _, dup := seen[v]; dup {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}
