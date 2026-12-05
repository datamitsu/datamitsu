package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/datamitsu/datamitsu/internal/binmanager"
	clr "github.com/datamitsu/datamitsu/internal/color"
	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/env"
	"github.com/datamitsu/datamitsu/internal/facts"
	"github.com/datamitsu/datamitsu/internal/ldflags"
	"github.com/datamitsu/datamitsu/internal/managedconfig"
	"github.com/datamitsu/datamitsu/internal/ocibundle"
	"github.com/datamitsu/datamitsu/internal/project"
	"github.com/datamitsu/datamitsu/internal/repository"
	"github.com/datamitsu/datamitsu/internal/runtimemanager"
	"github.com/datamitsu/datamitsu/internal/term"
	"github.com/datamitsu/datamitsu/internal/ui"

	"github.com/spf13/cobra"
)

var (
	initDryRun            bool
	initAll               bool
	initSkipDownload      bool
	initFailOnDownloadErr bool
	initQuiet             bool
)

var initCmd = &cobra.Command{
	Aliases:                    nil,
	SuggestFor:                 nil,
	GroupID:                    "",
	Example:                    "",
	ValidArgs:                  nil,
	ValidArgsFunction:          nil,
	Args:                       nil,
	ArgAliases:                 nil,
	BashCompletionFunction:     "",
	Deprecated:                 "",
	Annotations:                nil,
	Version:                    "",
	PersistentPreRun:           nil,
	PersistentPreRunE:          nil,
	PreRun:                     nil,
	PreRunE:                    nil,
	Run:                        nil,
	PostRun:                    nil,
	PostRunE:                   nil,
	PersistentPostRun:          nil,
	PersistentPostRunE:         nil,
	FParseErrWhitelist:         cobra.FParseErrWhitelist{UnknownFlags: false, UnknownFlagsHandling: 0},
	CompletionOptions:          cobra.CompletionOptions{DisableDefaultCmd: false, DisableNoDescFlag: false, DisableDescriptions: false, HiddenDefaultCmd: false, DefaultShellCompDirective: nil},
	TraverseChildren:           false,
	Hidden:                     false,
	SilenceErrors:              false,
	SilenceUsage:               false,
	DisableFlagParsing:         false,
	DisableAutoGenTag:          false,
	DisableFlagsInUseLine:      false,
	DisableSuggestions:         false,
	SuggestionsMinimumDistance: 0,
	Use:                        "init",
	Short:                      "Initialize project - download binaries and run init commands",
	Long: `Downloads required binaries and runs initialization commands (like npm install, lefthook install, etc.)
By default, downloads only Required binaries with concurrency of 3 (configurable via DATAMITSU_CONCURRENCY env var).`,
	RunE: runInit,
}

func init() {
	initCmd.Flags().BoolVar(&initQuiet, "quiet", false, "Suppress routine output unless managed state changes")
	initCmd.Flags().BoolVar(&initDryRun, "dry-run", false, "Show what would be done without making changes")
	initCmd.Flags().BoolVar(&initAll, "all", false, "Download all binaries (both required and optional)")
	initCmd.Flags().BoolVar(&initSkipDownload, "skip-download", false, "Skip binary downloads")
	initCmd.Flags().BoolVar(&initFailOnDownloadErr, "fail-on-download-error", false, "Stop init process if any binary download fails")
	rootCmd.AddCommand(initCmd)
}

