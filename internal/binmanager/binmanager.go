// Package binmanager downloads, verifies, installs and executes managed
// binaries, bundles and runtime apps across platforms.
package binmanager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/datamitsu/datamitsu/internal/env"
	"github.com/datamitsu/datamitsu/internal/httpx"
	"github.com/datamitsu/datamitsu/internal/installstate"
	"github.com/datamitsu/datamitsu/internal/launch"
	"github.com/datamitsu/datamitsu/internal/logger"
	"github.com/datamitsu/datamitsu/internal/prepare"
	"github.com/datamitsu/datamitsu/internal/provision"
	"github.com/datamitsu/datamitsu/internal/runtimeconfig"
	"github.com/datamitsu/datamitsu/internal/storelock"
	"github.com/datamitsu/datamitsu/internal/syslist"
	"github.com/datamitsu/datamitsu/internal/target"
	"github.com/datamitsu/datamitsu/internal/trace"
	"github.com/datamitsu/datamitsu/internal/ui"
	"github.com/datamitsu/datamitsu/internal/uievent"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
)

var log = logger.Logger.With(zap.Namespace("binmanager"))

// networkDownloads counts every entry into a binary download path,
// process-wide. It exists as a guard for the side-effect-free resolution path
// (ResolveCommandInfo): a refactor that reintroduces a fetch there flips this
// counter and fails the guard test deterministically — including offline,
// where the fetch would error for an unrelated reason and hide the regression.
var networkDownloads atomic.Int64

// NetworkDownloads reports how many binary downloads have been started in this
// process. Test-visible guard, not part of the runtime contract.
func NetworkDownloads() int64 { return networkDownloads.Load() }

// MapOfBinaries maps OS and architecture to the binaries available for it.
type MapOfBinaries = map[syslist.OsType]map[syslist.ArchType]map[string]BinaryOsArchInfo

// MapOfApps maps an app name to its App definition.
type MapOfApps = map[string]App

// AppConfigBinary configures an app distributed as a per-platform downloadable binary.
type AppConfigBinary struct {
	Binaries MapOfBinaries `json:"binaries"`
	Version  string        `json:"version,omitempty"`
}

// AppConfigUV configures a Python tool installed under the uv-managed runtime.
type AppConfigUV struct {
	PackageName    string            `json:"packageName"`
	Version        string            `json:"version"`
	Runtime        string            `json:"runtime,omitempty"`
	LockFile       string            `json:"lockFile,omitempty"`
	RequiresPython string            `json:"requiresPython,omitempty"`
	Dependencies   map[string]string `json:"dependencies,omitempty"`
}

// AppConfigNode configures an npm tool installed under the archive-based node
// runtime (kind "node"). Node apps are pnpm-installed npm packages; node itself
// is acquired as a direct, hash-pinned archive (see runtimemanager/node.go).
type AppConfigNode struct {
	PackageName  string            `json:"packageName"`
	Version      string            `json:"version"`
	BinPath      string            `json:"binPath"`
	Runtime      string            `json:"runtime,omitempty"`
	LockFile     string            `json:"lockFile,omitempty"`
	Dependencies map[string]string `json:"dependencies,omitempty"`
}

// AppConfigBun configures an npm tool installed by pnpm and executed with Bun.
type AppConfigBun struct {
	PackageName  string            `json:"packageName"`
	Version      string            `json:"version"`
	BinPath      string            `json:"binPath"`
	Runtime      string            `json:"runtime,omitempty"`
	LockFile     string            `json:"lockFile,omitempty"`
	Dependencies map[string]string `json:"dependencies,omitempty"`
}

// AppConfigJVM configures a JAR-based tool run under the managed JVM runtime.
type AppConfigJVM struct {
	JarURL    string `json:"jarUrl"`
	JarHash   string `json:"jarHash"`
	Version   string `json:"version"`
	Runtime   string `json:"runtime,omitempty"`
	MainClass string `json:"mainClass,omitempty"`
}

// AppConfigGo configures a Go tool installed under the managed Go runtime.
type AppConfigGo struct {
	PackageName string `json:"packageName"`
	Version     string `json:"version"`
	Runtime     string `json:"runtime,omitempty"`
	LockFile    string `json:"lockFile,omitempty"`
}

// AppConfigShell configures an app that resolves to a shell command on PATH.
type AppConfigShell struct {
	Name string   `json:"name"`
	Args []string `json:"args,omitempty"`
}

// AppVersionCheck configures how an app's version is verified, or disables the check.
type AppVersionCheck struct {
	Disabled bool     `json:"disabled,omitempty"`
	Args     []string `json:"args,omitempty"`
}

// App is the registry definition of a managed application across its supported kinds.
type App struct {
	// Required binary (downloaded during Install())
	// Optional binaries are downloaded only on first access via GetBinaryPath()
	// Dependencies are installed even when optional.
	Required bool `json:"required,omitempty"`

	// Lazy defers installation: the app is NOT installed during `datamitsu init`,
	// even when it declares Links, and is installed only on first `datamitsu exec`.
	// Its `.datamitsu/` links are materialized at that point. Use for user-invoked
	// CLIs (e.g. a presentation tool) whose deps/links aren't needed until run.
	// Apps consumed by hooks, tools, or ManagedConfig must stay eager (Lazy=false),
	// since smart-init can't otherwise see those references.
	// A selected app's dependsOn closure overrides Lazy on its dependencies.
	Lazy bool `json:"lazy,omitempty"`

	Description  string           `json:"description,omitempty"`
	VersionCheck *AppVersionCheck `json:"versionCheck,omitempty"`
	// DependsOn lists the app's direct dependency edges. In config JSON each
	// entry is an app name or an { app, as } object; in Go it is normalized to
	// AppDependency (alias defaults to the app name). Consumers that only need
	// names read DependencyNames(); bindings resolve through the alias.
	DependsOn []AppDependency `json:"dependsOn,omitempty"`

	// OfficialURL is where a person reads about this app: its documentation, its
	// repository, its package page. It is a link for people — nothing downloads
	// it, runs it, or verifies it, and it never takes part in an install. Leave it
	// out and config resolution derives one from what the app already declares
	// (DeriveOfficialURL), marking it with OfficialURLDerived so a surface can say
	// which kind of link it is showing.
	OfficialURL        string `json:"officialUrl,omitempty"`
	OfficialURLDerived bool   `json:"officialUrlDerived,omitempty"`

	Binary *AppConfigBinary `json:"binary,omitempty"`
	Bun    *AppConfigBun    `json:"bun,omitempty"`
	Uv     *AppConfigUV     `json:"uv,omitempty"`
	Node   *AppConfigNode   `json:"node,omitempty"`
	Jvm    *AppConfigJVM    `json:"jvm,omitempty"`
	Go     *AppConfigGo     `json:"go,omitempty"`
	Shell  *AppConfigShell  `json:"shell,omitempty"`

	// Env holds user-defined environment variables applied to all app kinds, both
	// at install time (bun/uv/node/go) and run time. Values support ${STORE} and
	// ${APP_DIR} placeholders. Keys already set by datamitsu/the runtime win.
	Env map[string]string `json:"env,omitempty"`

	RuntimeEnv map[string]string `json:"runtimeEnv,omitempty"`

	// Caches lists named, isolated execution cache slots; default is implicit.
	Caches []string `json:"caches,omitempty"`

	Files    map[string]string       `json:"files,omitempty"`
	Links    map[string]string       `json:"links,omitempty"`
	Archives map[string]*ArchiveSpec `json:"archives,omitempty"`

	// Prepare declares the app's one-time preparation step: after the app and
	// its whole dependsOn closure are installed, the step runs once and fills
	// the prepared state ({store}/.prepared/<app>/<key>/out) that run time
	// exposes as ${APP_PREPARED}. Nil means the app needs no step; installed
	// and ready then coincide.
	Prepare *AppPrepare `json:"prepare,omitempty"`
}

// ArchiveSpec represents an archive that can be extracted into an app's install directory.
// Supports inline (brotli-compressed tar) and external (URL with hash) formats.
type ArchiveSpec struct {
	Inline string         `json:"inline,omitempty"`
	URL    string         `json:"url,omitempty"`
	Hash   string         `json:"hash,omitempty"`
	Format BinContentType `json:"format,omitempty"`
}

// IsInline reports whether the archive is supplied inline rather than by URL.
func (a *ArchiveSpec) IsInline() bool {
	return a.Inline != "" && a.URL == ""
}

// IsExternal reports whether the archive is fetched from an external URL.
func (a *ArchiveSpec) IsExternal() bool {
	return a.URL != "" && a.Inline == ""
}

// RuntimeAppManager handles runtime-managed applications (uv, node, jvm, go).
// Implemented by runtimemanager.RuntimeManager to avoid circular imports.
type RuntimeAppManager interface {
	RuntimeDefinitions() json.RawMessage
	GetCommandInfo(ctx context.Context, appName string, app App) (*CommandInfo, error)
	// ResolveCommandInfo returns the same CommandInfo without installing
	// anything: no download, no subprocess. Takes no context because it cannot
	// block on I/O worth cancelling.
	ResolveCommandInfo(appName string, app App) (*CommandInfo, error)
	ComputeAppPath(appName string, app App) (string, error)
}

// PreparePathPrefixer is the optional seam a prepare step uses when the
// resolved CommandInfo carries no runtime-owned PATH prefix: under a
// relative DATAMITSU_CACHE_DIR the resolve path drops its relative
// components (its answer is persisted into the farm manifest, where a
// relative entry would be worse than none), but a prepare step runs once,
// from a staging workdir, with the app installed — the components are valid
// for that run and must reach the step, absolutized. runtimemanager.
// RuntimeManager implements it; test doubles need not.
type PreparePathPrefixer interface {
	ResolvePreparePathPrefix(appName string, app App) string
}

// BinManager downloads, verifies, installs and runs managed apps and bundles.
type BinManager struct {
	mapOfApps      MapOfApps
	mapOfBundles   MapOfBundles
	runtimeManager RuntimeAppManager
	resolver       *target.Resolver
	toolCacheRoot  string

	// downloadGroup coalesces concurrent downloads of the same binary so that
	// N parallel GetBinaryPath calls for one uninstalled binary trigger exactly
	// one download (keyed by binary name).
	downloadGroup singleflight.Group
}

