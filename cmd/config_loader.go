package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/configcache"
	"github.com/datamitsu/datamitsu/internal/datamitsuignore"
	"github.com/datamitsu/datamitsu/internal/engine"
	"github.com/datamitsu/datamitsu/internal/env"
	"github.com/datamitsu/datamitsu/internal/facts"
	"github.com/datamitsu/datamitsu/internal/ldflags"
	"github.com/datamitsu/datamitsu/internal/logger"
	"github.com/datamitsu/datamitsu/internal/project"
	"github.com/datamitsu/datamitsu/internal/remotecfg"
	"github.com/datamitsu/datamitsu/internal/repository"
	"github.com/datamitsu/datamitsu/internal/sourcefarm"
	"github.com/datamitsu/datamitsu/internal/timing"
	"github.com/datamitsu/datamitsu/internal/trace"
	"github.com/datamitsu/datamitsu/internal/traverser"
	"github.com/datamitsu/datamitsu/internal/version"
	"github.com/dop251/goja"
	"go.uber.org/zap"
)

// SkipRemoteConfig omits getRemoteConfigs() layers while retaining the local configuration chain.
var SkipRemoteConfig bool

// resolvedRemoteURLs collects remote config URLs resolved during the last loadConfig call.
// Protected by resolvedRemoteURLsMu for safe concurrent access.
var (
	resolvedRemoteURLs   []string
	resolvedRemoteURLsMu sync.Mutex
)

// configChainFiles collects the on-disk files that fed the last config load, in
// chain order: the --before-config paths (or the before-configs the auto config
// declared), the auto-discovered git-root config, and every --config path.
//
// Source mode records them in the farm manifest's watch set, so a branch that
// changes any of them — including one that deletes the config outright — makes
// the farm stale on the next tool invocation. It is captured here rather than
// re-derived by the caller because the declared before-configs are only known
// after evaluating the auto config, which is exactly the work the watch set
// exists to avoid repeating.
var (
	configChainFiles   []string
	configChainFilesMu sync.Mutex
)

// ConfigChainFiles returns the file paths that fed the last config load.
func ConfigChainFiles() []string {
	configChainFilesMu.Lock()
	defer configChainFilesMu.Unlock()
	return append([]string(nil), configChainFiles...)
}

// setConfigChainFiles records the chain's on-disk files, every path made
// absolute.
//
// The paths that arrived from --config / --before-config are verbatim flag
// values and may be relative. Source mode stats them from whatever directory the
// shim happened to be invoked in, which is rarely the one that baked the farm: a
// relative entry in the watch set records "exists" at bake time and "missing" on
// every later stat, so the farm reads as permanently stale and every tool
// invocation pays a full rebake. (A same-named file in the invoking directory is
// the rarer inverse — it reads as fresh against a file that is not the config.)
// configChainArgs makes the same paths absolute for the same reason.
func setConfigChainFiles(sources []configSource) {
	paths := make([]string, 0, len(sources))
	for _, s := range sources {
		if s.path != "" {
			paths = append(paths, absOrSelf(s.path))
		}
	}
	configChainFilesMu.Lock()
	configChainFiles = paths
	configChainFilesMu.Unlock()
}

// configEvalNonDeterminism names the clock or entropy source read while the
// last config chain was evaluated, or "" if none was. Protected by its mutex
// for the same reason configChainFiles is.
var (
	configEvalNonDeterminism   string
	configEvalNonDeterminismMu sync.Mutex
)

// configEvalCacheable reports whether the config produced by the last load may
// be written to the config-eval cache (internal/configcache).
//
// A config that read the clock or Math.random is not a function of the cache
// key, so storing its result would serve one moment's answer forever — with no
// error, no stale marker and no external symptom, which makes it the one
// failure mode of this cache that a user could never diagnose. Refusing to
// store it costs nothing but the evaluation such a config was always going to
// pay.
func configEvalCacheable() bool {
	configEvalNonDeterminismMu.Lock()
	defer configEvalNonDeterminismMu.Unlock()
	return configEvalNonDeterminism == ""
}

// chainObservations accumulates evaluation warnings and skipped version checks
// so cache hits can reproduce the same user-visible notices. It also tracks
// the engines whose observable behavior determines config reproducibility.
type chainObservations struct {
	nonDeterminism string
	warnings       []string
	versionNotices []configcache.VersionNotice
	engines        []*engine.Engine
}

// track remembers an engine for recordAll.
func (o *chainObservations) track(e *engine.Engine) {
	if o != nil && e != nil {
		o.engines = append(o.engines, e)
	}
}

// recordAll observes every tracked engine again.
func (o *chainObservations) recordAll() {
	if o == nil {
		return
	}
	for _, e := range o.engines {
		o.record(e)
	}
}

func (o *chainObservations) record(e *engine.Engine) {
	if o == nil || e == nil {
		return
	}
	if o.nonDeterminism != "" {
		return
	}
	if e.ObservedNonDeterminism() {
		o.nonDeterminism = e.NonDeterminismSource()
		return
	}
	o.nonDeterminism = e.ObservedSideEffect()
}

// warn records a warning the evaluation produced. It is not emitted here: the
// chain publishes every warning through publishConfigWarnings, the same call a
// hit replays the stored ones through, so a miss and a hit print the same lines.
func (o *chainObservations) warn(msg string) {
	if o == nil {
		return
	}
	o.warnings = append(o.warnings, msg)
}

// markIncomplete parks the global verdict at "not cacheable" for the duration
// of a load, so a chain that fails half-way cannot leave an earlier chain's
// verdict in place for a later reader.
func (o *chainObservations) markIncomplete() {
	configEvalNonDeterminismMu.Lock()
	configEvalNonDeterminism = "config evaluation did not complete"
	configEvalNonDeterminismMu.Unlock()
}

// publish records the chain-level verdict for configEvalCacheable and names the
// refusal at debug level. Debug, not warn: a config that reads the clock is
// unusual but legitimate, and the only consequence is that it evaluates every
// time — which is exactly what happens today for every config.
func (o *chainObservations) publish() {
	configEvalNonDeterminismMu.Lock()
	configEvalNonDeterminism = o.nonDeterminism
	configEvalNonDeterminismMu.Unlock()

	if o.nonDeterminism != "" {
		logger.Logger.Debug("config evaluation is not reproducible from the cache key; its result will not be cached",
			zap.String("source", o.nonDeterminism))
	}
}

type configSource struct {
	name      string
	path      string // file path (mutually exclusive with content)
	content   string // raw TS/JS content (for remote configs)
	isDefault bool   // true for the embedded default config
	isRemote  bool   // true for configs loaded via getRemoteConfigs()
}

type remoteConfigEntry struct {
	URL  string `json:"url"`
	Hash string `json:"hash"`
}

type beforeConfigEntry struct {
	Path string `json:"path"`
}