func runInit(_ *cobra.Command, _ []string) error {
	ctx := context.Background()
	start := time.Now()

	// Activate the shared display so downloads (binaries, runtimes, JARs) render
	// as bars in one container on a terminal, or throttled lines under CI. The
	// whole run is framed as one "init" bracket; section bodies print safely
	// above any active bars.
	disp := ui.New(term.DetectMode())
	quietDisplay := initQuiet && !initDryRun && resolveLogFormat() != "jsonl" && !verbose
	disp.SetQuiet(quietDisplay)
	restore := ui.Activate(disp)
	defer func() {
		disp.Close()
		restore()
	}()

	cwdPath, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("failed to get cwd: %w", err)
	}

	repoContext, err := facts.GetRepoContextAt(ctx, cwdPath)
	if err != nil {
		if errors.Is(err, repository.ErrGitRootResolution) {
			return fmt.Errorf("failed to get git root: %w", err)
		}
		return fmt.Errorf("failed to determine repository root: %w", err)
	}
	rootPath := repoContext.Root
	if rootPath == "" {
		return errors.New("failed to get git root or repository root: no repository found")
	}

	if err := checkInitRepoRoot(cwdPath, rootPath); err != nil {
		return err
	}

	cfg, _, _, err := loadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	if !quietDisplay {
		disp.Banner(ldflags.PackageName, ldflags.Version, ciText(cfg.DisplayName()), ciText(cfg.Version))
	}

	detector := project.NewDetector(rootPath, cfg.ProjectTypes)
	projectTypes, err := detector.DetectAll(ctx)
	if err != nil {
		return fmt.Errorf("failed to detect project types: %w", err)
	}

	// Open the single init frame: bold bracket header + dimmed project types.
	disp.PhaseOpen("init")
	if len(projectTypes) == 0 {
		disp.PhaseBody(clr.Yellow("no project types detected"))
	} else {
		shortTypes := make([]string, len(projectTypes))
		for i, pt := range projectTypes {
			shortTypes[i] = shortInitType(pt)
		}
		disp.PhaseBody(clr.Faint(strings.Join(shortTypes, " · ")))
	}
	if initDryRun {
		disp.PhaseBody("")
		disp.PhaseBody(clr.Cyan("dry-run") + clr.Faint(" — no changes will be made"))
	}

	rm := runtimemanager.New(cfg.Runtimes)
	binMgr := binmanager.New(cfg.Apps, cfg.Bundles, rm)
	binMgr.SetToolCacheRoot(rootPath)

	var runtimeCount, toolCount, bundleCount, linkCount, preparedCount, failed int
	stateChanged := false

	if !initSkipDownload && !initDryRun {
		// Seed the install set from the declared OCI bundle first (demand-
		// driven), so the runtime/binary/app installs below hit seeded store
		// content instead of the network.
		apps, err := initInstallAppNames(cfg, initAll)
		if err != nil {
			return err
		}
		runtimes, err := initRuntimeNames(cfg, initAll)
		if err != nil {
			return err
		}
		seedChanged, err := ocibundle.AutoSeed(ctx, cfg, apps, runtimes)
		if err != nil {
			return fmt.Errorf("failed to seed store from oci bundle: %w", err)
		}
		stateChanged = stateChanged || seedChanged

		n, f, changed, rErr := reportRuntimes(ctx, disp, rm, cfg, initAll)
		if rErr != nil {
			return fmt.Errorf("failed to install runtimes: %w", rErr)
		}
		runtimeCount, failed = n, failed+f
		if quietDisplay {
			stateChanged = stateChanged || changed
		}

		var beforeTools map[string]bool
		if quietDisplay {
			beforeTools = installedToolState(binMgr, cfg)
		}
		n, f, rErr = reportTools(ctx, disp, binMgr)
		if rErr != nil {
			return fmt.Errorf("failed to install tools: %w", rErr)
		}
		toolCount, failed = n, failed+f
		if quietDisplay {
			stateChanged = stateChanged || !sameRuntimeState(beforeTools, installedToolState(binMgr, cfg))
		}
		var beforeLinks map[string]bool
		if quietDisplay {
			beforeLinks = installedRuntimeAppState(binMgr, cfg)
		}
		if err := installRuntimeAppsWithLinks(ctx, binMgr, cfg, initAll); err != nil {
			return fmt.Errorf("failed to install runtime apps with links: %w", err)
		}
		if quietDisplay {
			stateChanged = stateChanged || !sameRuntimeState(beforeLinks, installedRuntimeAppState(binMgr, cfg))
		}
	}

	// The prepare phase: every installed app that declares a step runs it
	// once (dependencies first), including binaries the tools phase found
	// already cached. --skip-download and --dry-run skip it with the install
	// phases, and it runs before initCommands, which may invoke prepared
	// apps.
	if !initSkipDownload && !initDryRun {
		var beforePrepared map[string]bool
		if quietDisplay {
			beforePrepared = preparedState(binMgr, cfg, initAll)
		}
		n, f, pErr := reportPrepared(ctx, disp, binMgr, cfg, initAll)
		if pErr != nil {
			return fmt.Errorf("failed to prepare apps: %w", pErr)
		}
		preparedCount, failed = n, failed+f
		if quietDisplay {
			stateChanged = stateChanged || !sameRuntimeState(beforePrepared, preparedState(binMgr, cfg, initAll))
		}
	}

	if !initDryRun {
		n, f, changed, bErr := reportBundles(ctx, disp, binMgr, initSkipDownload)
		if bErr != nil {
			return fmt.Errorf("failed to install bundles: %w", bErr)
		}
		bundleCount, failed = n, failed+f
		if quietDisplay {
			stateChanged = stateChanged || changed
		}
	}
	command, _ := facts.ResolveBinaryCommandForInit(BinaryCommandOverride)
	ex, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to determine executable path: %w", err)
	}
	marker := managedconfig.LauncherMarker{Command: command, BinaryPath: ex, CoreVersion: ldflags.Version}
	var markerBefore managedconfig.LauncherMarker
	var hadMarkerBefore bool
	if quietDisplay {
		markerBefore, hadMarkerBefore = managedconfig.ReadLauncherMarker(rootPath)
	}
	var beforeArtifacts map[string]artifactState
	if quietDisplay {
		beforeArtifacts, err = configuredLinkState(rootPath)
		if err != nil {
			return fmt.Errorf("failed to inspect managed links: %w", err)
		}
	}
	linkCount, err = reportConfigLinks(disp, rootPath, cfg, binMgr, initDryRun)
	if err != nil {
		return fmt.Errorf("failed to set up config links: %w", err)
	}
	if quietDisplay {
		afterArtifacts, snapshotErr := configuredLinkState(rootPath)
		if snapshotErr != nil {
			return fmt.Errorf("failed to inspect managed links: %w", snapshotErr)
		}
		stateChanged = stateChanged || !sameLinkState(beforeArtifacts, afterArtifacts)
	}
	changed, err := reportInternalConfigs(disp, rootPath, cfg, initDryRun)
	if err != nil {
		return fmt.Errorf("failed to write internal configs: %w", err)
	}
	stateChanged = stateChanged || changed
	_, err = reportLauncherMarker(disp, rootPath, command, initDryRun)
	if err != nil {
		return err
	}
	if quietDisplay {
		stateChanged = stateChanged || !initDryRun && (!hadMarkerBefore || markerBefore != marker)
	}

	if !initDryRun && cfg.AI != nil {
		aiChanged, aiErr := managedconfig.InstallAI(ctx, repoContext, cfg, binMgr.GetBundleRoot, disp.Diagnosticf)
		if aiErr != nil {
			return fmt.Errorf("failed to provision AI artifacts: %w", aiErr)
		}
		stateChanged = stateChanged || aiChanged
		if aiChanged {
			initLabelLine(disp, "ai", "updated")
		}
	}

	hookErr := reportInitCommands(ctx, disp, rootPath, projectTypes, cfg, binMgr, initDryRun)

	if quietDisplay {
		if stateChanged {
			if _, err := fmt.Fprintln(os.Stdout, "datamitsu: init changed managed state"); err != nil {
				return fmt.Errorf("write init result: %w", err)
			}
		}
		if failed > 0 {
			disp.Diagnosticf("Init completed with %d failed item(s)\n", failed)
		}
	} else {
		printInitFooter(disp, initFooterCounts{
			types:    len(projectTypes),
			runtimes: runtimeCount,
			tools:    toolCount,
			bundles:  bundleCount,
			prepared: preparedCount,
			links:    linkCount,
			failed:   failed,
			dur:      ui.FormatDurationShort(time.Since(start).Milliseconds()),
			dryRun:   initDryRun,
			hadError: hookErr != nil,
		})
	}

	if hookErr != nil {
		return hookErr
	}

	return nil
}