// New creates a BinManager for the given apps and bundles using the host target resolver.
func New(mapOfApps MapOfApps, mapOfBundles MapOfBundles, runtimeManager RuntimeAppManager) *BinManager {
	return &BinManager{
		toolCacheRoot:  "",
		downloadGroup:  singleflight.Group{},
		mapOfApps:      mapOfApps,
		mapOfBundles:   mapOfBundles,
		runtimeManager: runtimeManager,
		resolver:       target.NewResolver(target.HostTarget()),
	}
}

// NewWithResolver creates a BinManager with a custom resolver (for testing).
func NewWithResolver(mapOfApps MapOfApps, mapOfBundles MapOfBundles, runtimeManager RuntimeAppManager, resolver *target.Resolver) *BinManager {
	return &BinManager{
		toolCacheRoot:  "",
		downloadGroup:  singleflight.Group{},
		mapOfApps:      mapOfApps,
		mapOfBundles:   mapOfBundles,
		runtimeManager: runtimeManager,
		resolver:       resolver,
	}
}

// SetToolCacheRoot supplies the caller's checkout root without coupling app resolution to discovery.
// Configure it before concurrent use. Unset managers use the current directory.
func (bm *BinManager) SetToolCacheRoot(root string) {
	bm.toolCacheRoot = root
}

// parseBinaryCandidates converts the nested storage map (os -> arch -> libc -> BinaryOsArchInfo)
// into a flat list of Candidate structs for the resolver.
func parseBinaryCandidates(binaries MapOfBinaries) []target.Candidate {
	var candidates []target.Candidate
	for osType, archMap := range binaries {
		for archType, libcMap := range archMap {
			for libc, info := range libcMap {
				infoCopy := info
				candidates = append(candidates, target.Candidate{
					Target: target.Target{
						OS:   string(osType),
						Arch: string(archType),
						Libc: target.LibcType(libc),
					},
					Info: &infoCopy,
				})
			}
		}
	}
	return candidates
}

// resolveInstallTimeoutSeconds returns the effective per-app install timeout in
// seconds, read through runtimeconfig (the single source of truth) rather than
// env directly. It falls back to a fresh Compute() when runtimeconfig.Init() has
// not run (e.g. unit tests constructing a BinManager directly), mirroring the
// engine's configinputs fallback.
func resolveInstallTimeoutSeconds() int {
	eff, err := runtimeconfig.Get()
	if err != nil {
		eff = runtimeconfig.Compute()
	}
	return eff.InstallTimeoutSeconds
}

// newInstallContext derives a context carrying the effective per-app install
// timeout. A configured value of 0 disables the deadline: the returned context
// is cancelable but never expires. timeoutSec is returned so callers can render
// a precise "timed out after Ns" message. Callers MUST always call cancel
// (defer cancel()).
func newInstallContext(parent context.Context) (ctx context.Context, cancel context.CancelFunc, timeoutSec int) {
	timeoutSec = resolveInstallTimeoutSeconds()
	if timeoutSec <= 0 {
		ctx, cancel = context.WithCancel(parent)
		return ctx, cancel, 0
	}
	ctx, cancel = context.WithTimeout(parent, time.Duration(timeoutSec)*time.Second)
	return ctx, cancel, timeoutSec
}

// wrapInstallTimeout turns a context-deadline failure from an install download
// into a clear, user-facing timeout message. Non-timeout errors (and nil) pass
// through unchanged.
func wrapInstallTimeout(err error, timeoutSec int) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("installation timed out after %ds: %w", timeoutSec, err)
	}
	return err
}

// DownloadResult records the outcome of downloading a single named binary.
// Its JSON representation is used by the provisioning worker transport.
type DownloadResult struct {
	Name  string `json:"name"`
	Error error  `json:"-"`
}

// SkippedBinary records a binary that was not installed, with the reason
// (typically "binary 'X' is not available for <host>").
type SkippedBinary struct {
	Name   string
	Reason string
}

// InstallStats summarizes the results of an install run across all binaries.
// The results also include the binaries' app dependencies, of any kind.
type InstallStats struct {
	Skipped       []SkippedBinary
	AlreadyCached []string
	Downloaded    []string
	Failed        []DownloadResult
}

// WithInstalledBinarySource holds the binary target lock while a caller reads its installed payload.
func (bm *BinManager) WithInstalledBinarySource(ctx context.Context, name string, use func(string) error) error {
	if use == nil {
		return errors.New("binary source callback is required")
	}
	if err := env.RejectInstallChild("binary installation"); err != nil {
		return err
	}
	installPath, info, err := bm.binaryInstall(name)
	if err != nil {
		return err
	}
	storeRoot := env.GetStorePath()
	leaseCtx, releaseLease, err := bm.withStoreLease(ctx)
	if err != nil {
		return fmt.Errorf("acquire store lease: %w", err)
	}
	defer releaseLease()
	relative, err := filepath.Rel(storeRoot, installPath)
	if err != nil {
		return fmt.Errorf("resolve binary source target: %w", err)
	}
	if _, err := storelock.ValidateTarget(storeRoot, relative); err != nil {
		return fmt.Errorf("resolve binary source target: %w", err)
	}
	_, releaseTarget, err := installstate.Acquire(leaseCtx, storeRoot, relative, "binary source "+name)
	if err != nil {
		return fmt.Errorf("lock binary source target: %w", err)
	}
	defer releaseTarget()
	if err := checkInstalledBinary(name, installPath, info); err != nil {
		return err
	}
	if info.ExtractDir {
		return use(installPath)
	}
	return use(singleFileCommandPath(installPath, name, runtime.GOOS))
}

// InstallWithConcurrency installs binaries with the requested concurrency.
// The selected binaries' dependency closure is installed as well.
func (bm *BinManager) InstallWithConcurrency(ctx context.Context, includeOptional bool, concurrency int, failOnError bool) (InstallStats, error) {
	var stats InstallStats
	handled, err := bm.callProvision(ctx, "install-concurrency", nil, "", includeOptional, concurrency, failOnError, &stats)
	if handled || err != nil {
		return stats, err
	}
	leaseCtx, releaseLease, err := bm.withStoreLease(ctx)
	if err != nil {
		return stats, err
	}
	defer releaseLease()
	ctx = leaseCtx
	defer trace.Start(trace.CatInstall, "binmanager.installAll").EndWith(trace.A("concurrency", concurrency))

	stats = InstallStats{
		Skipped:       []SkippedBinary{},
		AlreadyCached: []string{},
		Downloaded:    []string{},
		Failed:        []DownloadResult{},
	}

	names, err := bm.binaryInstallNames(includeOptional)
	if err != nil {
		return stats, err
	}
	var toDownload []string
	for _, name := range names {
		app := bm.mapOfApps[name]
		if app.Binary == nil {
			_, installed, resolveErr := bm.ResolveCommandInfo(name)
			if resolveErr == nil && installed {
				stats.AlreadyCached = append(stats.AlreadyCached, name)
			} else {
				toDownload = append(toDownload, name)
			}
			continue
		}

		installPath, info, err := bm.binaryInstall(name)
		if err != nil {
			stats.Skipped = append(stats.Skipped, SkippedBinary{Name: name, Reason: err.Error()})
			continue
		}

		if checkInstalledBinary(name, installPath, info) == nil {
			stats.AlreadyCached = append(stats.AlreadyCached, name)
			continue
		}

		toDownload = append(toDownload, name)
	}

	if len(toDownload) == 0 {
		// Everything was already cached: still materialize the dependency
		// links of the whole selection — a cached root with a newly added,
		// already-cached dependency needs its directory too.
		if err := bm.materializeDependencyPaths(ctx, names, nil); err != nil {
			return stats, err
		}
		return stats, nil
	}

	jobs := make(chan string, len(toDownload))
	results := make(chan DownloadResult, len(toDownload))

	var wg sync.WaitGroup

	for range max(1, concurrency) {
		wg.Go(func() {
			for name := range jobs {
				_, err := bm.getCommandInfo(ctx, name)
				results <- DownloadResult{
					Name:  name,
					Error: err,
				}

				if failOnError && err != nil {
					return
				}
			}
		})
	}

	for _, name := range toDownload {
		jobs <- name
	}
	close(jobs)

	wg.Wait()
	close(results)

	for result := range results {
		if result.Error != nil {
			stats.Failed = append(stats.Failed, result)
			if failOnError {
				return stats, fmt.Errorf("failed to download %s: %w", result.Name, result.Error)
			}
		} else {
			stats.Downloaded = append(stats.Downloaded, result.Name)
		}
	}
	// Every install finished: materialize the dependency links of the whole
	// selection — cached roots too (a cached root with a newly added
	// dependency needs its directory as much as a downloaded one) — against
	// fully installed targets (the workers resolved them read-only).
	if len(stats.Failed) == 0 || !failOnError {
		if err := bm.materializeDependencyPaths(ctx, names, nil); err != nil {
			return stats, err
		}
	}

	return stats, nil
}

// Install downloads and caches only required binaries (Required: true)
// The required binaries' dependsOn closure is installed too.
func (bm *BinManager) Install(ctx context.Context) error {
	if handled, err := bm.callProvision(ctx, "install", nil, "", false, 0, true, nil); handled || err != nil {
		return err
	}
	leaseCtx, releaseLease, err := bm.withStoreLease(ctx)
	if err != nil {
		return err
	}
	defer releaseLease()
	ctx = leaseCtx
	return bm.installInternal(ctx, false)
}

// GetBinaryPath returns the path to a binary, downloading it if necessary (lazy loading)
func (bm *BinManager) GetBinaryPath(ctx context.Context, name string) (string, error) {
	if _, err := bm.getBinaryPath(name); err != nil {
		return "", err
	}
	info, err := bm.GetCommandInfo(ctx, name)
	if err != nil {
		return "", err
	}
	return info.Command, nil
}

// ensureToolsConcurrency bounds how many distinct tools EnsureTools installs in
// parallel. Same-tool concurrency cannot occur (names are deduped), and each
// install path is itself single-flighted, so this is purely a throughput knob.
const ensureToolsConcurrency = 4