// loadConfig loads and parses the JavaScript configuration. It is the
// context-free entry point used by command handlers that do not thread a
// context; callers that hold one should use loadConfigWithPaths.
func loadConfig() (*config.Config, *config.ManagedConfigLayerMap, *goja.Runtime, error) {
	return loadConfigWithPaths(context.Background(), BeforeConfigPaths, NoAutoConfig, ConfigPaths)
}

// loadConfigForReconcile loads config for `config reconcile`. Unlike loadConfig it
// runs project detection (one git-root file walk) so managed config content() functions
// receive context.projectTypes / context.projectLocations and can build
// per-ecosystem output (e.g. dependabot). Detection is gated to reconciliation so other
// commands keep their detection-free, walk-free config load.
func loadConfigForReconcile(ctx context.Context) (*config.Config, *config.ManagedConfigLayerMap, *goja.Runtime, error) {
	return loadConfigImpl(ctx, BeforeConfigPaths, NoAutoConfig, ConfigPaths,
		loadConfigOptions{skipLockfileValidation: false, tolerateGitRootFailure: false, detectProjectLocations: true, evaluateManagedConfigContent: true, requireVM: true, retainManagedConfigLayers: reconcileForce})
}

// loadConfigForChainHash loads config with managed config content evaluated,
// which is what a chain hash is computed over. It is the only non-reconciliation command that
// needs the layer map.
func loadConfigForChainHash() (*config.Config, *config.ManagedConfigLayerMap, *goja.Runtime, error) {
	return loadConfigImpl(context.Background(), BeforeConfigPaths, NoAutoConfig, ConfigPaths,
		loadConfigOptions{skipLockfileValidation: false, tolerateGitRootFailure: false, detectProjectLocations: false, retainManagedConfigLayers: false, requireVM: false, evaluateManagedConfigContent: true})
}

// loadConfigForLockfileGen loads config without enforcing lockfile constraints.
// Used by config lockfile to allow bootstrapping lockfiles for apps that don't have one yet.
func loadConfigForLockfileGen() (*config.Config, *config.ManagedConfigLayerMap, *goja.Runtime, error) {
	return loadConfigImpl(context.Background(), BeforeConfigPaths, NoAutoConfig, ConfigPaths, loadConfigOptions{tolerateGitRootFailure: false, detectProjectLocations: false, evaluateManagedConfigContent: false, retainManagedConfigLayers: false, requireVM: false, skipLockfileValidation: true})
}

// loadConfigForStore loads the config for store-level commands (seed/status/
// import). Unlike project commands they operate on the GLOBAL store, so a
// broken git context (no git binary, dubious-ownership errors inside
// containers) must not be fatal — the auto-discovered project config is
// simply skipped with a warning.
func loadConfigForStore(ctx context.Context) (*config.Config, error) {
	cfg, _, _, err := loadConfigImpl(ctx, BeforeConfigPaths, NoAutoConfig, ConfigPaths, loadConfigOptions{skipLockfileValidation: false, detectProjectLocations: false, evaluateManagedConfigContent: false, retainManagedConfigLayers: false, requireVM: false, tolerateGitRootFailure: true})
	return cfg, err
}

// loadConfigWithPaths loads the default config and then sequentially loads
// additional configuration files, merging them together.
// Each config file is loaded in a separate VM and receives the previous config as input.
// Remote configs declared via getRemoteConfigs() are resolved depth-first.
func loadConfigWithPaths(ctx context.Context, beforeConfigPaths []string, noAutoConfig bool, configPaths []string) (cfg *config.Config, layerMap *config.ManagedConfigLayerMap, vm *goja.Runtime, err error) {
	return loadConfigImpl(ctx, beforeConfigPaths, noAutoConfig, configPaths, loadConfigOptions{skipLockfileValidation: false, tolerateGitRootFailure: false, detectProjectLocations: false, evaluateManagedConfigContent: false, retainManagedConfigLayers: false, requireVM: false})
}

// loadConfigOptions tweaks config loading for special-purpose commands.
type loadConfigOptions struct {
	skipLockfileValidation bool
	// tolerateGitRootFailure downgrades a failed git-root determination to a
	// warning (the auto config is skipped) instead of aborting. Store-level
	// commands set it; project commands keep the hard error so a broken git
	// context can't silently drop the project's config. loadConfigImpl also
	// sets it for the rest of a --no-auto-config load whose repository
	// metadata is unusable, so the per-source engines and the cache key's fact
	// collection degrade exactly as the loader did.
	tolerateGitRootFailure bool
	// detectProjectLocations runs project detection (one file walk) during the
	// eager content-evaluation pass and exposes the result to managed config content()
	// functions as context.projectTypes / context.projectLocations. Off by
	// default so other loads stay walk-free.
	detectProjectLocations bool
	// evaluateManagedConfigContent renders every managedConfigs entry's content() into the layer
	// map. Off by default: it reads each entry's target file from disk and calls
	// into the VM once per entry per config layer — for the shared config, 57
	// reads and 100 calls — and only `config reconcile` and `config chain-hash`
	// consume the result. Every other command discarded it, having paid for it.
	//
	// A load with this off returns an EMPTY layer map, not a partial one, so a
	// caller that needs the map must ask for it rather than find it thin.
	evaluateManagedConfigContent bool
	retainManagedConfigLayers    bool
	// requireVM declares that the caller uses the returned *goja.Runtime.
	// loadConfigForReconcile is the only such path (cmd/config_reconcile.go). A load that sets
	// it never serves from the config-evaluation cache: a hit has an evaluated
	// config and no VM, and a VM cannot be reconstructed from one. Gating on the
	// caller rather than on the artifact means the wrong shape is never produced
	// instead of being produced and hopefully not used.
	requireVM bool
}