// initRow is one item line in an install sub-section (runtimes/tools/bundles).
type initRow struct {
	sym        string
	name       string
	status     string
	diagnostic bool
}

// okRows builds success rows (green ✓, faint status) for a list of names.
func okRows(names []string, status string) []initRow {
	rows := make([]initRow, 0, len(names))
	for _, name := range names {
		rows = append(rows, initRow{diagnostic: false, sym: clr.Green("✓"), name: name, status: clr.Faint(status)})
	}
	return rows
}

// skipRows builds skipped rows (faint ⊘ glyph and status) for a list of names.
func skipRows(names []string) []initRow {
	rows := make([]initRow, 0, len(names))
	for _, name := range names {
		rows = append(rows, initRow{sym: clr.Faint("⊘"), name: name, status: clr.Faint("skipped"), diagnostic: true})
	}
	return rows
}

// skipRowsWithReason builds skipped rows that show why each binary was skipped
// (e.g. "no binary for linux/arm64/musl") instead of a bare "skipped".
func skipRowsWithReason(skipped []binmanager.SkippedBinary) []initRow {
	rows := make([]initRow, 0, len(skipped))
	for _, s := range skipped {
		status := "skipped"
		if s.Reason != "" {
			status += ": " + s.Reason
		}
		rows = append(rows, initRow{sym: clr.Faint("⊘"), name: s.Name, status: clr.Faint(status), diagnostic: true})
	}
	return rows
}

// failRow builds a failure row (red ✗ and red message).
func failRow(name string, err error) initRow {
	msg := "failed"
	if err != nil {
		msg = "failed: " + err.Error()
	}
	return initRow{sym: clr.Red("✗"), name: name, status: clr.Red(msg), diagnostic: true}
}