// EnsureTools installs every distinct tool named in names before the caller
// runs them, so that subsequent parallel execution never triggers a lazy,
// racy install. Names are deduplicated; each distinct tool is resolved once via
// getCommandInfo, which installs binaries (through getOrInstallBinaryPath) and bun/uv/node/
// go/jvm runtime apps (through the single-flighted runtime manager). Shell apps
// need no install and resolve cheaply.
//
// Errors are aggregated: a non-fatal failure on one tool does not abort the
// rest of the set. An unknown tool name surfaces as a clear error. An empty
// list is a no-op.
// The selected tools' dependsOn closure is included too.
func (bm *BinManager) EnsureTools(ctx context.Context, names []string) error {
	if handled, err := bm.callProvision(ctx, "ensure-tools", names, "", false, 0, true, nil); handled || err != nil {
		return err
	}
	leaseCtx, releaseLease, err := bm.withStoreLease(ctx)
	if err != nil {
		return err
	}
	defer releaseLease()
	ctx = leaseCtx
	// Expand dependencies and deduplicate while preserving determinism.
	distinct, closureErr := AppDependencyClosure(bm.mapOfApps, names)

	if len(distinct) == 0 {
		return closureErr
	}

	concurrency := min(len(distinct), ensureToolsConcurrency)

	jobs := make(chan string)
	errs := make([]error, len(distinct))
	idxOf := make(map[string]int, len(distinct))
	for i, name := range distinct {
		idxOf[name] = i
	}

	var wg sync.WaitGroup
	for range concurrency {
		wg.Go(func() {
			for name := range jobs {
				if err := ctx.Err(); err != nil {
					errs[idxOf[name]] = err
					continue
				}
				if _, err := bm.getCommandInfo(ctx, name); err != nil {
					errs[idxOf[name]] = fmt.Errorf("failed to ensure tool %q: %w", name, err)
				}
			}
		})
	}

	var pending []string
	if provision.HasProgress(ctx) {
		for _, name := range distinct {
			if !bm.AppInstalled(name) {
				pending = append(pending, name)
			}
		}
	}
	reportQueue := func() {
		var detail string
		if n := len(pending); n != 0 {
			shown := min(n, 3)
			detail = fmt.Sprintf("queued %d: %s", n, strings.Join(pending[:shown], ", "))
			if n > shown {
				detail += fmt.Sprintf(" +%d", n-shown)
			}
		}
		_ = provision.Progress(ctx, uievent.Event{
			InputSkipped:    0,
			OpID:            "",
			TS:              0,
			Status:          "",
			ThrottleID:      "",
			Op:              "",
			Tool:            "",
			Dir:             "",
			Name:            "",
			BytesDone:       0,
			BytesTotal:      0,
			Percent:         0,
			Index:           0,
			Total:           0,
			Success:         nil,
			DurationMs:      0,
			Level:           "",
			Tools:           0,
			Runs:            0,
			Failed:          0,
			Skipped:         0,
			Cancelled:       nil,
			Complete:        nil,
			Format:          "",
			Path:            "",
			File:            "",
			Row:             0,
			Col:             0,
			EndRow:          0,
			EndCol:          0,
			Severity:        "",
			Code:            "",
			Source:          "",
			Fingerprint:     "",
			Provenance:      "",
			Reported:        nil,
			Gates:           nil,
			Baselined:       false,
			FindingsError:   nil,
			FindingsWarning: nil,
			FindingsInfo:    nil,
			FindingsHint:    nil,
			Cached:          nil,
			Schema:          "",
			Events:          "",
			Annotations:     "",
			Type:            provision.QueueProgressType, Msg: detail,
		})
	}
	if len(pending) > 0 {
		reportQueue()
	}
	for _, name := range distinct {
		jobs <- name
		if len(pending) > 0 && pending[0] == name {
			pending = pending[1:]
			reportQueue()
		}
	}
	close(jobs)
	wg.Wait()

	// Barrier passed: every install in the set finished. If any failed, the
	// run is already lost (the caller fails on the join below), and no step
	// should start against a half-installed closure.
	if installErr := errors.Join(closureErr, errors.Join(errs...)); installErr != nil {
		return installErr
	}
	// Every install in the set finished: materialize the dependency links
	// now, against fully installed targets (the workers resolved them
	// read-only).
	if err := bm.materializeDependencyPaths(ctx, distinct, nil); err != nil {
		return err
	}
	// Prepare the closure's steps, dependencies first. The closure order is
	// already dependencies-first, so one pass is enough; a step never starts
	// while another member of its closure is still installing.
	for _, name := range distinct {
		if app, ok := bm.mapOfApps[name]; ok && app.Prepare != nil {
			if err := bm.runPrepareStep(ctx, name); err != nil {
				return fmt.Errorf("failed to ensure tool %q: %w", name, err)
			}
		}
	}

	return nil
}

// GetCommandInfo returns command information for executing an application
// and leaves it ready: after the closure is installed, every member with a
// declared prepare step has run it (dependencies first). Works with all
// application types: binary, shell, bun, uv, node, jvm, go.
func (bm *BinManager) GetCommandInfo(ctx context.Context, appName string) (*CommandInfo, error) {
	var info *CommandInfo
	if handled, err := bm.callProvision(ctx, "get-command-info", nil, appName, false, 0, true, &info); handled || err != nil {
		return info, err
	}
	leaseCtx, releaseLease, err := bm.withStoreLease(ctx)
	if err != nil {
		return nil, err
	}
	defer releaseLease()
	ctx = leaseCtx
	info, err = bm.getCommandInfoInstallOnly(ctx, appName)
	if err != nil {
		return nil, err
	}
	if err := bm.EnsurePrepared(ctx, appName); err != nil {
		return nil, err
	}
	return info, nil
}

// GetCommandInfoInstallOnly installs the app and its closure but skips the
// prepare steps. Maintainer commands use it (config lockfile regenerates
// locks, verify-all only checks versions): their work does not need prepared
// state, and skipping it keeps a version sweep from re-downloading a schema
// catalog just to print a version.
func (bm *BinManager) GetCommandInfoInstallOnly(ctx context.Context, appName string) (*CommandInfo, error) {
	var info CommandInfo
	if handled, err := bm.callProvision(ctx, "get-command-info-install-only", nil, appName, false, 0, true, &info); handled || err != nil {
		return &info, err
	}
	leaseCtx, releaseLease, err := bm.withStoreLease(ctx)
	if err != nil {
		return nil, err
	}
	defer releaseLease()
	ctx = leaseCtx
	return bm.getCommandInfoInstallOnly(ctx, appName)
}

// ResolveCommandInfo answers "where would this app be, and is it there?"
// without touching the network. It returns the same CommandInfo shape
// GetCommandInfo does — including the merged app Env and RuntimeEnv — plus
// whether the app and its dependencies currently exist on disk.
//
// This is an addition, not a replacement: GetCommandInfo still installs. The
// two differ only in side effects, so an app that reports installed=true here
// runs from exactly the path GetCommandInfo would hand the exec path.
//
// Shell commands need no store check: their
// executable is found through the inherited PATH at spawn time, so there is no
// store path to stat.
// Dependency health paths are included even when dependencies have no farm entry.
func (bm *BinManager) ResolveCommandInfo(appName string) (*CommandInfo, bool, error) {
	names, err := AppDependencyClosure(bm.mapOfApps, []string{appName})
	if err != nil {
		return nil, false, err
	}
	var required []string
	var depMarkers []string
	installed := true
	for _, name := range names {
		info, present, err := bm.resolveCommandInfo(name)
		if err != nil {
			if name == appName {
				return nil, false, err
			}
			return nil, false, fmt.Errorf("resolve dependency %q: %w", name, err)
		}
		installed = installed && present
		if name == appName {
			// Only the root's dependency PATH directory is a health path: the dependencies are
			// reached through it and never run with directories of their own.
			pathEntries, _, _, err := bm.dependencyPathInfo(appName, &CommandInfo{Type: "", Command: "", Args: nil, Env: nil, Artifact: "", ToolCacheDir: "", ToolCacheSlots: nil, RequiredPaths: nil}, bm.resolveBindingPath, "")
			if err != nil {
				return nil, false, fmt.Errorf("app %q: %w", appName, err)
			}
			// Health paths collected so far are the dependencies' own view
			// (each already gated `installed` above); the PATH entries are the
			// root's, and the marker is the root's readiness. Only the root's
			// paths gate here — a shell dependency's bare command name is a
			// health path but never a store artifact.
			var rootMarkerPaths []string
			if app := bm.mapOfApps[appName]; app.Prepare != nil {
				if key, keyErr := bm.ComputePreparedKey(appName); keyErr == nil {
					rootMarkerPaths = append(rootMarkerPaths, filepath.Join(PreparePath(), appName, key, prepare.MarkerName))
				}
			}
			rootRequired := append(append(slices.Clone(pathEntries), rootMarkerPaths...), depMarkers...)
			info.RequiredPaths = append(slices.Clone(info.RequiredPaths), required...)
			info.RequiredPaths = append(info.RequiredPaths, pathEntries...)
			info.RequiredPaths = append(info.RequiredPaths, rootMarkerPaths...)
			pathPresent := len(rootRequired) == 0 || allPathsExist(rootRequired)
			return info, installed && pathPresent, nil
		}
		required = append(required, info.HealthPaths()...)
		// A dependency's prepare marker is readiness for the whole closure:
		// the root cannot be ready while a dependency with a declared step
		// is unprepared, or the shim would skip the repair the dependency
		// needs. The marker is a root-level gate, recorded as a health path.
		if dep := bm.mapOfApps[name]; dep.Prepare != nil {
			if key, keyErr := bm.ComputePreparedKey(name); keyErr == nil {
				depMarker := filepath.Join(PreparePath(), name, key, prepare.MarkerName)
				required = append(required, depMarker)
				depMarkers = append(depMarkers, depMarker)
			}
		}
	}
	return nil, false, fmt.Errorf("app '%s' not found in registry", appName)
}

// pathExists follows the same symlink semantics as execve. Managed paths stay
// under the store root; explicit system-runtime paths may be outside it.
func pathExists(path string) bool {
	if path == "" {
		return false
	}
	root, err := os.OpenRoot(env.GetStorePath())
	if err == nil {
		rel, relErr := filepath.Rel(root.Name(), path)
		if relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			exists := pathExistsInRoot(root, rel)
			closeErr := root.Close()
			return exists && closeErr == nil
		}
		_ = root.Close()
	}
	return pathExistsOutsideStore(path)
}

func pathExistsOutsideStore(path string) bool {
	for range 40 {
		root, err := os.OpenRoot(filepath.Dir(path))
		if err != nil {
			return false
		}
		name := filepath.Base(path)
		info, err := root.Lstat(name)
		if err != nil {
			_ = root.Close()
			return false
		}
		if info.Mode()&os.ModeSymlink == 0 {
			_, statErr := root.Stat(name)
			return statErr == nil && root.Close() == nil
		}
		target, readErr := root.Readlink(name)
		closeErr := root.Close()
		if readErr != nil || closeErr != nil {
			return false
		}
		if filepath.IsAbs(target) {
			path = target
		} else {
			path = filepath.Join(filepath.Dir(path), target)
		}
	}
	return false
}