// repoLookupInterrupted reports whether a repository-resolution failure was
// caused by the load's context being cancelled or expiring, rather than by the
// repository layout. Such a failure is never tolerated.
func repoLookupInterrupted(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func loadConfigImpl(ctx context.Context, beforeConfigPaths []string, noAutoConfig bool, configPaths []string, opts loadConfigOptions) (cfg *config.Config, lm *config.ManagedConfigLayerMap, vm *goja.Runtime, err error) {
	// Registered before the phase timer so it runs after it (defers are LIFO):
	// the report then includes the load's own total. This is the only call
	// site — every startup phase is recorded within this call, and commands
	// that os.Exit (exec) would never reach a process-exit one anyway.
	// PrintStartup prints at most once per process.
	defer reportToStderr(timing.PrintStartup)
	defer timing.StartStartupPhase(timing.PhaseLoadConfig)()
	defer trace.Start(trace.CatConfig, "loadConfig").End()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("config loading panic: %v", r)
		}
	}()

	// Determine rootPath and cwdPath for eager content evaluation
	cwdPath, cwdErr := os.Getwd()
	if cwdErr != nil {
		return nil, nil, nil, fmt.Errorf("failed to determine working directory: %w", cwdErr)
	}
	rootPath := cwdPath
	var autoConfigPath string
	var repoContext repository.Context
	var repoErr error
	if noAutoConfig {
		repoContext, repoErr = facts.GetRepoContextAt(ctx, cwdPath)
	} else {
		endRepoRoot := timing.StartStartupPhase(timing.PhaseGitRoot)
		repoContext, repoErr = facts.GetRepoContextAt(ctx, cwdPath)
		endRepoRoot()
	}
	if repoErr != nil {
		// --no-auto-config consults no checkout config, so unusable repository
		// metadata (an empty .jj, a VCS binary that cannot run) cannot change
		// what is loaded: the explicit chain loads from cwd, as it did before
		// repository resolution was introduced. Auto-discovery stays strict, and
		// a cancelled context is never tolerated.
		tolerate := opts.tolerateGitRootFailure || noAutoConfig
		if !tolerate || repoLookupInterrupted(ctx, repoErr) {
			if errors.Is(repoErr, repository.ErrGitRootResolution) {
				return nil, nil, nil, fmt.Errorf("failed to determine git root: %w", repoErr)
			}
			return nil, nil, nil, fmt.Errorf("failed to determine repository root: %w", repoErr)
		}
		switch {
		case noAutoConfig:
			logger.Logger.Debug("repository metadata is unusable; --no-auto-config loads from the working directory",
				zap.String("cwd", cwdPath), zap.Error(repoErr))
			// The per-source engines and the cache key's fact collection resolve
			// the same memoized repository context; let them degrade the same way
			// for this load only.
			opts.tolerateGitRootFailure = true
		case errors.Is(repoErr, repository.ErrGitRootResolution):
			logger.Logger.Warn("cannot determine the git root; proceeding without the project config", zap.Error(repoErr))
		default:
			logger.Logger.Warn("cannot determine the repository root; proceeding without the project config", zap.Error(repoErr))
		}
		repoContext = repository.Context{Root: "", Kind: "", GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""}
	} else if repoContext.Root != "" {
		rootPath = repoContext.Root
		if !noAutoConfig {
			discovered, autoErr := discoverAutoConfig(repoContext.Root)
			if autoErr != nil {
				return nil, nil, nil, autoErr
			}
			autoConfigPath = discovered
		}
	}

	// Snapshot the auto config BEFORE resolving the chain, because resolving it
	// reads that file (for its declared before-configs). A snapshot taken
	// afterwards would record the state a concurrent edit left behind rather
	// than the state that was read, and would stamp a key fresh for bytes nobody
	// ran. It is the only file read this early — every other chain file is first
	// read during evaluation, which the post-evaluation re-check covers — so
	// hashing more here would only re-read megabytes to learn nothing.
	var priorChain map[string]configcache.ChainFile
	if autoConfigPath != "" && configCacheUsable(opts) {
		priorChain = hashConfigPaths([]string{autoConfigPath})
	}

	sources, srcErr := buildConfigSources(ctx, beforeConfigPaths, autoConfigPath, configPaths)
	if sources != nil {
		// Recorded when the load fails too: a declared before-config that is
		// missing is part of the chain, and a watcher must see it appear.
		setConfigChainFiles(sources)
	}
	if srcErr != nil {
		return nil, nil, nil, srcErr
	}

	cache := newConfigCache(ctx, configCacheParams{
		gitRoot:       repoContext.GitRoot,
		sources:       sources,
		explicitChain: append(append([]string(nil), beforeConfigPaths...), configPaths...),
		noAutoConfig:  noAutoConfig,
		repoContext:   repoContext,
		cwd:           cwdPath,
		prior:         priorChain,
		opts:          opts,
	})
	if entry, hit := cache.load(); hit {
		// Nothing was evaluated, so there is nothing new to store — and the
		// verdict of whatever chain ran last must not be left standing for a
		// later reader.
		markConfigServedFromCache()
		publishConfigVersionNotices(entry.VersionNotices, ldflags.Version)
		publishConfigWarnings(entry.Warnings)
		setResolvedRemoteURLs(entry.RemoteURLs)
		// An EMPTY layer map, never a partial one: ManagedConfig.Content is a live
		// goja value a hit cannot reconstruct, and a caller that needs it asked
		// for evaluateManagedConfigContent, which never reaches this branch.
		emptyLayerMap := make(config.ManagedConfigLayerMap)
		return entry.Config, &emptyLayerMap, nil, nil
	}

	// Process all sources sequentially with eager content evaluation.
	// resolved: collects all remote URLs processed (for display/reporting).
	// stack: tracks URLs in the current recursion path (for cycle detection).
	var currentConfig *config.Config
	var lastVM *goja.Runtime
	obs := &chainObservations{
		versionNotices: nil,
		nonDeterminism: "", warnings: nil, engines: nil,
	}
	// Until the chain has finished evaluating, the verdict is "not cacheable":
	// an early failure must never leave the previous load's verdict standing.
	obs.markIncomplete()
	layerMap := make(config.ManagedConfigLayerMap)
	resolved := make(map[string]bool)
	stack := make(map[string]bool)

	// detectProjects runs project detection lazily and at most once (the file
	// walk is shared across config layers), returning the git-root-relative
	// {type, path} locations and their unique types for the eager content pass.
	// It is a no-op unless opts.detectProjectLocations is set.
	var (
		projFiles      []string
		projFilesReady bool
	)
	detectProjects := func(types config.MapOfProjectTypes) ([]string, []config.ProjectLocation) {
		if !opts.detectProjectLocations || rootPath == "" || len(types) == 0 {
			return nil, nil
		}
		if !projFilesReady {
			projFilesReady = true
			if files, walkErr := traverser.FindFiles(ctx, rootPath); walkErr == nil {
				projFiles = files
			} else {
				logger.Logger.Debug("project detection: file walk failed; managed config context will be empty",
					zap.Error(walkErr))
			}
		}
		locs := project.NewDetector(rootPath, types).DetectAllWithLocationsFromFiles(projFiles)
		return projectLocationsToConfig(rootPath, locs)
	}

	var managedLayers []config.ManagedConfigLayer
	for _, source := range sources {
		result, resultEngine, processErr := processConfigSource(ctx, currentConfig, source, resolved, stack, opts, obs, "")
		if processErr != nil {
			return nil, nil, nil, processErr
		}
		resultVM := resultEngine.VM()
		if result.ManagedConfigs != nil {
			managedLayers = append(managedLayers, config.ManagedConfigLayer{Name: source.name, Configs: result.ManagedConfigs, VM: resultVM})
		}

		if result.ManagedConfigs != nil && opts.evaluateManagedConfigContent {
			evalSpan := trace.Start(trace.CatConfig, "evaluateManagedConfigContent")
			pTypes, pLocs := detectProjects(result.ProjectTypes)
			evaluatedContent := config.EvaluateManagedConfigContentWithProjects(result, resultVM, rootPath, cwdPath, layerMap, pTypes, pLocs)
			config.MergeManagedConfigLayers(layerMap, source.name, evaluatedContent, result.ManagedConfigs)
			evalSpan.EndWith(trace.A("source", source.name), trace.A("entries", len(result.ManagedConfigs)))
			// content() runs arbitrary config JS, so it is observed too.
			obs.record(resultEngine)
		}

		currentConfig = result
		lastVM = resultVM
	}
	// Before publish: rendering calls content(), which the verdict must observe.
	if err := finalizeManagedConfigPlacement(currentConfig, managedLayers, rootPath, layerMap, opts, obs); err != nil {
		return nil, nil, nil, err
	}
	if opts.retainManagedConfigLayers {
		for _, history := range layerMap {
			history.SourceLayers = managedLayers
		}
	}
	obs.publish()
	publishConfigVersionNotices(obs.versionNotices, ldflags.Version)
	publishConfigWarnings(obs.warnings)

	// Collect resolved remote URLs from resolved map
	remoteURLs := make([]string, 0, len(resolved))
	for url := range resolved {
		remoteURLs = append(remoteURLs, url)
	}
	sort.Strings(remoteURLs)
	setResolvedRemoteURLs(remoteURLs)

	validateSpan := trace.Start(trace.CatConfig, "validateConfig")
	defer validateSpan.EndWith(
		trace.A("apps", len(currentConfig.Apps)),
		trace.A("tools", len(currentConfig.Tools)),
	)

	// Collected as well as logged: a hit must reproduce the warnings its miss
	// printed, or a command's stderr would depend on whether a cache happened to
	// be warm.
	configWarnings := append([]string(nil), obs.warnings...)
	var warnings []string
	if opts.skipLockfileValidation {
		warnings, err = config.ValidateAppsSkipLockfile(currentConfig.Apps, currentConfig.Runtimes)
	} else {
		warnings, err = config.ValidateApps(currentConfig.Apps, currentConfig.Runtimes)
	}
	configWarnings = append(configWarnings, warnings...)
	publishConfigWarnings(warnings)
	if err != nil {
		return nil, nil, nil, err
	}

	if err := config.ValidateName(currentConfig.Name); err != nil {
		return nil, nil, nil, err
	}
	if err := config.ValidateVersion(currentConfig.Version); err != nil {
		return nil, nil, nil, err
	}

	// Once, here: the stored config carries the links it derived, so a cache hit
	// and a fresh evaluation show a reader the same thing.
	config.ApplyDerivedOfficialURLs(currentConfig.Apps)

	if err := config.ValidateBundles(currentConfig.Bundles, currentConfig.Apps); err != nil {
		return nil, nil, nil, err
	}

	if err := config.ValidateRuntimes(currentConfig.Runtimes); err != nil {
		return nil, nil, nil, err
	}

	if err := config.ValidateManagedConfigs(currentConfig.ManagedConfigs); err != nil {
		return nil, nil, nil, err
	}
	if err := config.ResolveManagedConfigPlaceholders(currentConfig); err != nil {
		return nil, nil, nil, err
	}

	if err := config.ValidateTools(currentConfig.Tools, currentConfig.Parsers, currentConfig.Apps); err != nil {
		return nil, nil, nil, err
	}

	if err := config.ValidateExecution(currentConfig.Execution); err != nil {
		return nil, nil, nil, err
	}

	if err := config.ValidateToolFacets(currentConfig.Tools); err != nil {
		return nil, nil, nil, err
	}

	if err := config.ValidateOCI(currentConfig.OCI); err != nil {
		return nil, nil, nil, err
	}

	if err := config.ValidateParsers(currentConfig.Parsers); err != nil {
		return nil, nil, nil, err
	}

	if err := config.ValidateLsp(currentConfig.Lsp, currentConfig.Tools); err != nil {
		return nil, nil, nil, err
	}

	if len(currentConfig.IgnoreRules) > 0 {
		if _, parseErr := datamitsuignore.ParseRules(currentConfig.IgnoreRules); parseErr != nil {
			return nil, nil, nil, fmt.Errorf("invalid ignoreRules in config: %w", parseErr)
		}
	}

	// The stored config is the post-validation one, which is sound only because
	// ldflags.Version is in the key: a binary that validates differently cannot
	// read this entry.
	cache.save(obs, &configcache.Entry{
		Config:         currentConfig,
		Warnings:       configWarnings,
		VersionNotices: obs.versionNotices,
		RemoteURLs:     remoteURLs,
	})
	return currentConfig, &layerMap, lastVM, nil
}