// initSection renders one "┃ <title>" sub-section with item rows, aligning the
// status column to the widest name. Nothing is printed for an empty section.
func initSection(disp *ui.Display, title string, rows []initRow) {
	if len(rows) == 0 {
		return
	}
	disp.PhaseBody("")
	disp.PhaseBody(clr.Bold(title))
	width := 0
	for _, r := range rows {
		if n := utf8.RuneCountInString(r.name); n > width {
			width = n
		}
	}
	for _, r := range rows {
		pad := strings.Repeat(" ", width-utf8.RuneCountInString(r.name)+2)
		line := "  " + r.sym + " " + r.name + pad + r.status
		if disp.IsQuiet() && r.diagnostic {
			disp.Diagnosticf("%s\n", line)
		} else {
			disp.PhaseBody(line)
		}
	}
}

// initLabelWidth aligns the compact "links"/"hooks" label lines.
const initLabelWidth = 7

// initLabelLine renders a compact "┃ <label>   <value>" line (preceded by a
// spacer), used for the links and hooks summaries.
func initLabelLine(disp *ui.Display, label, value string) {
	disp.PhaseBody("")
	pad := strings.Repeat(" ", max(initLabelWidth-utf8.RuneCountInString(label), 1))
	disp.PhaseBody(clr.Bold(label) + pad + value)
}

func reportRuntimes(ctx context.Context, disp *ui.Display, rm *runtimemanager.RuntimeManager, cfg *config.Config, includeAll bool) (count, failed int, changed bool, err error) {
	names, err := initRuntimeNames(cfg, includeAll)
	if err != nil {
		return 0, 0, false, err
	}
	if len(names) == 0 {
		return 0, 0, false, nil
	}
	var before map[string]bool
	if disp.IsQuiet() {
		before = runtimeInstallState(rm, names)
	}
	stats, err := rm.InstallRuntimes(ctx, names, env.GetConcurrency())
	if disp.IsQuiet() {
		changed = !sameRuntimeState(before, runtimeInstallState(rm, names))
	}
	if err != nil {
		return 0, 0, changed, err
	}
	rows := okRows(stats.Downloaded, "downloaded")
	rows = append(rows, okRows(stats.AlreadyCached, "cached")...)
	rows = append(rows, skipRows(stats.Skipped)...)
	for _, f := range stats.Failed {
		rows = append(rows, failRow(f.Name, f.Error))
	}
	initSection(disp, "runtimes", rows)
	if initFailOnDownloadErr && len(stats.Failed) > 0 {
		return 0, 0, changed, fmt.Errorf("failed to download %d runtime(s)", len(stats.Failed))
	}
	return len(stats.Downloaded) + len(stats.AlreadyCached), len(stats.Failed), changed, nil
}

// reportPrepared runs the prepare steps of the init set: every installed
// app that declares one, dependencies first. The rows distinguish "prepared"
// (the step ran now) from "ready" (the state was already there — built
// earlier or seeded from a bundle).
func reportPrepared(ctx context.Context, disp *ui.Display, binMgr *binmanager.BinManager, cfg *config.Config, includeAll bool) (count, failed int, err error) {
	names, err := initInstallAppNames(cfg, includeAll)
	if err != nil {
		return 0, 0, err
	}
	var rows []initRow
	prepared := 0
	for _, name := range names {
		app, ok := cfg.Apps[name]
		if !ok || app.Prepare == nil {
			continue
		}
		// The init install set is an overapproximation (--all includes
		// runtime apps nothing provisions): a step runs only for an app
		// that is actually installed, and an absent one is a visible skip,
		// not a failure — its first `exec`/`check` installs and prepares it.
		if !binMgr.AppInstalled(name) {
			rows = append(rows, initRow{diagnostic: false, name: name, sym: clr.Faint("⊘"), status: clr.Faint("not installed")})
			continue
		}
		before, keyErr := binMgr.PreparedStateReady(name)
		if keyErr != nil {
			rows = append(rows, failRow(name, keyErr))
			failed++
			continue
		}
		if before {
			rows = append(rows, initRow{diagnostic: false, name: name, sym: clr.Green("✓"), status: clr.Faint("ready")})
			prepared++
			continue
		}
		if err := binMgr.EnsurePrepared(ctx, name); err != nil {
			rows = append(rows, failRow(name, err))
			failed++
			continue
		}
		rows = append(rows, initRow{diagnostic: false, name: name, sym: clr.Green("✓"), status: clr.Faint("prepared")})
		prepared++
	}
	initSection(disp, "prepare", rows)
	return prepared, failed, nil
}

func reportTools(ctx context.Context, disp *ui.Display, binMgr *binmanager.BinManager) (count, failed int, err error) {
	stats, err := binMgr.InstallWithConcurrency(ctx, initAll, env.GetConcurrency(), initFailOnDownloadErr)
	if err != nil {
		return 0, 0, err
	}
	rows := okRows(stats.Downloaded, "downloaded")
	rows = append(rows, okRows(stats.AlreadyCached, "cached")...)
	rows = append(rows, skipRowsWithReason(stats.Skipped)...)
	for _, f := range stats.Failed {
		rows = append(rows, failRow(f.Name, f.Error))
	}
	initSection(disp, "tools", rows)
	return len(stats.Downloaded) + len(stats.AlreadyCached), len(stats.Failed), nil
}