func pathExistsInRoot(root *os.Root, path string) bool {
	for range 40 {
		info, err := root.Lstat(path)
		if err != nil {
			return false
		}
		if info.Mode()&os.ModeSymlink == 0 {
			_, err := root.Stat(path)
			return err == nil
		}
		target, err := root.Readlink(path)
		if err != nil {
			return false
		}
		if filepath.IsAbs(target) {
			target, err = filepath.Rel(root.Name(), target)
			if err != nil {
				return false
			}
		} else {
			target = filepath.Join(filepath.Dir(path), target)
		}
		path = target
	}
	return false
}

// allPathsExist reports whether every path exists. An empty list is false: an
// app with nothing to stat has not been resolved to anywhere, so it cannot be
// installed.
func allPathsExist(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, p := range paths {
		if !pathExists(p) {
			return false
		}
	}
	return true
}

// ResolvedBinaryInfo returns the BinaryOsArchInfo selected for the host
// target without downloading anything. Used by the OCI bundle seeder to
// re-verify seeded binaries against the published hash.
func (bm *BinManager) ResolvedBinaryInfo(name string) (BinaryOsArchInfo, error) {
	_, info, err := bm.getBinaryInfo(name)
	return info, err
}

// ComputeInstallPath returns the install directory path for an app without checking existence.
func (bm *BinManager) ComputeInstallPath(appName string) (string, error) {
	app, ok := bm.mapOfApps[appName]
	if !ok {
		return "", fmt.Errorf("app %q not found in registry", appName)
	}

	if app.Binary != nil {
		return bm.getInstallPath(appName)
	}

	if app.Bun != nil || app.Uv != nil || app.Node != nil || app.Jvm != nil || app.Go != nil {
		if bm.runtimeManager == nil {
			return "", fmt.Errorf("no runtime manager configured for runtime-managed app %q", appName)
		}
		return bm.runtimeManager.ComputeAppPath(appName, app)
	}

	return "", fmt.Errorf("app %q has no valid configuration for install path", appName)
}

// GetInstallRoot returns the install directory for an app, verifying it exists.
func (bm *BinManager) GetInstallRoot(appName string) (string, error) {
	installPath, err := bm.ComputeInstallPath(appName)
	if err != nil {
		return "", err
	}

	if _, err := os.Stat(installPath); err != nil {
		return "", fmt.Errorf("app %q is not installed (path %s does not exist)", appName, installPath)
	}

	return installPath, nil
}

// WriteAppFiles writes files and extracts archives into the application install directory.
//
// Initialization order:
//  1. Archives extracted first, sorted alphabetically by name. Later archives overwrite
//     files from earlier archives when paths overlap.
//  2. Files written second. Files can overwrite any content extracted from archives.
//
// This ordering means Files always take precedence over Archives, and among Archives,
// later names (alphabetically) take precedence over earlier ones for overlapping paths.
func WriteAppFiles(ctx context.Context, installPath string, files map[string]string, archives map[string]*ArchiveSpec) error {
	if err := os.MkdirAll(installPath, 0o755); err != nil {
		return fmt.Errorf("failed to create install directory: %w", err)
	}

	if len(archives) > 0 {
		if err := extractArchives(ctx, installPath, archives); err != nil {
			return fmt.Errorf("failed to extract archives: %w", err)
		}
	}

	if len(files) > 0 {
		if err := writeFiles(installPath, files); err != nil {
			return fmt.Errorf("failed to write files: %w", err)
		}
	}

	return nil
}

// extractArchives extracts all archives into installPath in alphabetical order by name.
// When multiple archives contain files at the same path, later archives (alphabetically)
// overwrite earlier ones.
func extractArchives(ctx context.Context, installPath string, archives map[string]*ArchiveSpec) error {
	defer trace.Start(trace.CatInstall, "archive.extract").EndWith(trace.A("archives", len(archives)))

	names := make([]string, 0, len(archives))
	for name := range archives {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		spec := archives[name]
		if spec == nil {
			return fmt.Errorf("archive %q: spec is nil", name)
		}

		switch {
		case spec.IsInline():
			tarData, err := DecompressArchive(spec.Inline)
			if err != nil {
				return fmt.Errorf("archive %q: failed to decompress inline archive: %w", name, err)
			}

			if _, err := extractArchiveToPath(installPath, tarData, "", BinContentTypeTar); err != nil {
				return fmt.Errorf("archive %q: failed to extract inline archive: %w", name, err)
			}

			log.Debug("extracted inline archive", zap.String("name", name), zap.String("dest", installPath))
		case spec.IsExternal():
			if err := downloadAndExtractExternalArchive(ctx, name, spec, installPath); err != nil {
				return err
			}
		default:
			return fmt.Errorf("archive %q: must have either inline or url field set", name)
		}
	}

	return nil
}

func downloadAndExtractExternalArchive(ctx context.Context, name string, spec *ArchiveSpec, installPath string) error {
	if spec.Hash == "" {
		return fmt.Errorf("archive %q: external archive must have hash field (SHA-256)", name)
	}
	if spec.Format == "" {
		return fmt.Errorf("archive %q: external archive must have format field", name)
	}

	tmpFile, err := os.CreateTemp("", "archive-*")
	if err != nil {
		return fmt.Errorf("archive %q: failed to create temp file: %w", name, err)
	}
	tmpPath := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		log.Warn("failed to close temp file", zap.String("path", tmpPath), zap.Error(err))
	}
	defer func() {
		if err := os.Remove(tmpPath); err != nil && !os.IsNotExist(err) {
			log.Warn("failed to remove temp file", zap.String("path", tmpPath), zap.Error(err))
		}
	}()

	if err := downloadFileSimple(ctx, spec.URL, tmpPath); err != nil {
		return fmt.Errorf("archive %q: download failed: %w", name, err)
	}

	if err := verifyFileHash(tmpPath, spec.Hash); err != nil {
		return fmt.Errorf("archive %q: hash verification failed: %w", name, err)
	}

	if _, err := extractArchiveToPath(installPath, nil, tmpPath, spec.Format); err != nil {
		return fmt.Errorf("archive %q: extraction failed: %w", name, err)
	}

	log.Debug("extracted external archive",
		zap.String("name", name),
		zap.String("url", spec.URL),
		zap.String("dest", installPath),
	)

	return nil
}

func writeFiles(installPath string, files map[string]string) error {
	cleanInstall := filepath.Clean(installPath)
	for filename, content := range files {
		filePath := filepath.Join(installPath, filename)
		if !strings.HasPrefix(filepath.Clean(filePath), cleanInstall+string(filepath.Separator)) {
			return fmt.Errorf("file %q escapes install directory", filename)
		}
		if dir := filepath.Dir(filePath); dir != installPath {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return fmt.Errorf("failed to create directory for file %q: %w", filename, err)
			}
		}
		if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
			return fmt.Errorf("failed to write file %q: %w", filename, err)
		}
	}
	return nil
}

func downloadFileSimple(ctx context.Context, url, destPath string) error {
	if err := httpx.GuardOffline("download of " + url); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("failed to build request: %w", err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("HTTP GET failed: %w", err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.Warn("failed to close response body", zap.Error(err))
		}
	}()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, resp.Status)
	}

	out, err := os.Create(destPath)
	if err != nil {
		return fmt.Errorf("failed to create file: %w", err)
	}
	defer func() {
		if err := out.Close(); err != nil {
			log.Warn("failed to close output file", zap.String("path", destPath), zap.Error(err))
		}
	}()

	written, err := io.Copy(out, io.LimitReader(resp.Body, MaxBinarySize+1))
	if err != nil {
		return fmt.Errorf("failed to write file: %w", err)
	}
	if written > MaxBinarySize {
		return fmt.Errorf("download exceeds maximum size of %d bytes", MaxBinarySize)
	}

	return nil
}

// AppInfo describes a registered app for listing and introspection.
type AppInfo struct {
	Name        string
	Type        string
	Command     string
	Version     string
	PackageName string
	Description string
}

// CommandInfo contains information about command for executing an application
type CommandInfo struct {
	Type    string            // "binary", "shell", "uv", "node", "jvm", "go"
	Command string            // Path to binary or command name
	Args    []string          // Additional arguments (for shell)
	Env     map[string]string // Additional env variables (for shell)

	// Artifact is the file whose presence means "this app is installed", when
	// that is not Command itself. A JVM app runs `java -jar app.jar`: Command is
	// an interpreter that a system-mode runtime may supply from PATH, so it says
	// nothing about whether the app was ever downloaded. Empty means Command is
	// the artifact.
	Artifact string

	// ToolCacheDir is the writable execution cache parent, outside installation health.
	ToolCacheDir   string
	ToolCacheSlots []string

	// RequiredPaths are the other absolute paths that must exist for the app to
	// run correctly, beyond InstalledPath.
	//
	// One path is not enough for a runtime-managed app, and each installer
	// already knows it: a UV app needs its venv interpreter as well as the
	// wrapper script (the interpreter is a symlink into the shared Python dir and
	// dangles after a partial store restore), a node app needs the installed
	// package under node_modules as well as pnpm's .bin shim, and a
	// managed-runtime app needs its runtime binary. Reporting such an app
	// installed on the strength of the wrapper alone makes the exec fail in the
	// tool's own voice — or, worse for a node .bin shim, succeed against a system
	// `node` found through PATH.
	//
	// A path here must be one whose absence means "reinstall", matching the
	// health rule the installer applies; an interpreter a system-mode runtime
	// names by bare word belongs on PATH, not here.
	RequiredPaths []string
}

// InstalledPath returns the file whose existence decides whether the app is
// installed — Artifact when the invocation runs through an interpreter,
// Command otherwise.
func (c *CommandInfo) InstalledPath() string {
	if c.Artifact != "" {
		return c.Artifact
	}
	return c.Command
}