// publishConfigWarnings emits ordinary config validation warnings.
func publishConfigWarnings(warnings []string) {
	for _, w := range warnings {
		logger.Logger.Warn(w, zap.String("source", "config"))
	}
}

// setResolvedRemoteURLs records the remote configs the chain resolved, for
// `devtools verify-all`. A hit restores the stored list rather than leaving the
// previous load's.
func setResolvedRemoteURLs(urls []string) {
	resolvedRemoteURLsMu.Lock()
	resolvedRemoteURLs = append([]string(nil), urls...)
	resolvedRemoteURLsMu.Unlock()
}

// markConfigServedFromCache parks the cacheability verdict after a hit. No
// chain was evaluated, so there is nothing to store and no observation to
// report — and, crucially, no earlier chain's verdict may be left standing.
func markConfigServedFromCache() {
	configEvalNonDeterminismMu.Lock()
	configEvalNonDeterminism = "config was served from the evaluation cache"
	configEvalNonDeterminismMu.Unlock()
}

// projectLocationsToConfig converts absolute detector locations into the
// git-root-relative {type, path} shape exposed to managed config content() functions
// (POSIX slashes, "." for the root), deduped and deterministically sorted. It
// also returns the unique sorted list of detected types. Shared by the eager
// config-load detection and the reconciliation path so both expose identical data.
func projectLocationsToConfig(rootPath string, locs []project.ProjectLocation) ([]string, []config.ProjectLocation) {
	out := make([]config.ProjectLocation, 0, len(locs))
	seen := make(map[string]bool)
	typeSet := make(map[string]bool)
	for _, l := range locs {
		rel, err := filepath.Rel(rootPath, l.Path)
		if err != nil {
			rel = l.Path
		}
		rel = filepath.ToSlash(rel)
		if rel == "" {
			rel = "."
		}
		key := l.Type + "\x00" + rel
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, config.ProjectLocation{Type: l.Type, Path: rel})
		typeSet[l.Type] = true
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Type != out[b].Type {
			return out[a].Type < out[b].Type
		}
		return out[a].Path < out[b].Path
	})

	types := make([]string, 0, len(typeSet))
	for t := range typeSet {
		types = append(types, t)
	}
	sort.Strings(types)
	return types, out
}