func reportBundles(ctx context.Context, disp *ui.Display, binMgr *binmanager.BinManager, skipDownload bool) (count, failed int, changed bool, err error) {
	stats, err := binMgr.InstallBundles(ctx, skipDownload)
	rows := okRows(stats.Installed, "installed")
	rows = append(rows, okRows(stats.AlreadyCached, "cached")...)
	rows = append(rows, skipRows(stats.Skipped)...)
	for _, f := range stats.Failed {
		rows = append(rows, failRow(f.Name, f.Error))
	}
	initSection(disp, "bundles", rows)
	changed = len(stats.Installed) > 0
	if err != nil {
		return 0, 0, changed, err
	}
	return len(stats.Installed) + len(stats.AlreadyCached), len(stats.Failed), changed, nil
}

func reportConfigLinks(disp *ui.Display, rootPath string, cfg *config.Config, binMgr *binmanager.BinManager, dryRun bool) (int, error) {
	createdLinks, err := materializeInstalledLinks(rootPath, cfg, binMgr, bundleResolverFor(cfg, binMgr), dryRun)
	if err != nil {
		return 0, err
	}

	n := len(createdLinks)
	if n > 0 {
		value := fmt.Sprintf("%d linked", n)
		if dryRun {
			value = fmt.Sprintf("would link %d", n)
		}
		initLabelLine(disp, "links", value+clr.Faint(" → .datamitsu/"))
	}
	return n, nil
}

// reportInternalConfigs writes .datamitsu/configs/ — the managed configs that
// live outside the repository until a project ejects them — and prints one
// line when there are any.
func reportInternalConfigs(disp *ui.Display, rootPath string, cfg *config.Config, dryRun bool) (bool, error) {
	res, err := managedconfig.WriteInternalConfigs(rootPath, cfg.ManagedConfigs, dryRun)
	if err != nil {
		return false, err
	}
	n := len(res.Written) + len(res.Unchanged)
	if n > 0 || len(res.Removed) > 0 {
		value := fmt.Sprintf("%d rendered", n)
		if dryRun {
			value = fmt.Sprintf("would render %d", n)
		}
		var changes []string
		if len(res.Written) > 0 && len(res.Unchanged) > 0 {
			changes = append(changes, fmt.Sprintf("%d updated", len(res.Written)))
		}
		if len(res.Removed) > 0 {
			changes = append(changes, fmt.Sprintf("%d removed", len(res.Removed)))
		}
		suffix := " → " + config.DatamitsuDirName + "/" + config.InternalConfigsDir + "/"
		if len(changes) > 0 {
			suffix += " · " + strings.Join(changes, " · ")
		}
		initLabelLine(disp, "configs", value+clr.Faint(suffix))
	}
	return !dryRun && res.Changed(), nil
}

// reportLauncherMarker records how this init was invoked in
// .datamitsu/launcher.json, so hook commands rendered later
// (facts().binaryCommand) invoke datamitsu the same way.
func reportLauncherMarker(disp *ui.Display, rootPath, command string, dryRun bool) (bool, error) {
	ex, err := os.Executable()
	if err != nil {
		return false, fmt.Errorf("failed to determine executable path: %w", err)
	}
	marker := managedconfig.LauncherMarker{Command: command, BinaryPath: ex, CoreVersion: ldflags.Version}
	oldMarker, hadMarker := managedconfig.ReadLauncherMarker(rootPath)
	if err := managedconfig.WriteLauncherMarker(rootPath, marker, dryRun); err != nil {
		return false, err
	}
	value := command + clr.Faint(" → "+config.DatamitsuDirName+"/"+managedconfig.LauncherMarkerName)
	if dryRun {
		value = "would record " + command
	}
	initLabelLine(disp, "launcher", value)
	return !dryRun && (!hadMarker || oldMarker != marker), nil
}