// HealthPaths returns every file that must exist for the app to be considered
// installed: InstalledPath plus RequiredPaths, with empties dropped.
func (c *CommandInfo) HealthPaths() []string {
	paths := make([]string, 0, 1+len(c.RequiredPaths))
	if p := c.InstalledPath(); p != "" {
		paths = append(paths, p)
	}
	for _, p := range c.RequiredPaths {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

// GetAppsList returns sorted list of all available applications with types
func (bm *BinManager) GetAppsList() []AppInfo {
	apps := make([]AppInfo, 0, len(bm.mapOfApps))

	for name, app := range bm.mapOfApps {
		apps = append(apps, DescribeApp(name, app))
	}

	return apps
}

// DescribeApp is what an app's configuration says about it: its kind, the
// version it pins, and the package or command it runs. Type is "unknown" for
// an app that declares no kind.
func DescribeApp(name string, app App) AppInfo {
	info := AppInfo{
		Command:     "",
		Version:     "",
		PackageName: "",
		Name:        name,
		Type:        "unknown",
		Description: app.Description,
	}

	switch {
	case app.Binary != nil:
		info.Type = "binary"
		info.Version = app.Binary.Version
	case app.Bun != nil:
		info.Type = "bun"
		info.Version = app.Bun.Version
		info.PackageName = app.Bun.PackageName
	case app.Uv != nil:
		info.Type = "uv"
		info.Version = app.Uv.Version
		info.PackageName = app.Uv.PackageName
	case app.Node != nil:
		info.Type = "node"
		info.Version = app.Node.Version
		info.PackageName = app.Node.PackageName
	case app.Jvm != nil:
		info.Type = "jvm"
		info.Version = app.Jvm.Version
	case app.Go != nil:
		info.Type = "go"
		info.Version = app.Go.Version
		info.PackageName = app.Go.PackageName
	case app.Shell != nil:
		info.Type = "shell"
		info.Command = app.Shell.Name
	}
	return info
}

// GetExecCmd returns an exec.Cmd ready to execute the given app with args,
// leaving the app ready (prepare steps included).
// For binary apps: ensures binary is cached (downloads if needed).
// For runtime apps: delegates to runtimeManager.GetCommandInfo.
// Returns (nil, nil) for shell apps — callers must handle nil.
// Dependencies are provisioned for every app kind, including shell apps.
func (bm *BinManager) GetExecCmd(ctx context.Context, name string, args []string) (*exec.Cmd, error) {
	return bm.getExecCmd(ctx, name, args, true)
}

// GetExecCmdInstallOnly is GetExecCmd without the prepare steps, for
// maintainer commands whose work does not need prepared state.
func (bm *BinManager) GetExecCmdInstallOnly(ctx context.Context, name string, args []string) (*exec.Cmd, error) {
	return bm.getExecCmd(ctx, name, args, false)
}

// Exec runs application as child process with environment variables passed through
func (bm *BinManager) Exec(ctx context.Context, appName string, args []string) error {
	cmdInfo, err := bm.GetCommandInfo(ctx, appName)
	if err != nil {
		return fmt.Errorf("failed to get command info for %s: %w", appName, err)
	}

	allArgs := make([]string, 0, len(cmdInfo.Args)+len(args))
	allArgs = append(allArgs, cmdInfo.Args...)
	allArgs = append(allArgs, args...)

	cmd := exec.CommandContext(ctx, cmdInfo.Command, allArgs...) //nolint:gosec // G204: command path comes from the trusted managed store and args from validated config

	log.Debug("executing app",
		zap.String("name", appName),
		zap.String("type", cmdInfo.Type),
		zap.String("command", cmdInfo.Command),
		zap.Strings("args", allArgs),
	)

	cmd.Env = mergeExecEnv(os.Environ(), cmdInfo.Env)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to execute %s: %w", appName, err)
	}

	return nil
}

// ExecCaptured runs a managed app like Exec but captures combined stdout+stderr
// into the returned string instead of streaming to the terminal. Callers use it
// to keep clean output on success and surface the captured text only on failure.
func (bm *BinManager) ExecCaptured(ctx context.Context, appName string, args []string) (string, error) {
	cmdInfo, err := bm.GetCommandInfo(ctx, appName)
	if err != nil {
		return "", fmt.Errorf("failed to get command info for %s: %w", appName, err)
	}

	allArgs := make([]string, 0, len(cmdInfo.Args)+len(args))
	allArgs = append(allArgs, cmdInfo.Args...)
	allArgs = append(allArgs, args...)

	cmd := exec.CommandContext(ctx, cmdInfo.Command, allArgs...) //nolint:gosec // G204: command path comes from the trusted managed store and args from validated config
	cmd.Env = mergeExecEnv(os.Environ(), cmdInfo.Env)

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	if err := cmd.Run(); err != nil {
		return buf.String(), fmt.Errorf("failed to execute %s: %w", appName, err)
	}

	return buf.String(), nil
}

// BinaryAvailable reports whether app can run on the current host. It only
// resolves (no download): non-binary apps (shell/bun/uv/node/jvm/go) always report
// available since they have their own fallback paths; a binary app reports
// unavailable, with the host string as detail, when no build matches this
// os/arch/libc. Implements tooling.PlatformChecker, so the planner can mark
// platform-unsupported tools skipped instead of letting install hard-fail.
func (bm *BinManager) BinaryAvailable(name string) (available bool, detail string) {
	app, ok := bm.mapOfApps[name]
	if !ok {
		// Plans only reference real apps; treat an unknown name as available so
		// this seam never fabricates a skip for a missing registry entry.
		return true, ""
	}
	if app.Binary == nil {
		return true, ""
	}
	if _, _, err := bm.getBinaryInfo(name); err != nil {
		return false, bm.resolver.Host().String()
	}
	return true, ""
}

// AppInstalled reports whether the app's own files are present in the store,
// regardless of prepare state: an installed app whose prepare step has not
// run yet is installed. Read-only; a false answer never fabricates a skip a
// repair would not (the prepare path itself installs).
func (bm *BinManager) AppInstalled(appName string) bool {
	app := bm.mapOfApps[appName]
	if app.Binary != nil && app.Shell == nil {
		installPath, binaryInfo, err := bm.binaryInstall(appName)
		return err == nil && checkInstalledBinary(appName, installPath, binaryInfo) == nil
	}
	info, err := bm.resolveRawCommandInfo(appName)
	if err != nil {
		return false
	}
	if app.Shell != nil {
		// A shell app has no store artifact; it is always as installed as it
		// can be.
		return true
	}
	return allPathsExist(info.HealthPaths())
}

func (bm *BinManager) withStoreLease(ctx context.Context) (context.Context, func(), error) {
	if err := env.RejectInstallChild("store provisioning"); err != nil {
		return nil, nil, err
	}
	return storelock.WithStore(ctx, env.GetStorePath())
}

// getCommandInfoInstallOnly is the historical GetCommandInfo body: install
// the closure serially (dependencies first), no preparation.
func (bm *BinManager) getCommandInfoInstallOnly(ctx context.Context, appName string) (*CommandInfo, error) {
	names, err := AppDependencyClosure(bm.mapOfApps, []string{appName})
	if err != nil {
		return nil, err
	}
	var info *CommandInfo
	for _, name := range names {
		info, err = bm.getCommandInfo(ctx, name)
		if err != nil {
			if name == appName {
				return nil, err
			}
			return nil, fmt.Errorf("failed to install dependency %q: %w", name, err)
		}
	}
	// The whole closure is installed (this loop is serial and
	// dependencies-first): materialize each member's dependency links now,
	// so they never point at a half-written install.
	if err := bm.materializeDependencyPaths(ctx, names, info); err != nil {
		return nil, err
	}
	return info, nil
}

func (bm *BinManager) getExecCmd(ctx context.Context, name string, args []string, prepareSteps bool) (*exec.Cmd, error) {
	app, ok := bm.mapOfApps[name]
	if !ok {
		return nil, fmt.Errorf("app '%s' not found in registry", name)
	}

	var cmdInfo *CommandInfo
	var err error
	if prepareSteps {
		cmdInfo, err = bm.GetCommandInfo(ctx, name)
	} else {
		cmdInfo, err = bm.GetCommandInfoInstallOnly(ctx, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get command info for %s: %w", name, err)
	}
	if app.Shell != nil {
		// Shell apps have no exec.Cmd; callers check for a nil cmd (documented contract).
		return nil, nil //nolint:nilnil
	}

	allArgs := make([]string, 0, len(cmdInfo.Args)+len(args))
	allArgs = append(allArgs, cmdInfo.Args...)
	allArgs = append(allArgs, args...)

	cmd := exec.CommandContext(ctx, cmdInfo.Command, allArgs...) //nolint:gosec // G204: command path comes from the trusted managed store and args from validated config
	cmd.Env = mergeExecEnv(os.Environ(), cmdInfo.Env)

	return cmd, nil
}

// resolveRawCommandInfo is resolveCommandInfo without mergeAppEnv: the
// CommandInfo carries only what the runtime and the dependency path own.
// A prepare step applies app.env and prepare.env itself, in that order, and
// must be able to tell runtime-owned keys apart from app.env keys — the
// merged form would let the app's own env shadow its prepare.env.
func (bm *BinManager) resolveRawCommandInfo(appName string) (*CommandInfo, error) {
	app, ok := bm.mapOfApps[appName]
	if !ok {
		return nil, fmt.Errorf("app '%s' not found in registry", appName)
	}
	var cmdInfo *CommandInfo
	switch {
	case app.Shell != nil:
		cmdInfo = &CommandInfo{Env: nil, Artifact: "", ToolCacheDir: "", ToolCacheSlots: nil, RequiredPaths: nil, Type: "shell", Command: app.Shell.Name, Args: app.Shell.Args}
	case app.Binary != nil:
		binPath, err := bm.getBinaryPath(appName)
		if err != nil {
			return nil, err
		}
		cmdInfo = &CommandInfo{Args: nil, Env: nil, Artifact: "", ToolCacheDir: "", ToolCacheSlots: nil, RequiredPaths: nil, Type: "binary", Command: binPath}
	case app.Bun != nil || app.Uv != nil || app.Node != nil || app.Jvm != nil || app.Go != nil:
		if bm.runtimeManager == nil {
			return nil, fmt.Errorf("no runtime manager configured for runtime-managed app %q", appName)
		}
		ci, err := bm.runtimeManager.ResolveCommandInfo(appName, app)
		if err != nil {
			return nil, err
		}
		cmdInfo = ci
	default:
		return nil, fmt.Errorf("app '%s' has no valid configuration", appName)
	}
	if _, _, _, err := bm.dependencyPathInfo(appName, cmdInfo, bm.resolveBindingPath, ""); err != nil {
		return nil, fmt.Errorf("app %q: %w", appName, err)
	}
	return cmdInfo, nil
}

func (bm *BinManager) resolveCommandInfo(appName string) (*CommandInfo, bool, error) {
	app, ok := bm.mapOfApps[appName]
	if !ok {
		return nil, false, fmt.Errorf("app '%s' not found in registry", appName)
	}

	var (
		cmdInfo   *CommandInfo
		installed bool
	)

	switch {
	case app.Shell != nil:
		cmdInfo = &CommandInfo{
			Env:            nil,
			Artifact:       "",
			ToolCacheDir:   "",
			ToolCacheSlots: nil,
			RequiredPaths:  nil,
			Type:           "shell",
			Command:        app.Shell.Name,
			Args:           app.Shell.Args,
		}
		installed = true

	case app.Binary != nil:
		installPath, info, err := bm.binaryInstall(appName)
		if err != nil {
			return nil, false, err
		}
		binPath, err := installedCommandPath(appName, installPath, info, runtime.GOOS)
		if err != nil {
			return nil, false, err
		}
		cmdInfo = &CommandInfo{
			Args:           nil,
			Env:            nil,
			Artifact:       "",
			ToolCacheDir:   "",
			ToolCacheSlots: nil,
			RequiredPaths:  nil,
			Type:           "binary",
			Command:        binPath,
		}
		installed = checkInstalledBinary(appName, installPath, info) == nil

	case app.Bun != nil || app.Uv != nil || app.Node != nil || app.Jvm != nil || app.Go != nil:
		if bm.runtimeManager == nil {
			return nil, false, fmt.Errorf("no runtime manager configured for runtime-managed app %q", appName)
		}
		ci, err := bm.runtimeManager.ResolveCommandInfo(appName, app)
		if err != nil {
			return nil, false, err
		}
		cmdInfo = ci
		// Every path the runtime declares required, not just the one that gets
		// exec'd: the runtime installers treat a wrapper without its package, or
		// a venv without its interpreter, as not installed, and an answer that
		// disagreed with them would let the shim skip the repair they exist to
		// trigger.
		installed = allPathsExist(cmdInfo.HealthPaths())

	default:
		return nil, false, fmt.Errorf("app '%s' has no valid configuration", appName)
	}

	if err := bm.mergeAppEnv(appName, app, cmdInfo); err != nil {
		return nil, false, err
	}
	if (app.Bun != nil || app.Node != nil) && filepath.IsAbs(cmdInfo.Command) {
		launcherPath, err := launch.Path(cmdInfo.Command, cmdInfo.Args, cmdInfo.Env)
		if err != nil {
			return nil, false, err
		}
		cmdInfo.RequiredPaths = append(cmdInfo.RequiredPaths, launcherPath)
		installed = installed && pathExists(launcherPath)
	}
	if _, _, _, err := bm.dependencyPathInfo(appName, cmdInfo, bm.resolveBindingPath, ""); err != nil {
		return nil, false, fmt.Errorf("app %q: %w", appName, err)
	}

	return cmdInfo, installed, nil
}

func (bm *BinManager) getOrInstallBinaryPath(ctx context.Context, name string) (string, error) {
	installPath, info, err := bm.binaryInstall(name)
	if err != nil {
		return "", err
	}
	binPath, err := installedCommandPath(name, installPath, info, runtime.GOOS)
	if err != nil {
		return "", err
	}

	if checkInstalledBinary(name, installPath, info) == nil {
		log.Debug("binary found in cache", zap.String("name", name), zap.String("path", binPath))
		return binPath, nil
	}

	log.Debug("binary not found in cache, downloading", zap.String("name", name))

	// Coalesce concurrent downloads of the same binary: only one goroutine
	// performs the download, the rest wait and share its result. Re-check the
	// cache inside the critical section so a download that completed while we
	// were blocked is a no-op.
	_, err, _ = bm.downloadGroup.Do(name, func() (any, error) {
		if checkInstalledBinary(name, installPath, info) == nil {
			return struct{}{}, nil
		}

		// Progress (a bar in a terminal, throttled lines in CI) is rendered by
		// the download layer through the shared ui display.
		if err := bm.downloadWithTimeout(ctx, name); err != nil {
			return nil, fmt.Errorf("failed to download %s: %w", name, err)
		}

		return struct{}{}, nil
	})
	if err != nil {
		return "", fmt.Errorf("download %s: %w", name, err)
	}

	return binPath, nil
}

func (bm *BinManager) getCommandInfo(ctx context.Context, appName string) (*CommandInfo, error) {
	app, ok := bm.mapOfApps[appName]
	if !ok {
		return nil, fmt.Errorf("app '%s' not found in registry", appName)
	}

	var cmdInfo *CommandInfo

	switch {
	case app.Shell != nil:
		cmdInfo = &CommandInfo{
			Env:            nil,
			Artifact:       "",
			ToolCacheDir:   "",
			ToolCacheSlots: nil,
			RequiredPaths:  nil,
			Type:           "shell",
			Command:        app.Shell.Name,
			Args:           app.Shell.Args,
		}

	case app.Binary != nil:
		binPath, err := bm.getOrInstallBinaryPath(ctx, appName)
		if err != nil {
			return nil, err
		}
		cmdInfo = &CommandInfo{
			Args:           nil,
			Env:            nil,
			Artifact:       "",
			ToolCacheDir:   "",
			ToolCacheSlots: nil,
			RequiredPaths:  nil,
			Type:           "binary",
			Command:        binPath,
		}

	case app.Bun != nil || app.Uv != nil || app.Node != nil || app.Jvm != nil || app.Go != nil:
		if bm.runtimeManager == nil {
			return nil, fmt.Errorf("no runtime manager configured for runtime-managed app %q", appName)
		}
		ci, err := bm.runtimeManager.GetCommandInfo(ctx, appName, app)
		if err != nil {
			return nil, err
		}
		cmdInfo = ci

	default:
		return nil, fmt.Errorf("app '%s' has no valid configuration", appName)
	}

	if err := bm.mergeAppEnv(appName, app, cmdInfo); err != nil {
		return nil, err
	}
	if (app.Bun != nil || app.Node != nil) && filepath.IsAbs(cmdInfo.Command) {
		launcherInfo, err := bm.runtimeManager.ResolveCommandInfo(appName, app)
		if err != nil {
			return nil, err
		}
		if err := bm.mergeAppEnv(appName, app, launcherInfo); err != nil {
			return nil, err
		}
		launcherPath, err := launch.Ensure(launcherInfo.Command, launcherInfo.Args, launcherInfo.Env)
		if err != nil {
			return nil, fmt.Errorf("app %q launcher: %w", appName, err)
		}
		cmdInfo.RequiredPaths = append(cmdInfo.RequiredPaths, launcherPath)
	}
	// Resolve dependencies read-only here and defer the .dependency-path
	// materialization: this call runs concurrently inside EnsureTools and
	// InstallWithConcurrency workers, where one worker's root app can
	// materialize links against a dependency another worker is still
	// installing (a dangling venv link exists, so the repair pass would
	// accept it; a Windows hard-link against a missing target fails).
	// Every caller that finishes a concurrent install set re-materializes
	// once its barrier passed (materializeDependencyPaths); the serial
	// install paths (getCommandInfoInstallOnly's per-member loop) run
	// dependencies-first in one goroutine, so materializing per member there
	// is safe.
	installDependency := func(dep string) (string, error) {
		depApp, ok := bm.mapOfApps[dep]
		if !ok {
			return "", &AppNotFoundError{AppName: dep}
		}
		// Binaries install through their download path: the binary is a
		// single store file, and getOrInstallBinaryPath is safe to call
		// concurrently (the download is single-flighted). uv and go
		// dependencies resolve read-only: their closure member installs
		// through its own getCommandInfo call in the same set.
		if depApp.Binary != nil {
			return bm.getOrInstallBinaryPath(ctx, dep)
		}
		return bm.resolveBindingPath(dep)
	}
	// addDependencyPath also composes PATH into the info it gets; hand it a
	// throwaway so the returned cmdInfo keeps the runtime-owned PATH alone.
	// The barrier caller (materializeDependencyPaths) composes the final
	// PATH — dependency dir plus inherited tail — exactly once.
	if _, _, _, err := bm.dependencyPathInfo(appName, &CommandInfo{Type: "", Command: "", Args: nil, Env: nil, Artifact: "", ToolCacheDir: "", ToolCacheSlots: nil, RequiredPaths: nil}, installDependency, ""); err != nil {
		return nil, fmt.Errorf("app %q: %w", appName, err)
	}
	if cmdInfo.ToolCacheDir != "" {
		if err := EnsureToolCacheSlots(env.GetCachePath(), cmdInfo.ToolCacheDir, cmdInfo.ToolCacheSlots); err != nil {
			return nil, fmt.Errorf("create cache for app %q: %w", appName, err)
		}
	}

	return cmdInfo, nil
}

// materializeDependencyPaths creates the .dependency-path directory of the
// named apps' links after the installation barrier passed: by then every
// member of each closure is fully installed, so links never point at a
// half-written venv or go bin. root, when non-nil, receives the root app's
// composed PATH — the caller hands the same CommandInfo it returns, whose
// dependency directory was resolved read-only during the concurrent phase.
func (bm *BinManager) materializeDependencyPaths(ctx context.Context, names []string, root *CommandInfo) error {
	for _, name := range names {
		info := root
		if info == nil || name != names[len(names)-1] {
			info = &CommandInfo{Type: "", Command: "", Args: nil, Env: nil, Artifact: "", ToolCacheDir: "", ToolCacheSlots: nil, RequiredPaths: nil}
		}
		if _, err := bm.addDependencyPath(ctx, name, info, bm.resolveBindingPath, true); err != nil {
			return fmt.Errorf("app %q: %w", name, err)
		}
	}
	return nil
}

func (bm *BinManager) getBinaryInfo(name string) (*target.ResolvedTarget, BinaryOsArchInfo, error) {
	app, ok := bm.mapOfApps[name]
	if !ok {
		return nil, BinaryOsArchInfo{
			Auth:        nil,
			URL:         "",
			Hash:        "",
			ContentType: "",
			BinaryPath:  nil,
			ExtractDir:  false,
		}, fmt.Errorf("binary '%s' not found in registry", name)
	}

	if app.Binary == nil {
		return nil, BinaryOsArchInfo{
			Auth:        nil,
			URL:         "",
			Hash:        "",
			ContentType: "",
			BinaryPath:  nil,
			ExtractDir:  false,
		}, fmt.Errorf("app '%s' is not a binary type", name)
	}

	candidates := parseBinaryCandidates(app.Binary.Binaries)
	resolved, info := bm.resolver.Resolve(name, candidates)
	if resolved == nil {
		host := bm.resolver.Host()
		return nil, BinaryOsArchInfo{
			Auth:        nil,
			URL:         "",
			Hash:        "",
			ContentType: "",
			BinaryPath:  nil,
			ExtractDir:  false,
		}, fmt.Errorf("binary '%s' is not available for %s", name, host.String())
	}

	if resolved.Source == target.ResolutionFallback && resolved.FallbackInfo != nil {
		warning := target.FallbackWarning(name, *resolved)
		if warning != "" {
			log.Debug(warning)
		}
	}

	binInfo, ok := info.(*BinaryOsArchInfo)
	if !ok {
		return nil, BinaryOsArchInfo{
			Auth:        nil,
			URL:         "",
			Hash:        "",
			ContentType: "",
			BinaryPath:  nil,
			ExtractDir:  false,
		}, fmt.Errorf("binary '%s' resolved to unexpected info type %T", name, info)
	}

	return resolved, *binInfo, nil
}

// getBinaryPath is the command a binary app runs as: the executable named after the app inside a
// single-file installation, or for an extractDir entry the binaryPath inside the extracted
// directory. Everything that runs, links or checks the app reads this; ComputeInstallPath is the
// installation it lives in.
func (bm *BinManager) getBinaryPath(name string) (string, error) {
	installPath, binaryInfo, err := bm.binaryInstall(name)
	if err != nil {
		return "", err
	}
	return installedCommandPath(name, installPath, binaryInfo, runtime.GOOS)
}

// getInstallPath is where the app's installation lives in the store: the directory holding a
// single-file app's executable, or the directory an extractDir entry unpacks into.
func (bm *BinManager) getInstallPath(name string) (string, error) {
	installPath, _, err := bm.binaryInstall(name)
	return installPath, err
}

func (bm *BinManager) binaryInstall(name string) (string, BinaryOsArchInfo, error) {
	resolved, binaryInfo, err := bm.getBinaryInfo(name)
	if err != nil {
		return "", BinaryOsArchInfo{
			Auth:        nil,
			URL:         "",
			Hash:        "",
			ContentType: "",
			BinaryPath:  nil,
			ExtractDir:  false,
		}, err
	}
	return binaryStorePath(name, calculateBinaryLayoutKey(binaryInfo, *resolved)), binaryInfo, nil
}

// binaryStorePath is the directory a binary app's installation lives in; the install publishes
// there and every lookup reads there, so the two cannot disagree. layoutKey is
// calculateBinaryLayoutKey. A single-file app's executable sits inside under the app's own name,
// .exe on Windows (installedCommandPath), so the process it starts carries that name; an
// extractDir entry's tree is unpacked into it.
func binaryStorePath(name, layoutKey string) string {
	return filepath.Join(env.GetBinPath(), name, layoutKey)
}

// binaryCommandPath is what runs from an extractDir installation (any other entry gets the
// installation back; installedCommandPath names a single-file app's executable): for an extractDir
// entry its binaryPath inside the extracted directory. The directory itself cannot be executed,
// and a tool like protoc finds its include/ relative to the file inside it. Config validation
// already rejects a binaryPath that leaves the directory; the check here covers a manager built
// without it.
func binaryCommandPath(installPath string, info BinaryOsArchInfo) (string, error) {
	if !info.ExtractDir || info.BinaryPath == nil {
		return installPath, nil
	}
	rel, err := extractedCommandRel(*info.BinaryPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(installPath, rel), nil
}

func extractedCommandRel(binaryPath string) (string, error) {
	rel := filepath.Clean(filepath.FromSlash(binaryPath))
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("binaryPath %q leaves the extracted directory", binaryPath)
	}
	if rel == "." {
		return "", fmt.Errorf("binaryPath %q names the extracted directory itself, not a file inside it", binaryPath)
	}
	return rel, nil
}

// checkExtractedCommand confirms that the command an extractDir entry names exists in the
// extracted tree and can be executed. Extraction keeps the archive's own modes, and a zip built
// on Windows carries none.
func checkExtractedCommand(extractedDir string, info BinaryOsArchInfo) error {
	if !info.ExtractDir || info.BinaryPath == nil {
		return nil
	}
	command, err := extractedCommandRel(*info.BinaryPath)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(extractedDir)
	if err != nil {
		return fmt.Errorf("open extracted archive root: %w", err)
	}
	defer func() { _ = root.Close() }()
	stat, err := root.Stat(command)
	if err != nil {
		return fmt.Errorf("binaryPath %q not found in the extracted archive: %w", *info.BinaryPath, err)
	}
	if stat.IsDir() {
		return fmt.Errorf("binaryPath %q is a directory in the extracted archive", *info.BinaryPath)
	}
	if err := root.Chmod(command, stat.Mode().Perm()|0o755); err != nil {
		return fmt.Errorf("failed to set executable permissions on %q: %w", *info.BinaryPath, err)
	}
	return nil
}

func removeStorePath(path string) (err error) {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("open store parent for removal: %w", err)
	}
	defer func() { err = errors.Join(err, parent.Close()) }()
	name := filepath.Base(path)
	target, err := parent.OpenRoot(name)
	if err != nil {
		if removeErr := parent.RemoveAll(name); removeErr != nil {
			return fmt.Errorf("remove store path: %w", errors.Join(err, removeErr))
		}
		return nil
	}
	defer func() { err = errors.Join(err, target.Close()) }()
	if err := fs.WalkDir(target.FS(), ".", func(relative string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("walk store path %q: %w", relative, walkErr)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		return repairStorePathPermissions(target, relative, entry)
	}); err != nil {
		return fmt.Errorf("walk store path %q: %w", path, err)
	}
	if err := parent.RemoveAll(name); err != nil {
		return fmt.Errorf("remove store path: %w", err)
	}
	return nil
}

func repairStorePathPermissions(root *os.Root, relative string, entry fs.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return fmt.Errorf("inspect store path %q: %w", relative, err)
	}
	file, err := root.Open(relative)
	if err != nil {
		return fmt.Errorf("open store path %q for permission repair: %w", relative, err)
	}
	mode := info.Mode().Perm() | 0o600
	if info.IsDir() {
		mode = info.Mode().Perm() | 0o700
	}
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return fmt.Errorf("make store path writable %q: %w", relative, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close store path %q after permission repair: %w", relative, err)
	}
	return nil
}