// buildConfigSources assembles the ordered list of config sources to process.
// Order: default → --before-config flag paths → declared before-configs → auto
// → --config paths. Declared before-configs come from the auto config's
// getBeforeConfigs() (read via the discoverBeforeConfigs pre-pass) and are
// honoured only when no --before-config flag was passed — the flag wins, which
// avoids double-loading the shared config when the pnpm wrapper is used.
// autoConfigPath is empty when there is no git-root config or --no-auto-config
// was given. A declared before-config that does not exist is an error returned
// with the whole chain, the missing file included.
func buildConfigSources(ctx context.Context, beforeConfigPaths []string, autoConfigPath string, configPaths []string) ([]configSource, error) {
	var sources []configSource
	sources = append(sources, configSource{path: "", content: "", isRemote: false, name: "default", isDefault: true})

	// --before-config flag paths (for wrappers/libraries, before auto-discovery).
	for _, p := range beforeConfigPaths {
		sources = append(sources, configSource{content: "", isDefault: false, isRemote: false, name: p, path: p})
	}

	// Record the substitution rather than performing it silently: when the flag
	// is present the auto config's own getBeforeConfigs() is never consulted, so
	// the config layer a user believes they pinned may not be the one that ran
	// (the docker images always pass --before-config from their ENTRYPOINT).
	// Debug, not info: this is the normal path for every pnpm-wrapper
	// invocation, and naming what was skipped would mean evaluating the auto
	// config in a second engine just to log it (discoverBeforeConfigs) — real
	// cost on the hot path to describe an intended override.
	if autoConfigPath != "" && len(beforeConfigPaths) > 0 {
		logger.Logger.Debug(
			"--before-config given; declared getBeforeConfigs() in the auto config are not consulted",
			zap.String("autoConfig", autoConfigPath),
			zap.Strings("beforeConfig", beforeConfigPaths),
		)
	}

	// Declared before-configs from the auto config — only when no flag overrides.
	var missing error
	if autoConfigPath != "" && len(beforeConfigPaths) == 0 {
		declared, err := discoverBeforeConfigs(ctx, autoConfigPath)
		if err != nil && declared == nil {
			return nil, err
		}
		missing = err
		for _, p := range declared {
			sources = append(sources, configSource{content: "", isDefault: false, isRemote: false, name: p, path: p})
		}
	}

	// Auto-discovered git-root config.
	if autoConfigPath != "" {
		sources = append(sources, configSource{content: "", isDefault: false, isRemote: false, name: "auto", path: autoConfigPath})
	}

	// Explicit --config paths.
	for _, p := range configPaths {
		sources = append(sources, configSource{content: "", isDefault: false, isRemote: false, name: p, path: p})
	}

	return sources, missing
}

// processConfigSource loads a single config source, resolves any remote configs
// declared via getRemoteConfigs() depth-first, then calls getConfig with the
// accumulated input. The resolved map collects all processed URLs for reporting.
// The stack map tracks URLs in the current recursion path for cycle detection;
// URLs are added before recursing and removed after, so shared (diamond)
// dependencies are allowed while true cycles are still caught. A remote layer
// inherits its parent's minimum version: it declares none of its own, and the
// version a bundle consumer must run is the parent's.
func processConfigSource(ctx context.Context, input *config.Config, source configSource, resolved map[string]bool, stack map[string]bool, opts loadConfigOptions, obs *chainObservations, inheritedMinVersion string) (*config.Config, *engine.Engine, error) {
	sourceSpan := trace.Start(trace.CatConfig, "configSource")
	defer sourceSpan.EndWith(trace.A("name", source.name))

	e, err := engine.NewWithOptions(ctx, BinaryCommandOverride,
		engine.Options{TolerateGitRootFailure: opts.tolerateGitRootFailure})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create engine: %w", err)
	}
	obs.track(e)
	vm := e.VM()

	// Load JS into VM
	switch {
	case source.isDefault:
		configString, defaultErr := config.GetDefaultConfig()
		if defaultErr != nil {
			return nil, nil, fmt.Errorf("failed to get default config: %w", defaultErr)
		}
		if _, runErr := e.RunWithTimeout(configString, 10*time.Second); runErr != nil {
			return nil, nil, fmt.Errorf("failed to run default config: %w", runErr)
		}
	case source.content != "":
		if loadErr := loadConfigString(e, source.content, source.name); loadErr != nil {
			return nil, nil, loadErr
		}
	default:
		if loadErr := loadConfigFile(e, source.path); loadErr != nil {
			return nil, nil, fmt.Errorf("failed to load config from %s: %w", source.path, loadErr)
		}
	}

	// Validate getMinVersion() for non-default, non-remote config sources.
	// Default config is embedded and always matches the current version.
	// Remote configs (loaded via getRemoteConfigs) are library configs that
	// inherit the version requirement from their parent.
	declaredMinVersion := inheritedMinVersion
	if !source.isDefault && !source.isRemote {
		sourceLabel := source.name
		if source.path != "" {
			sourceLabel = source.path
		}

		getMinVersionVal := vm.Get("getMinVersion")
		if getMinVersionVal == nil || goja.IsUndefined(getMinVersionVal) || goja.IsNull(getMinVersionVal) {
			return nil, nil, fmt.Errorf("config %s: must export getMinVersion() function returning semver string", sourceLabel)
		}

		minVersionFunc, ok := goja.AssertFunction(getMinVersionVal)
		if !ok {
			return nil, nil, fmt.Errorf("config %s: getMinVersion must be a function", sourceLabel)
		}

		minVersionResult, callErr := e.CallWithTimeout(minVersionFunc, 10*time.Second)
		if callErr != nil {
			return nil, nil, fmt.Errorf("config %s: getMinVersion() failed: %w", sourceLabel, callErr)
		}

		minVersionStr, ok := minVersionResult.Export().(string)
		if !ok {
			return nil, nil, fmt.Errorf("config %s: getMinVersion() must return a string", sourceLabel)
		}
		if minVersionStr == "" {
			return nil, nil, fmt.Errorf("config %s: getMinVersion() must return non-empty string", sourceLabel)
		}
		declaredMinVersion = minVersionStr

		skipped, err := version.CompareVersions(ldflags.Version, minVersionStr)
		if err != nil {
			return nil, nil, fmt.Errorf("config %s: %w", sourceLabel, err)
		}
		if skipped {
			obs.versionNotices = append(obs.versionNotices, configcache.VersionNotice{
				Source:   configVersionSourceLabel(source.path),
				Required: minVersionStr,
				Path:     sourceLabel,
			})
		}
	}
	// Resolve remote configs depth-first (unless SkipRemoteConfig is set)
	chainedInput := input
	if !SkipRemoteConfig {
		if fn, ok := goja.AssertFunction(vm.Get("getRemoteConfigs")); ok {
			result, callErr := e.CallWithTimeout(fn, 10*time.Second)
			if callErr != nil {
				return nil, nil, fmt.Errorf("failed to call getRemoteConfigs in %s: %w", source.name, callErr)
			}

			var entries []remoteConfigEntry
			if exportErr := vm.ExportTo(result, &entries); exportErr != nil {
				return nil, nil, fmt.Errorf("failed to parse getRemoteConfigs result in %s: %w", source.name, exportErr)
			}

			for _, entry := range entries {
				if entry.URL == "" {
					return nil, nil, fmt.Errorf("remote config entry in %s: url is required", source.name)
				}
				if entry.Hash == "" {
					return nil, nil, fmt.Errorf("remote config %s: hash is required", entry.URL)
				}
				if stack[entry.URL] {
					return nil, nil, fmt.Errorf("circular remote config dependency: %s", entry.URL)
				}
				stack[entry.URL] = true
				resolved[entry.URL] = true

				content, resolveErr := remotecfg.Resolve(ctx, entry.URL, entry.Hash, env.GetStorePath())
				if resolveErr != nil {
					delete(stack, entry.URL)
					return nil, nil, resolveErr
				}

				remoteResult, _, remoteErr := processConfigSource(ctx, chainedInput, configSource{
					path:      "",
					isDefault: false,
					name:      entry.URL,
					content:   content,
					isRemote:  true,
				}, resolved, stack, opts, obs, declaredMinVersion)
				delete(stack, entry.URL)
				if remoteErr != nil {
					return nil, nil, remoteErr
				}
				chainedInput = remoteResult
			}
		}
	}

	// Call getConfig with accumulated input
	getConfigFunc, ok := goja.AssertFunction(vm.Get("getConfig"))
	if !ok {
		return nil, nil, fmt.Errorf("getConfig is not a function in %s", source.name)
	}

	inputVal, err := configInputValue(vm, chainedInput)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to prepare config input in %s: %w", source.name, err)
	}
	endGetConfig := timing.StartStartupPhase(timing.PhaseGetConfig)
	getConfigSpan := trace.Start(trace.CatConfig, "callGetConfig")
	resultVal, callErr := e.CallWithTimeout(getConfigFunc, 10*time.Second, inputVal)
	getConfigSpan.EndWith(trace.A("source", source.name))
	endGetConfig()
	if callErr != nil {
		return nil, nil, fmt.Errorf("failed to call getConfig in %s: %w", source.name, callErr)
	}

	exportSpan := trace.Start(trace.CatConfig, "exportConfigResult")
	parsedConfig, parseErr := parseConfigResult(vm, resultVal)
	if parseErr == nil {
		for name, managed := range parsedConfig.ManagedConfigs {
			content, ok := managed.Content.(goja.Value)
			if !ok || content == nil {
				continue
			}
			fn, callable := goja.AssertFunction(content)
			if !callable {
				continue
			}
			managed.Content = e.VM().ToValue(func(call goja.FunctionCall) goja.Value {
				result, callErr := e.CallWithTimeoutThis(fn, call.This, 10*time.Second, call.Arguments...)
				if callErr != nil {
					if interrupted, ok := errors.AsType[*goja.InterruptedError](callErr); ok {
						panic(interrupted)
					}
					panic(vm.NewGoError(callErr))
				}
				return result
			})
			parsedConfig.ManagedConfigs[name] = managed
		}
	}
	exportSpan.EndWith(trace.A("source", source.name))
	if parseErr != nil {
		return nil, nil, fmt.Errorf("failed to parse config from %s: %w", source.name, parseErr)
	}

	// IgnoreRules use append semantics: previous rules are prepended to new ones
	if chainedInput != nil && len(chainedInput.IgnoreRules) > 0 {
		parsedConfig.IgnoreRules = append(chainedInput.IgnoreRules, parsedConfig.IgnoreRules...)
	}

	// A prepare-era construction in this layer must be matched by the layer's
	// own getMinVersion: an older core silently drops the field and hands the
	// app a literal ${APP_PREPARED}. Warnings go through obs so a cache hit
	// replays them (the miss's stderr must not depend on cache warmth).
	for _, w := range config.PrepareFeatureWarnings(source.name, declaredMinVersion, parsedConfig.Apps) {
		obs.warn(w)
	}

	// oci chains as a scalar through {...input} spreads; a layer that reshapes
	// its output without spreading silently drops it (there is no re-inject).
	// Surface that silent drop at debug level.
	if chainedInput != nil && chainedInput.OCI != nil && parsedConfig.OCI == nil {
		logger.Logger.Debug("config layer dropped inherited oci declaration (missing {...input} spread?)",
			zap.String("source", source.name))
	}

	// Recorded after every call into this layer's VM — the top-level run,
	// getRemoteConfigs and getConfig — so any clock or entropy read anywhere in
	// the layer reaches the chain-level verdict.
	obs.record(e)

	return parsedConfig, e, nil
}