// materializeInstalledLinks (re)builds .datamitsu/ symlinks for every link-app
// and bundle that is currently installed, skipping any whose install root does
// not yet resolve. Links thus follow installation: a deferred app (e.g. slidev,
// installed lazily on first `dm exec`) contributes no link until it exists on
// disk, at which point the exec path calls this to add it. Shared by init (after
// its install phase) and exec. When nothing installed has links, it still lays
// down .datamitsu/ with type definitions for IDE config autocomplete.
func materializeInstalledLinks(rootPath string, cfg *config.Config, appResolver, bundleResolver managedconfig.InstallRootResolver, dryRun bool) ([]string, error) {
	if !hasAnyLinks(cfg.Apps, cfg.Bundles) {
		// No links configured anywhere; still lay down .datamitsu/ type definitions.
		if err := managedconfig.CreateDatamitsuTypeDefinitions(rootPath, dryRun); err != nil {
			return nil, err
		}
		return nil, nil
	}

	apps := installedAppsWithLinks(cfg.Apps, appResolver)

	bundles := binmanager.MapOfBundles{}
	if bundleResolver != nil {
		bundles = installedBundlesWithLinks(cfg.Bundles, bundleResolver)
	}

	if len(apps) == 0 && len(bundles) == 0 {
		// Nothing installed to link; still create .datamitsu/ with type definitions
		// so /// <reference path=".datamitsu/datamitsu.config.d.ts" /> resolves.
		if err := managedconfig.CreateDatamitsuTypeDefinitions(rootPath, dryRun); err != nil {
			return nil, err
		}
		return nil, nil
	}

	return managedconfig.CreateDatamitsuLinks(rootPath, apps, appResolver, bundles, bundleResolver, dryRun)
}

// bundleResolverFor returns an InstallRootResolver for bundles, or nil when the
// config declares no bundles.
func bundleResolverFor(cfg *config.Config, binMgr *binmanager.BinManager) managedconfig.InstallRootResolver {
	if len(cfg.Bundles) == 0 {
		return nil
	}
	return &bundleRootResolver{bm: binMgr}
}

// installedAppsWithLinks returns the subset of apps that declare Links and whose
// install root currently resolves (i.e. the app is installed on disk).
func installedAppsWithLinks(apps binmanager.MapOfApps, resolver managedconfig.InstallRootResolver) binmanager.MapOfApps {
	out := make(binmanager.MapOfApps, len(apps))
	for name, app := range apps {
		if len(app.Links) == 0 {
			continue
		}
		if _, err := resolver.GetInstallRoot(name); err != nil {
			continue // not installed (e.g. deferred) — its link is created on install
		}
		out[name] = app
	}
	return out
}

// installedBundlesWithLinks returns the subset of bundles that declare Links and
// whose install root currently resolves.
func installedBundlesWithLinks(bundles binmanager.MapOfBundles, resolver managedconfig.InstallRootResolver) binmanager.MapOfBundles {
	out := make(binmanager.MapOfBundles, len(bundles))
	for name, bundle := range bundles {
		if bundle == nil || len(bundle.Links) == 0 {
			continue
		}
		if _, err := resolver.GetInstallRoot(name); err != nil {
			continue
		}
		out[name] = bundle
	}
	return out
}

func reportInitCommands(ctx context.Context, disp *ui.Display, rootPath string, projectTypes []string, cfg *config.Config, binMgr *binmanager.BinManager, dryRun bool) error {
	names := make([]string, 0, len(cfg.InitCommands))
	for name := range cfg.InitCommands {
		names = append(names, name)
	}
	sort.Strings(names)

	type hookResult struct {
		name string
		ok   bool
	}
	var results []hookResult
	var failOutput string
	var hookErr error

	for _, name := range names {
		ic := cfg.InitCommands[name]

		if !isApplicableInitCommand(ic, projectTypes) {
			continue
		}
		if ic.When != "" {
			if _, statErr := os.Stat(filepath.Join(rootPath, ic.When)); os.IsNotExist(statErr) {
				continue
			}
		}

		if dryRun {
			results = append(results, hookResult{name: name, ok: true})
			continue
		}

		// Capture output and surface it only on failure, so a clean run shows just
		// the hook name instead of the tool's own chatter (e.g. lefthook sync).
		out, err := binMgr.ExecCaptured(ctx, ic.Command, ic.Args)
		if err != nil {
			results = append(results, hookResult{name: name, ok: false})
			failOutput = out
			hookErr = fmt.Errorf("failed to run %s: %w", name, err)
			break
		}
		results = append(results, hookResult{name: name, ok: true})
	}

	if len(results) > 0 {
		parts := make([]string, 0, len(results))
		for _, r := range results {
			if r.ok {
				parts = append(parts, clr.Green("✓")+" "+r.name)
			} else {
				parts = append(parts, clr.Red("✗")+" "+r.name)
			}
		}
		initLabelLine(disp, "hooks", strings.Join(parts, "  "))
	}

	if hookErr != nil {
		for line := range strings.SplitSeq(strings.TrimRight(failOutput, "\n"), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			disp.Diagnosticf("  %s\n", clr.Red(line))
		}
	}

	return hookErr
}

// initFooterCounts carries the tallies shown in the closing bracket rule.
type initFooterCounts struct {
	types, runtimes, tools, bundles, prepared, links, failed int
	dur                                                      string
	dryRun, hadError                                         bool
}