// checkInstalledCommand confirms that an installed directory holds the command its entry names.
// moveDir keeps whatever it finds at the destination, so a directory left without its command —
// files moved out by hand, or by a runtime move that was interrupted — would otherwise be
// skipped over on every install and fail the same way at every run.
func checkInstalledCommand(installPath string, info BinaryOsArchInfo) error {
	root, err := os.OpenRoot(installPath)
	if err != nil {
		return fmt.Errorf("binary installation %s is not present: %w", installPath, err)
	}
	defer func() { _ = root.Close() }()
	if !info.ExtractDir || info.BinaryPath == nil {
		return nil
	}
	command, err := extractedCommandRel(*info.BinaryPath)
	if err != nil {
		return err
	}
	if _, err := root.Stat(command); err != nil {
		return fmt.Errorf("installed directory %s does not contain binaryPath %q; remove the directory and retry: %w", installPath, *info.BinaryPath, err)
	}
	return nil
}

func binaryTargetExists(storeRoot, rel string) (bool, error) {
	root, err := os.OpenRoot(storeRoot)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("open binary store root: %w", err)
	}
	defer func() { _ = root.Close() }()
	if _, err := root.Lstat(rel); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("inspect binary store target: %w", err)
	}
	return true, nil
}

func (bm *BinManager) downloadInternal(ctx context.Context, name string) (retErr error) {
	defer trace.Start(trace.CatInstall, "binmanager.install").EndWith(trace.A("app", name))

	if err := env.RejectInstallChild("binary installation"); err != nil {
		return err
	}
	binPath, binaryInfo, err := bm.binaryInstall(name)
	if err != nil {
		return err
	}
	storeRoot := env.GetStorePath()
	leaseCtx, releaseLease, err := storelock.WithStore(ctx, storeRoot)
	if err != nil {
		return fmt.Errorf("acquire store lease: %w", err)
	}
	defer releaseLease()
	storeTarget, err := filepath.Rel(storeRoot, binPath)
	if err == nil {
		_, err = storelock.ValidateTarget(storeRoot, storeTarget)
	}
	if err != nil {
		return fmt.Errorf("resolve binary store target: %w", err)
	}
	leaseCtx, releaseTarget, err := installstate.Acquire(leaseCtx, storeRoot, storeTarget, "binary "+name)
	if err != nil {
		return fmt.Errorf("lock binary store target: %w", err)
	}
	defer releaseTarget()
	exists, err := binaryTargetExists(storeRoot, storeTarget)
	if err != nil {
		return err
	}
	var notReady error
	if exists {
		notReady = checkInstalledBinary(name, binPath, binaryInfo)
		if notReady == nil {
			return nil
		}
		// Offline repairs must leave the existing target intact.
		if offlineErr := httpx.GuardOffline("reinstall of binary " + name); offlineErr != nil {
			return offlineInstallationNotReady(name, binPath, notReady, offlineErr)
		}
	}
	networkDownloads.Add(1)

	log.Debug("downloading binary",
		zap.String("name", name),
		zap.String("url", binaryInfo.URL),
	)

	tmpDir := filepath.Join(storeRoot, "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return fmt.Errorf("failed to create temp directory: %w", err)
	}
	tmp, err := os.OpenRoot(tmpDir)
	if err != nil {
		return fmt.Errorf("open binary staging root: %w", err)
	}
	defer func() { _ = tmp.Close() }()

	downloadedPath, err := downloadAndVerifyWithName(leaseCtx, binaryInfo.URL, binaryInfo.Hash, tmpDir, name, binaryInfo.Auth)
	if err != nil {
		return fmt.Errorf("failed to download and verify: %w", err)
	}
	defer func() {
		if err := tmp.Remove(filepath.Base(downloadedPath)); err != nil {
			log.Warn("failed to remove downloaded file", zap.String("path", downloadedPath), zap.Error(err))
		}
	}()

	installstate.Progress(leaseCtx, "extract", -1, -1, "")
	var staged string
	if binaryInfo.ExtractDir {
		// Directory archives (runtimes like node) are large and slow to unpack —
		// xz/gzip decompression plus thousands of files — and this happens AFTER
		// the download bar completes. Show a spinner so the wait is not dead air.
		sp := ui.Current().Spinner("Extracting " + name + "…")
		defer func() {
			if retErr != nil {
				sp.Fail()
			} else {
				sp.Done("")
			}
		}()
		staged, err = extractBinaryToDir(downloadedPath, binaryInfo.ContentType, tmpDir)
		if err != nil {
			return fmt.Errorf("failed to extract archive to directory: %w", err)
		}
		defer func() { _ = tmp.RemoveAll(filepath.Base(staged)) }()
		if err := checkExtractedCommand(staged, binaryInfo); err != nil {
			return err
		}
	} else {
		extractedPath, err := extractBinary(downloadedPath, binaryInfo.ContentType, binaryInfo.BinaryPath, tmpDir)
		if err != nil {
			return fmt.Errorf("failed to extract binary: %w", err)
		}

		defer func() { _ = tmp.Remove(filepath.Base(extractedPath)) }()
		staged, err = stageSingleFileInstall(extractedPath, tmpDir, BinaryCommandFileName(name, runtime.GOOS))
		if err != nil {
			return err
		}
		defer func() { _ = tmp.RemoveAll(filepath.Base(staged)) }()
		if err := checkInstalledBinary(name, staged, binaryInfo); err != nil {
			return err
		}
	}
	if err := leaseCtx.Err(); err != nil {
		return fmt.Errorf("publish binary installation: %w", err)
	}
	if notReady != nil {
		if err := removeStorePath(binPath); err != nil {
			return fmt.Errorf("remove incomplete binary target %q (%w): %w", binPath, notReady, err)
		}
	}
	publishRoot, err := os.OpenRoot(storeRoot)
	if err != nil {
		return fmt.Errorf("open binary store for publish: %w", err)
	}
	source, relErr := filepath.Rel(publishRoot.Name(), staged)
	moveErr := error(nil)
	if relErr == nil {
		moveErr = moveDir(publishRoot, source, storeTarget)
	}
	closeErr := publishRoot.Close()
	if err := errors.Join(relErr, moveErr, closeErr); err != nil {
		return fmt.Errorf("publish binary installation: %w", err)
	}
	if err := checkInstalledBinary(name, binPath, binaryInfo); err != nil {
		return err
	}

	installstate.Progress(leaseCtx, "publish", -1, -1, "")
	log.Debug("binary installed successfully",
		zap.String("name", name),
		zap.String("path", binPath),
	)

	return nil
}