func configInputValue(vm *goja.Runtime, input *config.Config) (goja.Value, error) {
	if input == nil {
		return vm.NewObject(), nil
	}
	inputCopy := *input
	inputCopy.IgnoreRules = nil
	value := engine.DeterministicValue(vm, &inputCopy)
	managedConfigs := value.ToObject(vm).Get("managedConfigs")
	if managedConfigs == nil || goja.IsUndefined(managedConfigs) || goja.IsNull(managedConfigs) {
		return value, nil
	}
	managedConfigsObj := managedConfigs.ToObject(vm)
	names := make([]string, 0, len(input.ManagedConfigs))
	for name := range input.ManagedConfigs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		content, ok := input.ManagedConfigs[name].Content.(goja.Value)
		if !ok || content == nil {
			continue
		}
		fn, callable := goja.AssertFunction(content)
		if !callable {
			continue
		}
		entryVal := managedConfigsObj.Get(name)
		if entryVal == nil || goja.IsUndefined(entryVal) || goja.IsNull(entryVal) {
			continue
		}
		entryObj := entryVal.ToObject(vm)
		entry := vm.NewObject()
		for _, key := range entryObj.Keys() {
			if err := entry.Set(key, entryObj.Get(key)); err != nil {
				return nil, fmt.Errorf("managed config %q property %q: %w", name, key, err)
			}
		}
		if err := entry.Set("content", func(call goja.FunctionCall) goja.Value {
			result, callErr := fn(call.This, call.Arguments...)
			if callErr != nil {
				if interrupted, ok := errors.AsType[*goja.InterruptedError](callErr); ok {
					panic(interrupted)
				}
				panic(vm.NewGoError(callErr))
			}
			return result
		}); err != nil {
			return nil, fmt.Errorf("managed config %q content: %w", name, err)
		}
		if err := managedConfigsObj.Set(name, entry); err != nil {
			return nil, fmt.Errorf("managed config %q: %w", name, err)
		}
	}
	return value, nil
}

func rejectToolPriorities(vm *goja.Runtime, result *goja.Object) error {
	tools := result.Get("tools")
	if tools == nil || goja.IsUndefined(tools) || goja.IsNull(tools) {
		return nil
	}
	toolObjects := tools.ToObject(vm)
	for _, name := range toolObjects.Keys() {
		tool, ok := toolObjects.Get(name).(*goja.Object)
		if !ok {
			continue
		}
		operations, ok := tool.Get("operations").(*goja.Object)
		if !ok {
			continue
		}
		for _, kind := range operations.Keys() {
			if op, ok := operations.Get(kind).(*goja.Object); ok {
				if priority := op.Get("priority"); priority != nil && !goja.IsUndefined(priority) {
					return fmt.Errorf("tool %q operation %q: priority was removed; use dependsOn for required ordering", name, kind)
				}
			}
		}
	}
	return nil
}