// printInitFooter renders the closing "┗━ … ━" rule summarizing the run.
func printInitFooter(disp *ui.Display, c initFooterCounts) {
	add := func(parts []string, n int, singular, plural string) []string {
		if n <= 0 {
			return parts
		}
		word := plural
		if n == 1 {
			word = singular
		}
		return append(parts, fmt.Sprintf("%d %s", n, word))
	}

	var parts []string
	parts = add(parts, c.types, "type", "types")
	parts = add(parts, c.runtimes, "runtime", "runtimes")
	parts = add(parts, c.tools, "tool", "tools")
	parts = add(parts, c.bundles, "bundle", "bundles")
	parts = add(parts, c.prepared, "prepared", "prepared")
	parts = add(parts, c.links, "link", "links")
	parts = append(parts, c.dur)
	body := strings.Join(parts, " · ")

	prefix := "ready"
	switch {
	case c.hadError:
		prefix = "failed"
	case c.dryRun:
		prefix = "dry-run"
	}

	plain := prefix + " · " + body
	coloredPrefix := clr.Bold(prefix)
	if c.hadError {
		coloredPrefix = clr.Bold(clr.Red(prefix))
	}
	colored := coloredPrefix + clr.Faint(" · "+body)
	if c.failed > 0 {
		fp := fmt.Sprintf("%d failed", c.failed)
		plain += " · " + fp
		colored += clr.Faint(" · ") + clr.Red(fp)
	}

	disp.PhaseClose(plain, colored)
}

// shortInitType trims the redundant "-package"/"-project" suffix from a detected
// project type for the compact header line (e.g. "golang-package" → "golang").
func shortInitType(s string) string {
	s = strings.TrimSuffix(s, "-package")
	s = strings.TrimSuffix(s, "-project")
	return s
}

// commandInfoGetter abstracts GetCommandInfo for testability. The install
// phase uses the InstallOnly variant: init's own prepare phase runs the
// steps afterwards, in one place, including apps whose binaries were
// already cached.
type commandInfoGetter interface {
	GetCommandInfo(ctx context.Context, appName string) (*binmanager.CommandInfo, error)
	GetCommandInfoInstallOnly(ctx context.Context, appName string) (*binmanager.CommandInfo, error)
}

func installRuntimeAppsWithLinks(ctx context.Context, binMgr *binmanager.BinManager, cfg *config.Config, installAll bool) error {
	names, err := smartInitInstallSet(cfg, installAll)
	if err != nil {
		return err
	}
	return installSmartInitApps(ctx, binMgr, names)
}

// smartInitInstallSet returns the runtime-managed link-apps init installs.
//
// With installAll, every runtime link-app (Lazy included) is installed. In the
// default (smart) mode the set is the link-apps referenced by a tool, plus every
// non-lazy runtime link-app — the latter covers apps whose links are consumed by
// hooks or ManagedConfig, which scanReferencedApps cannot see (e.g. commitlint, run
// by the commit-msg hook with its config imported via a `.datamitsu/` symlink).
// Only apps explicitly marked Lazy (e.g. slidev) are deferred; they install on
// first `dm exec`, which is when their links matter.
// The selected roots' dependsOn closure is included regardless of dependency flags.
func smartInitInstallSet(cfg *config.Config, installAll bool) ([]string, error) {
	var roots []string
	if installAll {
		roots = filterAppsForSmartInit(cfg.Apps, allAppNames(cfg.Apps))
	} else {
		referenced := filterAppsForSmartInit(cfg.Apps, scanReferencedApps(cfg))
		roots = mergeUnique(referenced, eagerRuntimeLinkApps(cfg.Apps))
	}
	return binmanager.AppDependencyClosure(cfg.Apps, roots)
}

// initInstallAppNames approximates the set of apps the init download phase
// installs (binaries under the required/optional gate plus smart-init runtime
// apps), for demand-driven OCI bundle seeding. Over-approximation is harmless:
// an extra name only pulls a layer init would download anyway.
// The selected apps' dependsOn closure is included too.
func initInstallAppNames(cfg *config.Config, includeAll bool) ([]string, error) {
	if includeAll {
		return binmanager.AppDependencyClosure(cfg.Apps, allAppNames(cfg.Apps))
	}
	names, err := smartInitInstallSet(cfg, false)
	if err != nil {
		return nil, err
	}
	for name, app := range cfg.Apps {
		if app.Required {
			names = append(names, name)
		}
	}
	return binmanager.AppDependencyClosure(cfg.Apps, names)
}