// downloadWithTimeout installs one app under a per-app install timeout context,
// translating a deadline into a clear timeout error. Progress (a bar in an
// interactive terminal, throttled lines in CI) is rendered through the shared
// ui display by the download layer.
func (bm *BinManager) downloadWithTimeout(ctx context.Context, name string) error {
	ctx, cancel, timeoutSec := newInstallContext(ctx)
	defer cancel()
	return wrapInstallTimeout(bm.downloadInternal(ctx, name), timeoutSec)
}

func (bm *BinManager) installInternal(ctx context.Context, includeOptional bool) error {
	names, err := bm.binaryInstallNames(includeOptional)
	if err != nil {
		return err
	}
	for _, name := range names {
		if _, err := bm.getCommandInfo(ctx, name); err != nil {
			return fmt.Errorf("failed to install %s: %w", name, err)
		}
	}
	// The serial loop finished (dependencies-first): materialize the
	// dependency links against fully installed targets.
	if err := bm.materializeDependencyPaths(ctx, names, nil); err != nil {
		return err
	}

	return nil
}

// mergeAppEnv merges the app's user-defined Env into cmdInfo.Env, expanding
// ${STORE}/${APP_DIR} placeholders. Keys already set by datamitsu/the runtime
// take precedence — a user config can never override a reserved runtime key.
// RuntimeEnv is merged here so installers receive only Env.
func (bm *BinManager) mergeAppEnv(appName string, app App, cmdInfo *CommandInfo) error {
	if len(app.Env) == 0 && len(app.RuntimeEnv) == 0 && len(app.Caches) == 0 {
		return nil
	}
	if err := ValidateCacheNames(app.Caches); err != nil {
		return fmt.Errorf("app %q caches: %w", appName, err)
	}
	cacheUsed := len(app.Caches) > 0
	for _, value := range app.RuntimeEnv {
		used, err := ValidateToolCacheTokens(value, app.Caches)
		if err != nil {
			return fmt.Errorf("app %q runtimeEnv: %w", appName, err)
		}
		cacheUsed = cacheUsed || used
	}
	appDir, _ := bm.ComputeInstallPath(appName)
	if cmdInfo.Env == nil && len(app.Env)+len(app.RuntimeEnv) > 0 {
		cmdInfo.Env = make(map[string]string, len(app.Env)+len(app.RuntimeEnv))
	}
	for key, value := range app.Env {
		used, err := ValidateToolCacheTokens(value, app.Caches)
		if err != nil {
			return fmt.Errorf("app %q env.%s: %w", appName, key, err)
		}
		if used {
			return fmt.Errorf("app %q env.%s: {toolCache} is allowed only in runtimeEnv", appName, key)
		}
	}
	for k, v := range app.Env {
		if _, exists := cmdInfo.Env[k]; !exists {
			cmdInfo.Env[k] = env.ExpandPlaceholders(v, appDir)
		}
	}
	toolCacheParent := ""
	if cacheUsed {
		if app.Shell != nil {
			return fmt.Errorf("app %q runtimeEnv: {toolCache} requires a managed app install identity; shell apps are unsupported", appName)
		}
		root := bm.toolCacheRoot
		if root == "" {
			var err error
			root, err = os.Getwd()
			if err != nil {
				return fmt.Errorf("resolve app cache for %q: get working directory: %w", appName, err)
			}
		}
		if appDir == "" {
			return fmt.Errorf("resolve app cache for %q: could not compute install identity", appName)
		}
		installIdentity, err := filepath.Rel(env.GetStorePath(), appDir)
		if err != nil {
			return fmt.Errorf("resolve app cache for %q: compute install identity: %w", appName, err)
		}
		toolCacheParent, err = env.GetAppToolCachePath(root, appName, env.HashProjectPath(installIdentity))
		if err != nil {
			return fmt.Errorf("resolve app cache for %q: %w", appName, err)
		}
		cmdInfo.ToolCacheDir = toolCacheParent
		cmdInfo.ToolCacheSlots = slices.Clone(app.Caches)
	}
	if len(app.RuntimeEnv) == 0 {
		return nil
	}
	paths := strings.NewReplacer("${STORE}", env.GetStorePath(), "${APP_DIR}", appDir)
	if app.Prepare != nil {
		if key, keyErr := bm.ComputePreparedKey(appName); keyErr == nil {
			stateOut := filepath.Join(PreparePath(), appName, key, "out")
			paths = strings.NewReplacer("${STORE}", env.GetStorePath(), "${APP_DIR}", appDir, "${APP_PREPARED}", stateOut)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(app.RuntimeEnv)) {
		value, slots, err := expandRuntimeEnvPlaceholders(app.RuntimeEnv[key], toolCacheParent, app.Caches, func(alias string) (string, error) {
			target, ok := aliasToApp(app.DependsOn, alias)
			if !ok {
				return "", fmt.Errorf("APP_BIN target %q must be listed in direct dependsOn", alias)
			}
			return bm.resolveBindingPath(target)
		}, paths)
		if err != nil {
			return fmt.Errorf("app %q runtimeEnv.%s: %w", appName, key, err)
		}
		cmdInfo.ToolCacheSlots = appendCacheSlots(cmdInfo.ToolCacheSlots, slots...)
		if _, exists := cmdInfo.Env[key]; !exists {
			cmdInfo.Env[key] = value
		}
	}
	return nil
}

func appendCacheSlots(slots []string, additions ...string) []string {
	for _, slot := range additions {
		slots = appendCacheSlot(slots, slot)
	}
	return slots
}

// resolveBindingPath returns the executable path represented by a direct app binding, without installing anything.
func (bm *BinManager) resolveBindingPath(appName string) (string, error) {
	app, ok := bm.mapOfApps[appName]
	if !ok {
		return "", &AppNotFoundError{AppName: appName}
	}
	switch {
	case app.Binary != nil:
		return bm.getBinaryPath(appName)
	case app.Uv != nil, app.Go != nil:
		if bm.runtimeManager == nil {
			return "", fmt.Errorf("no runtime manager configured for runtime-managed app %q", appName)
		}
		info, err := bm.runtimeManager.ResolveCommandInfo(appName, app)
		if err != nil {
			return "", err
		}
		return info.Command, nil
	case app.Bun != nil, app.Node != nil:
		if bm.runtimeManager == nil {
			return "", fmt.Errorf("no runtime manager configured for runtime-managed app %q", appName)
		}
		info, err := bm.runtimeManager.ResolveCommandInfo(appName, app)
		if err != nil {
			return "", err
		}
		if err := bm.mergeAppEnv(appName, app, info); err != nil {
			return "", err
		}
		return launch.Path(info.Command, info.Args, info.Env)
	default:
		return "", fmt.Errorf("APP_BIN target %q: %s apps need a launcher (not supported yet)", appName, appKindLabel(app))
	}
}

// appKindLabel names an app's kind for error messages.
func appKindLabel(app App) string {
	switch {
	case app.Binary != nil:
		return "binary"
	case app.Bun != nil:
		return "bun"
	case app.Uv != nil:
		return "uv"
	case app.Node != nil:
		return "node"
	case app.Jvm != nil:
		return "jvm"
	case app.Go != nil:
		return "go"
	case app.Shell != nil:
		return "shell"
	default:
		return "unknown"
	}
}

// mergeExecEnv merges base environment variables with app-specific overrides.
// Uses a map index for O(1) key lookups instead of O(n) linear scans.
func mergeExecEnv(base []string, appEnv map[string]string) []string {
	env := make([]string, 0, len(base)+len(appEnv))
	env = append(env, base...)

	keyToIdx := make(map[string]int, len(env))
	for i, e := range env {
		if j := strings.IndexByte(e, '='); j > 0 {
			keyToIdx[e[:j]] = i
		}
	}

	for key, value := range appEnv {
		envVar := fmt.Sprintf("%s=%s", key, value)
		if idx, ok := keyToIdx[key]; ok {
			env[idx] = envVar
		} else {
			keyToIdx[key] = len(env)
			env = append(env, envVar)
		}
	}

	return env
}