// parseConfigResult converts getConfig result to config.Config struct
func parseConfigResult(vm *goja.Runtime, resultVal goja.Value) (*config.Config, error) {
	resultObj := resultVal.ToObject(vm)
	managedConfigsVal := resultObj.Get("managedConfigs")
	usesManagedConfigs := managedConfigsVal != nil && !goja.IsUndefined(managedConfigsVal)

	if err := rejectToolPriorities(vm, resultObj); err != nil {
		return nil, err
	}

	// dependsOn edges arrive as strings or {app, as} objects. goja's ExportTo
	// converts by reflection and cannot turn a string into a struct, so the
	// mixed form is normalized in the JS value first: every edge becomes an
	// object the typed export understands.
	if err := normalizeDependsOnEdges(vm, resultObj); err != nil {
		return nil, fmt.Errorf("failed to export config: %w", err)
	}

	cfg := &config.Config{Name: "", Version: "", Apps: nil, Bundles: nil, AI: nil, Runtimes: nil, ManagedConfigs: nil, EjectConfigs: nil, ProjectTypes: nil, Tools: nil, Execution: nil, InitCommands: nil, IgnoreRules: nil, SharedStorage: nil, OCI: nil, Parsers: nil, Lsp: nil}

	if err := vm.ExportTo(resultVal, cfg); err != nil {
		return nil, fmt.Errorf("failed to export config: %w", err)
	}

	// Initialize empty maps if they are nil
	if cfg.ProjectTypes == nil {
		cfg.ProjectTypes = make(config.MapOfProjectTypes)
	}
	if cfg.Tools == nil {
		cfg.Tools = make(config.MapOfTools)
	}

	// Handle managed configs specially to preserve content functions.
	if usesManagedConfigs {
		managedConfigsObj := managedConfigsVal.ToObject(vm)
		cfg.ManagedConfigs = make(config.MapOfManagedConfigs)

		for _, key := range managedConfigsObj.Keys() {
			managedConfigVal := managedConfigsObj.Get(key)
			managedConfigObj := managedConfigVal.ToObject(vm)

			var managedConfig config.ManagedConfig

			if err := vm.ExportTo(managedConfigVal, &managedConfig); err != nil {
				return nil, fmt.Errorf("failed to export managed config %s: %w", key, err)
			}

			if contentVal := managedConfigObj.Get("content"); contentVal != nil && !goja.IsUndefined(contentVal) {
				managedConfig.Content = contentVal
			}

			if linkTargetVal := managedConfigObj.Get("linkTarget"); linkTargetVal != nil && !goja.IsUndefined(linkTargetVal) {
				managedConfig.LinkTarget = linkTargetVal.String()
			}

			cfg.ManagedConfigs[key] = managedConfig
		}
	}

	return cfg, nil
}

// normalizeDependsOnEdges rewrites every app's dependsOn entries in the JS
// result object into the {app, as} form. A plain string becomes
// {app: name, as: name}; an object is validated to carry a string app (and
// as, when present, a string) and gets its as defaulted. Entries are copied
// into a fresh array rather than mutated in place: a frozen or non-standard
// object cannot reject writes silently, and null/sparse entries are rejected
// with their index instead of reaching ExportTo as a generic conversion
// error. Goja returns a nil Value for an absent property (not undefined), so
// every absence check covers nil as well.
func normalizeDependsOnEdges(vm *goja.Runtime, resultObj *goja.Object) error {
	appsVal := resultObj.Get("apps")
	if appsVal == nil || goja.IsUndefined(appsVal) || goja.IsNull(appsVal) {
		return nil
	}
	appsObj := appsVal.ToObject(vm)
	for _, appName := range appsObj.Keys() {
		appVal := appsObj.Get(appName)
		if appVal == nil || goja.IsUndefined(appVal) || goja.IsNull(appVal) {
			continue
		}
		appObj := appVal.ToObject(vm)
		depsVal := appObj.Get("dependsOn")
		if depsVal == nil || goja.IsUndefined(depsVal) || goja.IsNull(depsVal) {
			continue
		}
		depsObj := depsVal.ToObject(vm)
		if depsObj.ClassName() != "Array" {
			return fmt.Errorf("apps.%s.dependsOn must be an array", appName)
		}
		lengthVal := depsObj.Get("length")
		if lengthVal == nil || goja.IsUndefined(lengthVal) || goja.IsNull(lengthVal) {
			continue
		}
		length := int(lengthVal.ToInteger())
		normalized := make([]any, 0, length)
		for i := range length {
			entry := depsObj.Get(strconv.Itoa(i))
			switch {
			case entry == nil || goja.IsUndefined(entry) || goja.IsNull(entry):
				return fmt.Errorf("apps.%s.dependsOn[%d]: must be an app name or {app, as}, got nothing", appName, i)
			case isJSString(entry):
				name := entry.String()
				if name == "" {
					return fmt.Errorf("apps.%s.dependsOn[%d]: empty dependency name", appName, i)
				}
				normalized = append(normalized, map[string]any{"app": name, "as": name})
			default:
				entryObj := entry.ToObject(vm)
				app := entryObj.Get("app")
				if !isJSString(app) || app.String() == "" {
					return fmt.Errorf("apps.%s.dependsOn[%d]: must be an app name or {app, as}", appName, i)
				}
				as := entryObj.Get("as")
				// A missing as is a nil Value in goja, not undefined.
				if as == nil || goja.IsUndefined(as) || goja.IsNull(as) {
					normalized = append(normalized, map[string]any{"app": app.String(), "as": app.String()})
					continue
				}
				if !isJSString(as) {
					return fmt.Errorf("apps.%s.dependsOn[%d].as must be a string", appName, i)
				}
				normalized = append(normalized, map[string]any{"app": app.String(), "as": as.String()})
			}
		}
		if err := appObj.Set("dependsOn", normalized); err != nil {
			return fmt.Errorf("apps.%s.dependsOn: %w", appName, err)
		}
	}
	return nil
}

func isJSString(v goja.Value) bool {
	return v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) && v.ExportType() != nil && v.ExportType().Kind() == reflect.String
}

// discoverAutoConfig searches for datamitsu.config.js, datamitsu.config.mjs and datamitsu.config.ts at the git root.
// Returns the path if exactly one exists, empty string if none exists,
// or an error if more than one exist.
func discoverAutoConfig(gitRoot string) (string, error) {
	// The same list source-mode's watch set uses, so a farm cannot be reported
	// fresh for a tree that has since gained a second candidate and stopped
	// loading here.
	candidates := make([]string, 0, len(sourcefarm.AutoConfigNames))
	for _, name := range sourcefarm.AutoConfigNames {
		candidates = append(candidates, filepath.Join(gitRoot, name))
	}

	var found []string
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			found = append(found, filepath.Base(p))
		}
	}

	if len(found) > 1 {
		return "", fmt.Errorf("multiple config files found at %s (%s): remove all but one", gitRoot, strings.Join(found, ", "))
	}
	if len(found) == 1 {
		return filepath.Join(gitRoot, found[0]), nil
	}
	return "", nil
}