func initRuntimeNames(cfg *config.Config, includeAll bool) ([]string, error) {
	if includeAll {
		return runtimemanager.CollectRequiredRuntimes(cfg.Apps, cfg.Runtimes, true)
	}
	names, err := initInstallAppNames(cfg, false)
	if err != nil {
		return nil, err
	}
	return runtimemanager.CollectAppRuntimes(cfg.Apps, cfg.Runtimes, names)
}

// allAppNames returns all app names from the config (for --all mode).
func allAppNames(apps binmanager.MapOfApps) []string {
	result := make([]string, 0, len(apps))
	for name := range apps {
		result = append(result, name)
	}
	return result
}

// scanReferencedApps collects unique app names from all tool operations.
func scanReferencedApps(cfg *config.Config) []string {
	seen := make(map[string]bool)
	for _, tool := range cfg.Tools {
		for _, op := range tool.Operations {
			if op.App != "" {
				seen[op.App] = true
			}
		}
	}

	result := make([]string, 0, len(seen))
	for name := range seen {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

// filterAppsForSmartInit returns runtime-managed app names that are both
// referenced by tools and have Links defined.
func filterAppsForSmartInit(apps binmanager.MapOfApps, referencedApps []string) []string {
	refSet := make(map[string]bool, len(referencedApps))
	for _, name := range referencedApps {
		refSet[name] = true
	}

	var result []string
	for name, app := range apps {
		if !refSet[name] {
			continue
		}
		if len(app.Links) == 0 {
			continue
		}
		if app.Binary != nil || app.Shell != nil || app.Jvm != nil {
			continue
		}
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

// eagerRuntimeLinkApps returns runtime-managed package apps that declare Links
// and are NOT marked Lazy. These install at init even when no tool references
// them, because their links may be consumed by hooks or ManagedConfig that
// scanReferencedApps cannot see (e.g. commitlint's config, imported via a
// `.datamitsu/` symlink and run by the commit-msg hook). Lazy apps (e.g. slidev)
// are excluded — they install on first `datamitsu exec`.
func eagerRuntimeLinkApps(apps binmanager.MapOfApps) []string {
	var result []string
	for name, app := range apps {
		if len(app.Links) == 0 || app.Lazy {
			continue
		}
		if app.Binary != nil || app.Shell != nil || app.Jvm != nil {
			continue
		}
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

// mergeUnique merges two sorted string slices and returns a sorted, deduplicated result.
func mergeUnique(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	for _, s := range a {
		seen[s] = true
	}
	for _, s := range b {
		seen[s] = true
	}
	result := make([]string, 0, len(seen))
	for s := range seen {
		result = append(result, s)
	}
	sort.Strings(result)
	return result
}

// installSmartInitApps installs the given list of runtime-managed apps. Per-app
// download feedback is emitted by the runtime installers through the shared ui
// display, so nothing is printed here.
// The list includes dependencies of any kind and is not re-sorted, so prerequisites precede dependents.
func installSmartInitApps(ctx context.Context, getter commandInfoGetter, appsToInstall []string) error {
	for _, name := range appsToInstall {
		if _, err := getter.GetCommandInfoInstallOnly(ctx, name); err != nil {
			return fmt.Errorf("failed to install %s: %w", name, err)
		}
	}
	return nil
}

// bundleRootResolver adapts BinManager.GetBundleRoot to the InstallRootResolver interface.
type bundleRootResolver struct {
	bm *binmanager.BinManager
}

func (r *bundleRootResolver) GetInstallRoot(name string) (string, error) {
	return r.bm.GetBundleRoot(name)
}

func hasAnyLinks(apps binmanager.MapOfApps, bundles binmanager.MapOfBundles) bool {
	for _, app := range apps {
		if len(app.Links) > 0 {
			return true
		}
	}
	for _, bundle := range bundles {
		if bundle != nil && len(bundle.Links) > 0 {
			return true
		}
	}
	return false
}

func checkInitRepoRoot(cwdPath, rootPath string) error {
	resolvedCwd, errCwd := filepath.EvalSymlinks(cwdPath)
	resolvedRoot, errRoot := filepath.EvalSymlinks(rootPath)
	if errCwd != nil || errRoot != nil {
		resolvedCwd = filepath.Clean(cwdPath)
		resolvedRoot = filepath.Clean(rootPath)
	}
	if resolvedCwd != resolvedRoot {
		return fmt.Errorf("init must be run from repository root: currently in %s, repository root is %s", cwdPath, rootPath)
	}
	return nil
}

func isApplicableInitCommand(initCmd config.InitCommand, projectTypes []string) bool {
	// If no project types specified, applies to all
	if len(initCmd.ProjectTypes) == 0 {
		return true
	}

	// Check if any project type matches
	for _, cmdType := range initCmd.ProjectTypes {
		if slices.Contains(projectTypes, cmdType) {
			return true
		}
	}

	return false
}