// discoverBeforeConfigs evaluates the auto-discovered git-root config in an
// isolated VM and reads its getBeforeConfigs() declaration, returning the
// resolved absolute paths in declared order (deduped). Relative paths are
// resolved against the config file's directory; absolute paths are used as-is.
// Each declared path must exist; when one does not, every declared path comes
// back with the error, so a caller watching the chain sees the file appear. An
// absent getBeforeConfigs function returns (nil, nil) — only the auto config is
// consulted, so nested declarations in other layers are never read (scope is
// enforced structurally).
func discoverBeforeConfigs(ctx context.Context, autoConfigPath string) ([]string, error) {
	defer timing.StartStartupPhase(timing.PhaseDiscoverBeforeConfigs)()
	defer trace.Start(trace.CatConfig, "discoverBeforeConfigs").End()

	e, err := engine.New(ctx, BinaryCommandOverride)
	if err != nil {
		return nil, fmt.Errorf("failed to create engine: %w", err)
	}
	if loadErr := loadConfigFile(e, autoConfigPath); loadErr != nil {
		return nil, fmt.Errorf("failed to load config from %s: %w", autoConfigPath, loadErr)
	}
	vm := e.VM()

	fn, ok := goja.AssertFunction(vm.Get("getBeforeConfigs"))
	if !ok {
		return nil, nil
	}

	result, callErr := e.CallWithTimeout(fn, 10*time.Second)
	if callErr != nil {
		return nil, fmt.Errorf("failed to call getBeforeConfigs in %s: %w", autoConfigPath, callErr)
	}

	var entries []beforeConfigEntry
	if exportErr := vm.ExportTo(result, &entries); exportErr != nil {
		return nil, fmt.Errorf("failed to parse getBeforeConfigs result in %s: %w", autoConfigPath, exportErr)
	}

	baseDir := filepath.Dir(autoConfigPath)
	seen := make(map[string]bool)
	var paths []string
	var missing error
	for _, entry := range entries {
		if entry.Path == "" {
			return nil, fmt.Errorf("before config entry in %s: path is required", autoConfigPath)
		}
		resolved := entry.Path
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(baseDir, resolved)
		}
		resolved = filepath.Clean(resolved)
		if seen[resolved] {
			continue
		}
		if _, statErr := os.Stat(resolved); statErr != nil && missing == nil {
			missing = fmt.Errorf("before config %s: %w", resolved, statErr)
		}
		seen[resolved] = true
		paths = append(paths, resolved)
	}
	return paths, missing
}

// isPlainJavaScriptSource reports whether a config source is already plain
// JavaScript and can therefore skip the esbuild type-stripping pass.
//
// The decision is made from the file extension only, never by sniffing the
// content: a heuristic that guesses wrong hands goja a file still full of
// TypeScript and surfaces as a syntax error far from its cause. Anything
// unrecognised — .ts/.mts/.cts, a path with no extension, an OCI reference —
// keeps going through esbuild, which is a no-op for JavaScript that is already
// valid.
//
// ref is either a filesystem path or, for configs pulled in via
// getRemoteConfigs(), the source URL; the URL's path component carries the same
// extension, so both route through this one check.
func isPlainJavaScriptSource(ref string) bool {
	switch configSourceExt(ref) {
	case ".js", ".mjs":
		return true
	default:
		return false
	}
}

// configSourceExt returns ref's lowercased extension, or "" when it has none.
// For a ref carrying a scheme only the path component counts, so a bare host
// (https://example.js) and an OCI reference (oci://ghcr.io/org/cfg:v1) both
// come back without an extension instead of looking like JavaScript.
func configSourceExt(ref string) string {
	if scheme, rest, isURL := strings.Cut(ref, "://"); isURL && scheme != "" {
		_, urlPath, hasPath := strings.Cut(rest, "/")
		if !hasPath {
			return ""
		}
		urlPath, _, _ = strings.Cut(urlPath, "#")
		urlPath, _, _ = strings.Cut(urlPath, "?")
		return strings.ToLower(path.Ext(urlPath))
	}
	return strings.ToLower(filepath.Ext(ref))
}

// prepareConfigSource returns the JavaScript to execute for a config source,
// running esbuild only when the source may contain TypeScript. Skipping it for
// plain JavaScript is the single largest esbuild cost per invocation: the
// shared oci-ghcr config is a ~2 MB file that never had types to strip.
//
// The PhaseStripTypes timing observation doubles as the seam tests use to check
// which sources actually reach esbuild.
func prepareConfigSource(content, ref string) (string, error) {
	if isPlainJavaScriptSource(ref) {
		return content, nil
	}

	endStrip := timing.StartStartupPhase(timing.PhaseStripTypes)
	defer endStrip()
	return config.StripTypes(content)
}

// loadConfigFile loads and executes a single configuration file in the given engine.
func loadConfigFile(e *engine.Engine, path string) error {
	readSpan := trace.Start(trace.CatConfig, "readConfigFile")
	data, err := os.ReadFile(path)
	readSpan.EndWith(trace.A("path", path), trace.A("bytes", len(data)))
	if err != nil {
		return fmt.Errorf("failed to read config file: %w", err)
	}

	jsCode, err := prepareConfigSource(string(data), path)
	if err != nil {
		return fmt.Errorf("failed to strip types: %w", err)
	}

	// The single largest unattributed cost in a cold `datamitsu <anything>`:
	// goja compiles and then executes the whole config source, and the shared
	// wrapper config is a ~2 MB file. Compilation and execution are separated
	// here rather than left inside RunWithTimeout because they answer different
	// questions — parsing scales with source bytes, the top-level run with what
	// the config actually does at load time — and only the split says which one
	// a cache would have to eliminate.
	compileSpan := trace.Start(trace.CatConfig, "compileConfig")
	program, err := goja.Compile(path, jsCode, false)
	compileSpan.EndWith(trace.A("path", path), trace.A("bytes", len(jsCode)))
	if err != nil {
		return fmt.Errorf("failed to compile config: %w", err)
	}

	runSpan := trace.Start(trace.CatConfig, "runConfigTopLevel")
	_, err = e.RunProgramWithTimeout(program, 10*time.Second)
	runSpan.EndWith(trace.A("path", path))
	if err != nil {
		return fmt.Errorf("failed to execute config: %w", err)
	}

	return nil
}

// loadConfigString loads and executes a config from a string content in the given engine.
// Types are stripped first unless sourceName identifies the content as plain
// JavaScript (see isPlainJavaScriptSource).
func loadConfigString(e *engine.Engine, content, sourceName string) error {
	jsCode, err := prepareConfigSource(content, sourceName)
	if err != nil {
		return fmt.Errorf("failed to strip types from %s: %w", sourceName, err)
	}

	runSpan := trace.Start(trace.CatConfig, "vmRunConfig")
	_, err = e.RunWithTimeout(jsCode, 10*time.Second)
	runSpan.EndWith(trace.A("path", sourceName), trace.A("bytes", len(jsCode)))
	if err != nil {
		return fmt.Errorf("failed to execute config %s: %w", sourceName, err)
	}

	return nil
}
