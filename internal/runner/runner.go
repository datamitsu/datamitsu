// Package runner plans and executes lint/format operations across discovered
// projects, tracking progress and emitting CI-friendly output.
package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/datamitsu/datamitsu/internal/binmanager"
	"github.com/datamitsu/datamitsu/internal/bundled"
	"github.com/datamitsu/datamitsu/internal/cache"
	"github.com/datamitsu/datamitsu/internal/cienv"
	clr "github.com/datamitsu/datamitsu/internal/color"
	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/diagnostic"
	"github.com/datamitsu/datamitsu/internal/env"
	"github.com/datamitsu/datamitsu/internal/exitcode"
	"github.com/datamitsu/datamitsu/internal/facts"
	"github.com/datamitsu/datamitsu/internal/gitenv"
	"github.com/datamitsu/datamitsu/internal/gitutil"
	"github.com/datamitsu/datamitsu/internal/ldflags"
	"github.com/datamitsu/datamitsu/internal/logger"
	"github.com/datamitsu/datamitsu/internal/managedconfig"
	"github.com/datamitsu/datamitsu/internal/ocibundle"
	"github.com/datamitsu/datamitsu/internal/parsermanager"
	"github.com/datamitsu/datamitsu/internal/report"
	"github.com/datamitsu/datamitsu/internal/report/render"
	"github.com/datamitsu/datamitsu/internal/report/render/patch"
	"github.com/datamitsu/datamitsu/internal/repository"
	"github.com/datamitsu/datamitsu/internal/runtimeconfig"
	"github.com/datamitsu/datamitsu/internal/runtimemanager"
	"github.com/datamitsu/datamitsu/internal/term"
	"github.com/datamitsu/datamitsu/internal/timing"
	"github.com/datamitsu/datamitsu/internal/tooling"
	"github.com/datamitsu/datamitsu/internal/trace"
	"github.com/datamitsu/datamitsu/internal/traverser"
	"github.com/datamitsu/datamitsu/internal/ui"
	"github.com/datamitsu/datamitsu/internal/uievent"

	"github.com/mattn/go-runewidth"
	"go.uber.org/zap"
)

var log = logger.Logger.With(zap.Namespace("runner"))

// toolExecutionGroup groups all executions of a single tool
type toolExecutionGroup struct {
	toolName       string
	scope          config.ToolScope // Tool scope (repository, per-project, per-file)
	totalRuns      int
	succeededRuns  int
	failedRuns     int
	totalTime      int64     // Sum of per-run durations (serial CPU time; shown only in detailed view)
	wallTime       int64     // Wall-clock span across this tool's runs: max(end) − min(start)
	minTime        int64     // Minimum execution time (-1 if not set)
	maxTime        int64     // Maximum execution time (-1 if not set)
	minDir         string    // Project directory with minimum time
	maxDir         string    // Project directory with maximum time
	wallStart      time.Time // Earliest run start across this tool's runs (zero if none timed)
	wallEnd        time.Time // Latest run end across this tool's runs
	firstSeenIndex int       // Order in which tool was first seen (for preserving execution order)
	executions     []executionInstance
}

// executionInstance represents a single execution of a tool
type executionInstance struct {
	result      tooling.ExecutionResult
	relativeDir string
}

// Progress tracking variables
var (
	progressMu  sync.Mutex
	currentTask *ui.Task // shared file-processing task for the active operation
)

// toolPlanner is the planning surface used by runSingleOperation (satisfied by *tooling.Planner).
type toolPlanner interface {
	Plan(ctx context.Context, operation config.OperationType, sel tooling.Selection, selectedTools []string) (*tooling.ExecutionPlan, error)
	SeedFiles(files []string)
	Invalidate()
	GetDetectedProjectTypes() []string
	GetTimings() *timing.Timings
}

// planExecutor is the execution surface used by runSingleOperation (satisfied by *tooling.Executor).
type planExecutor interface {
	SetResultCallback(cb tooling.ResultCallback)
	SetTaskStartCallback(cb tooling.TaskStartCallback)
	SetFileProgressCallback(cb tooling.FileProgressCallback)
	SetGate(gate tooling.Gate)
	SetEnvObserver(observe func(environ []string))
	SetStepCallback(cb tooling.StepCallback)
	AssignTaskIDs(plan *tooling.ExecutionPlan)
	Execute(ctx context.Context, plan *tooling.ExecutionPlan) ([]tooling.GroupExecutionResult, error)
	TaskDir(task tooling.Task) string
}

// toolEnsurer pre-installs every tool a plan needs before parallel execution
// (satisfied by *binmanager.BinManager). Installing up front closes the
// check-then-download race that surfaces under per-file parallelism.
type toolEnsurer interface {
	EnsureTools(ctx context.Context, names []string) error
	AppInstalled(appName string) bool
	PreparedStateReady(appName string) (bool, error)
}

// sharedContext holds state shared across multiple sequential operations
type sharedContext struct {
	cfg             *config.Config
	rootPath        string
	repoContext     repository.Context
	cwdPath         string
	selection       tooling.Selection
	opts            Options
	files           []string
	selectedTools   []string
	explainLevel    string
	planner         toolPlanner
	projectCache    *cache.Cache
	executor        planExecutor
	binMgr          toolEnsurer
	preparedTools   bool
	parserPrewarmed bool
	timings         *timing.Timings
	// parserMgr owns the WASM output-parser runtime (compile-once, instantiate
	// per parse). nil when no parsers are declared; Closed in shutdown to
	// release the shared runtime.
	parserMgr *parsermanager.Manager
	// parseProblems collects what the parsers could not parse, reported once
	// per run; nil when no parser is wired.
	parseProblems *parseProblems
	// ignoredFailOn collects the tools whose threshold was not the default but
	// whose output a module that predates the severity contract parsed, for
	// one warning per run; nil when no parser is wired.
	ignoredFailOn *toolSet
	// nameWidth is the widest configured tool name, computed once so every
	// operation's result block (fix, lint, …) aligns on the same columns.
	nameWidth int
	// failOnSkip makes the run exit non-zero when a tool was skipped because its
	// binary is unavailable for this host (intentional config skips never fail).
	failOnSkip bool
	// platformSkipped collects the names of tools skipped for an unsupported
	// platform across all operations (deduped), to drive failOnSkip after the run.
	platformSkipped map[string]struct{}
	// narrowed collects why the run did not answer completely: tools dropped for
	// narrowing, and tasks that covered only part of their unit.
	narrowed map[string]struct{}
	// failFast stops the run at the first failing tool; without it every group,
	// task, file and operation runs to the end.
	failFast bool
	// afterFailedFix marks the lint operation of a check that runs although its
	// fix failed, which only keep-going allows.
	afterFailedFix bool
	// summaries holds what each operation that ran reported, for check's
	// closing line and the run-level done event.
	summaries []opSummary
	// fileScoped records --file-scoped, which the report states.
	fileScoped bool
	// report records the run for its reports; nil when it writes none.
	report *report.Accumulator
	// secrets are the values reports and diagnostic events mask: the host's
	// and the configuration's up front, then each tool process's own.
	secrets *report.Secrets
	// annotator anchors each parsed process's findings for the report, in the
	// gate hook; nil when nothing reads them.
	annotator *report.Annotator
	// baselineMatcher marks the findings a baseline holds, in the gate hook
	// and for the core placement check; nil when no baseline was given.
	baselineMatcher *report.BaselineMatcher
	// placement and bundled findings are the core check results shown first
	// under their corresponding operations.
	placement            []diagnostic.Diagnostic
	bundledFixFindings   []diagnostic.Diagnostic
	bundledFixChanges    []gitutil.Change
	bundledLintFindings  []diagnostic.Diagnostic
	bundledLintErr       error
	completedBundledLint bool
	// startedAt stamps the report: SOURCE_DATE_EPOCH or the clock at the
	// start of the run.
	startedAt time.Time
	// ci is the CI the run runs under, and ciRuntime where it takes a step
	// summary and its event.
	ci        cienv.Info
	ciRuntime cienv.Runtime
	// annotations is whether the run prints workflow annotations, and what
	// it has printed of them.
	annotations annotationState
}

func initSharedContext(
	args []string,
	explainMode string,
	fileScoped bool,
	selectedToolsFlag string,
	failOnSkip bool,
	opts Options,
	loadConfigFunc func() (*config.Config, string, error),
) (*sharedContext, error) {
	ctx := context.Background()
	sc := &sharedContext{
		repoContext:          repository.Context{Root: "", Kind: "", GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""},
		cfg:                  nil,
		rootPath:             "",
		cwdPath:              "",
		selection:            tooling.Selection{Mode: 0, Dir: "", Paths: nil},
		files:                nil,
		selectedTools:        nil,
		explainLevel:         "",
		planner:              nil,
		projectCache:         nil,
		executor:             nil,
		binMgr:               nil,
		preparedTools:        false,
		parserPrewarmed:      false,
		parserMgr:            nil,
		parseProblems:        nil,
		ignoredFailOn:        nil,
		nameWidth:            0,
		afterFailedFix:       false,
		summaries:            nil,
		report:               nil,
		secrets:              nil,
		annotator:            nil,
		baselineMatcher:      nil,
		placement:            nil,
		bundledFixFindings:   nil,
		bundledFixChanges:    nil,
		bundledLintFindings:  nil,
		bundledLintErr:       nil,
		completedBundledLint: false,
		ci:                   cienv.Info{Vendor: "", IsCI: false, IsPR: false, SHA: "", Ref: "", BaseRef: "", PRNumber: ""},
		ciRuntime:            cienv.Runtime{EventName: "", Workspace: "", StepSummaryPath: "", EventPath: ""},
		annotations:          annotationState{mode: "", export: "", why: "", recorded: false, regionOpen: false, executed: false},

		timings:         timing.New(),
		opts:            opts,
		failOnSkip:      failOnSkip,
		platformSkipped: make(map[string]struct{}),
		narrowed:        make(map[string]struct{}),
		failFast:        resolveFailFast(opts.FailFast),
		fileScoped:      fileScoped,
		startedAt:       now(),
	}
	sc.ci, sc.ciRuntime = cienv.Current()

	// Parse selected tools flag
	if selectedToolsFlag != "" {
		parts := strings.Split(selectedToolsFlag, ",")
		seen := make(map[string]bool)
		for _, tool := range parts {
			tool = strings.TrimSpace(tool)
			if tool != "" && !seen[tool] {
				seen[tool] = true
				sc.selectedTools = append(sc.selectedTools, tool)
			}
		}
	}

	// Caller mistakes are refused before anything is loaded: they exit 2 whether
	// or not the directory is a repository and the configuration loads.
	if err := opts.validate(); err != nil {
		return nil, err
	}
	// Rejected before anything runs: --tools drops the skip entries of unselected
	// tools before they can be observed, so the assertion would be trivially true
	// over a debug subset. Failing after the run would waste it.
	if opts.RequireCoverage != "" && len(sc.selectedTools) > 0 {
		return nil, errRequireCoverageWithTools
	}
	if explainMode != "" {
		switch strings.ToLower(explainMode) {
		case "summary", "s":
			sc.explainLevel = "summary"
		case "detailed", "detail", "d":
			sc.explainLevel = "detailed"
		case "json", "j":
			sc.explainLevel = "json"
		default:
			return nil, exitcode.UsageErrorf("invalid --explain value: %s (must be summary, detailed, or json)", explainMode)
		}
		if len(opts.Reports) > 0 {
			return nil, errReportWithExplain
		}
	}
	stdoutDocument := sc.explainLevel == "json" || slices.ContainsFunc(opts.Reports, render.Spec.Stdout)
	sc.annotations = resolveAnnotations(opts.Annotations, sc.ci.Vendor, ui.Quiet(), stdoutDocument)
	toolText = neutralizerOf(sc.annotations.mode, sc.ci.Vendor)
	if commandPrefixes(sc.annotations.mode, sc.ci.Vendor) != nil {
		logger.SetConsoleFilter(toolText)
	}

	// Get cwd
	var err error
	sc.cwdPath, err = os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("failed to get cwd: %w", err)
	}

	sc.cwdPath, err = filepath.EvalSymlinks(sc.cwdPath)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve cwd: %w", err)
	}

	rootSpan := trace.Start(trace.CatCLI, "runner.repoRoot")
	repoContext, err := facts.GetRepoContextAt(ctx, sc.cwdPath)
	rootSpan.EndWith(trace.A("root", repoContext.Root), trace.A("kind", repoContext.Kind))
	if err != nil {
		if errors.Is(err, repository.ErrGitRootResolution) {
			return nil, fmt.Errorf("failed to get git root: %w", err)
		}
		return nil, fmt.Errorf("failed to determine repository root: %w", err)
	}
	if repoContext.Root == "" {
		return nil, errors.New("failed to get git root or repository root: no repository found")
	}
	sc.repoContext = repoContext
	sc.rootPath = repoContext.Root
	if err := refuseNarrowedReports(opts, tooling.NewSelection(sc.rootPath, sc.cwdPath, args, fileScoped), fileScoped, sc.selectedTools); err != nil {
		return nil, err
	}

	// Load configuration
	func() {
		defer sc.timings.Start("Load configuration")()
		defer trace.Start(trace.CatConfig, "runner.loadConfig").End()
		sc.cfg, _, err = loadConfigFunc()
	}()
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}

	// Determine files to process
	sc.files = args
	if fileScoped {
		stagedFiles, err := getStagedFiles(ctx, sc.rootPath)
		if err != nil {
			return nil, fmt.Errorf("failed to get staged files: %w", err)
		}
		sc.files = stagedFiles
	}

	// Normalize all file paths to absolute paths to prevent filepath.Rel errors in cache.
	sc.files = normalizeFilePaths(sc.files, sc.cwdPath)

	sc.selection = tooling.NewSelection(sc.rootPath, sc.cwdPath, sc.files, fileScoped)

	log.Debug("selection",
		zap.String("mode", sc.selection.String()),
		zap.Strings("files", sc.files))

	// Create planner
	planner := tooling.NewPlanner(sc.rootPath, sc.cwdPath, nil, sc.cfg.Tools, sc.cfg.ProjectTypes, sc.cfg.IgnoreRules)
	planner.SetWidenPolicy(sc.cfg.Execution, config.WidenTo(sc.opts.WidenTo))
	sc.planner = planner

	// Create cache
	cacheDir := env.GetCachePath()
	cacheSpan := trace.Start(trace.CatCache, "createCache")
	projectCache, err := createCache(cacheDir, sc.rootPath, *sc.cfg, sc.selectedTools)
	cacheSpan.End()
	if err != nil {
		log.Warn("failed to create cache, continuing without caching", zap.Error(err))
	}
	sc.projectCache = projectCache

	// Create executor
	rm := runtimemanager.New(sc.cfg.Runtimes)
	binMgr := binmanager.New(sc.cfg.Apps, sc.cfg.Bundles, rm)
	binMgr.SetToolCacheRoot(sc.rootPath)
	sc.binMgr = binMgr
	// Let the planner mark tools whose binary is unavailable for this host as
	// skipped (reported, not fatal) rather than letting EnsureTools hard-fail —
	// and so they appear in --explain, which never reaches the install step.
	planner.SetPlatformChecker(binMgr)
	executor := tooling.NewExecutor(sc.rootPath, false, sc.failFast, binMgr, sc.projectCache)
	executor.SetParserModules(sc.cfg.Parsers)
	// Output is always parsed: by a declared parser, and otherwise by the
	// fallback built into the binary. --no-parse only changes what a failure
	// frame shows: what the run records must not depend on it.
	sc.parserMgr = parsermanager.New(sc.cfg.Parsers)
	sc.parseProblems = newParseProblems()
	executor.SetParser(newDiagnosticParser(sc.parserMgr, sc.parseProblems))
	executor.SetCapturePatches(slices.ContainsFunc(opts.Reports, func(s render.Spec) bool { return s.Format == patch.Name }))
	sc.executor = executor
	sc.ignoredFailOn = &toolSet{
		mu:    sync.Mutex{},
		tools: nil,
	}
	sc.startReport()
	sc.executor.SetGate(sc.gate())

	// All configured tools are known here, so the result column width is fixed
	// once and shared across every operation (so fix and lint blocks align).
	for name := range sc.cfg.Tools {
		if n := utf8.RuneCountInString(name); n > sc.nameWidth {
			sc.nameWidth = n
		}
	}

	return sc, nil
}

func resolveFailFast(flag *bool) bool {
	if flag != nil {
		return *flag
	}
	eff, err := runtimeconfig.Get()
	if err != nil {
		eff = runtimeconfig.Compute()
	}
	return eff.FailFast
}

func (sc *sharedContext) shutdown() {
	if sc.projectCache != nil {
		sc.projectCache.Shutdown()
	}
	if sc.parserMgr != nil {
		// Release the shared WASM runtime and its compiled modules. Use a fresh
		// context: shutdown may run after the operation's ctx is cancelled.
		_ = sc.parserMgr.Close(context.Background())
	}
}

// plannedParserModules returns the distinct WASM parser modules the tools in
// plan may be parsed with, for prewarming their one-time compilation before
// execution: those their outputParser names, and the embedded fallback any
// output may reach.
func plannedParserModules(plan *tooling.ExecutionPlan) []string {
	seen := make(map[string]bool)
	var mods []string
	for _, group := range plan.Groups {
		if len(group.Tasks) > 0 && !seen[parsermanager.EmbeddedModule] {
			seen[parsermanager.EmbeddedModule] = true
			mods = append(mods, parsermanager.EmbeddedModule)
		}
		for _, task := range group.Tasks {
			op := task.Tool.OutputParser
			if op == nil || op.Module == "" || seen[op.Module] {
				continue
			}
			seen[op.Module] = true
			mods = append(mods, op.Module)
		}
	}
	return mods
}

func (sc *sharedContext) prewarmParserModules(ctx context.Context, plans []*tooling.ExecutionPlan) error {
	if sc.parserMgr == nil || sc.parserPrewarmed {
		return nil
	}
	seen := make(map[string]bool)
	var modules []string
	for _, plan := range plans {
		for _, module := range plannedParserModules(plan) {
			if !seen[module] {
				seen[module] = true
				modules = append(modules, module)
			}
		}
	}
	if len(modules) == 0 {
		return nil
	}
	stop := ui.Current().SlowStatus("Preparing output parsers (loading or compiling WASM)")
	err := sc.parserMgr.Prewarm(ctx, modules)
	stop()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("preparing parsers: %w", ctx.Err())
		}
		log.Debug("parser prewarm failed; compiling lazily", zap.Error(err))
	}
	sc.parserPrewarmed = true
	return nil
}

// prepareTools provisions every app needed by the supplied plans before an
// operation frame opens. runSingleOperation retains its fallback for direct
// callers that do not pass through runOperations.
func (sc *sharedContext) prepareTools(ctx context.Context, plans []*tooling.ExecutionPlan) (retErr error) {
	if sc.binMgr == nil || sc.preparedTools || sc.explainLevel != "" {
		return nil
	}
	var roots []string
	for _, plan := range plans {
		if plan != nil {
			roots = append(roots, plan.GetAppNames()...)
		}
	}
	slices.Sort(roots)
	roots = slices.Compact(roots)
	if len(roots) == 0 {
		return nil
	}
	names := roots
	if sc.cfg != nil {
		var err error
		names, err = binmanager.AppDependencyClosure(sc.cfg.Apps, roots)
		if err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("preparing tools: %w", err)
	}
	cold := false
	for _, name := range names {
		if !sc.binMgr.AppInstalled(name) {
			cold = true
			break
		}
		ready, err := sc.binMgr.PreparedStateReady(name)
		if err != nil {
			return err
		}
		if !ready {
			cold = true
			break
		}
	}
	if cold {
		phaseID := uievent.NextOpID("phase")
		started := time.Now()
		ui.Emit(uievent.Event{
			TS:              0,
			ThrottleID:      "",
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
			Msg:             "",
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
			Type:            uievent.TypePhase, OpID: phaseID, Status: uievent.StatusStart, Op: "prepare",
		})
		defer func() {
			status := uievent.StatusDone
			if retErr != nil {
				status = uievent.StatusFail
			}
			ui.Emit(uievent.Event{
				TS:              0,
				ThrottleID:      "",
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
				Msg:             "",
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
				Type:            uievent.TypeDone, OpID: phaseID, Status: status, Op: "prepare",
			})
		}()
		display := ui.New(term.DetectMode())
		restore := ui.Activate(display)
		defer func() {
			display.Close()
			if retErr != nil {
				display.PhaseClose("preparation failed", clr.Red("preparation failed"))
			} else {
				unit := "apps"
				if len(names) == 1 {
					unit = "app"
				}
				summary := fmt.Sprintf("%d %s ready · %s", len(names), unit, ui.FormatDurationShort(time.Since(started).Milliseconds()))
				display.PhaseClose(summary, clr.Green(summary))
			}
			restore()
		}()
		if !ui.Muted() && !ui.Quiet() {
			display.PhaseOpen("prepare tools")
		}
	}
	stop := ui.Current().SlowStatus("Checking OCI bundle for tool preparation")
	_, err := ocibundle.AutoSeed(ctx, sc.cfg, roots, nil)
	stop()
	if err != nil {
		return fmt.Errorf("failed to seed store from oci bundle: %w", err)
	}
	stop = ui.Current().SlowStatus("Preparing tools (may be waiting for store access)")
	err = sc.binMgr.EnsureTools(ctx, roots)
	stop()
	if err != nil {
		return fmt.Errorf("failed to pre-install tools: %w", err)
	}
	sc.preparedTools = true
	return nil
}

func (sc *sharedContext) prepareOperation(ctx context.Context, plan *tooling.ExecutionPlan) error {
	if refs := plan.ManagedConfigRefs(); len(refs) > 0 && sc.cfg != nil {
		if err := managedconfig.CheckConfigFiles(sc.rootPath, sc.cfg.ManagedConfigs, refs); err != nil {
			return err
		}
	}
	plans := []*tooling.ExecutionPlan{plan}
	if err := sc.prepareTools(ctx, plans); err != nil {
		return err
	}
	return sc.prewarmParserModules(ctx, plans)
}

// runSingleOperation executes one operation (fix, lint, etc.) using a pre-initialized shared context
func runSingleOperation(ctx context.Context, sc *sharedContext, operation config.OperationType) (retErr error) {
	defer trace.Start(trace.CatCLI, "runSingleOperation").EndWith(trace.A("operation", string(operation)))

	var cacheBefore cache.Stats
	if sc.projectCache != nil {
		cacheBefore = sc.projectCache.GetStats()
	}

	// Create execution plan
	plan := &tooling.ExecutionPlan{
		ConfigName: "",
		FailOn:     "",
		Groups:     nil,
		Skipped:    nil,
	}
	var planErr error
	if operation != config.OpLint || sc.bundledLintErr == nil {
		var err error
		plan, err = sc.planner.Plan(ctx, operation, sc.selection, sc.selectedTools)
		if err != nil {
			planErr = fmt.Errorf("failed to create execution plan: %w", err)
			if sc.explainLevel != "" || operation != config.OpLint || len(sc.bundledLintFindings)+len(sc.placement) == 0 {
				return planErr
			}
			plan = &tooling.ExecutionPlan{
				ConfigName: "",
				FailOn:     "",
				Groups:     nil,
				Skipped:    nil,
			}
		}
	}

	// Get detected project types from planner cache
	if plan != nil {
		plan.ConfigName = sc.cfg.DisplayName()
		plan.FailOn = config.Severity(sc.opts.FailOn)
	}
	projectTypes := sc.planner.GetDetectedProjectTypes()

	// Explain mode (json/summary/detailed): print the formatted plan, which now
	// lists skipped tools too, and stop.
	if sc.explainLevel != "" {
		// Coverage is decided entirely at plan time, so --require-coverage can be
		// asserted without running or downloading anything — a cheap CI gate.
		// --fail-on-skip deliberately stays inert here: it is about a host lacking
		// a binary, which only matters if something was going to run.
		sc.recordNarrowingSkips(plan.Skipped)
		sc.recordCoverage(plan)

		output := formatExecutionPlan(plan, sc.rootPath, sc.cwdPath, operation, sc.explainLevel)
		if guard := CommandGuard(sc.annotations.mode, sc.ci.Vendor); guard != nil && sc.explainLevel == "json" {
			output = string(guard("json", []byte(output)))
		} else {
			output = toolText(output)
		}
		fmt.Println(output)
		return nil
	}

	// Named now, not by Execute: a setup failure below still leaves every
	// planned task with the identity a report and an event refer to it by.
	sc.executor.AssignTaskIDs(plan)
	opRecord := sc.beginReportOperation(operation, plan)
	if operation == config.OpFix && len(plan.Groups) > 0 {
		opRecord.ChangesNotObserved(report.ChangesNotExecuted, "")
	}
	coreFindings := make([]diagnostic.Diagnostic, 0, len(sc.placement)+len(sc.bundledFixFindings)+len(sc.bundledLintFindings))
	switch operation {
	case config.OpFix:
		coreFindings = append(coreFindings, sc.bundledFixFindings...)
	case config.OpLint:
		coreFindings = append(coreFindings, sc.bundledLintFindings...)
		coreFindings = append(coreFindings, sc.placement...)
	}
	coreHere := len(coreFindings) > 0
	cleanCore := !coreHere && operation == config.OpLint && sc.completedBundledLint &&
		sc.selection.Mode == tooling.SelectionAll && !sc.fileScoped
	coreFailed := false
	var coreEvents []report.ToolFinding
	if coreHere {
		coreEvents = opRecord.AddCoreFindings(placementTool, coreFindings, operation == config.OpLint && (sc.bundledLintErr != nil || planErr != nil))
		if operation == config.OpFix {
			opRecord.ClassifyCoreChanges(sc.bundledFixChanges)
		}
		for _, finding := range coreFindings {
			coreFailed = coreFailed || finding.Gates
		}
	}
	if cleanCore {
		// The built-in check finished independently of external tool setup.
		opRecord.AddCoreFindings(placementTool, nil)
	}
	opDuration := int64(0)
	defer func() { opRecord.End(retErr == nil, opDuration) }()

	// Nothing to run (no project types, or no applicable tasks). Still surface
	// any explicit skips — recording unsupported-platform ones for --fail-on-skip
	// — instead of leaving them invisible.
	setupErr := planErr
	if operation == config.OpLint {
		setupErr = errors.Join(setupErr, sc.bundledLintErr)
	}
	if setupErr == nil && len(projectTypes) > 0 && len(plan.Groups) > 0 {
		setupErr = sc.prepareOperation(ctx, plan)
	}
	interrupted := interruption(ctx) != nil
	if interrupted && setupErr == nil {
		setupErr = interruption(ctx)
	}
	if len(projectTypes) == 0 || len(plan.Groups) == 0 || setupErr != nil {
		sc.recordSkips(plan.Skipped)
		sc.recordCoverage(plan)
		if coreHere || interrupted {
			sc.reportEarlyOperation(operation, plan, opRecord, coreFindings, coreEvents, coreHere || cleanCore, coreFailed, interrupted, setupErr != nil)
			if coreFailed {
				return errors.Join(coreFindingFailure(coreFindings), setupErr)
			}
			return setupErr
		}
		if setupErr != nil {
			if !cleanCore {
				opRecord.EndUnstarted()
			}
			sc.recordOp(opSummary{
				runs:       0,
				failed:     0,
				cancelled:  0,
				partial:    0,
				durationMs: 0,
				op:         operation, tools: boolCount(cleanCore), skipped: len(plan.Skipped), incomplete: true, unstarted: !cleanCore,
			})
			return setupErr
		}
		var runOpID string
		if coreHere {
			runOpID = uievent.NextOpID("run")
			ui.Emit(uievent.Event{
				TS:              0,
				ThrottleID:      "",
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
				Msg:             "",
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
				Type:            uievent.TypePhase, OpID: runOpID, Status: uievent.StatusStart, Op: string(operation),
			})
			sc.emitDiagnostics(runOpID, coreEvents)
		}
		summary := opSummary{
			tools:      0,
			runs:       0,
			failed:     0,
			cancelled:  0,
			partial:    0,
			incomplete: false,
			unstarted:  false,
			durationMs: 0,
			op:         operation, skipped: len(plan.Skipped),
		}
		if coreHere {
			summary.tools = 1
			if coreFailed {
				summary.failed = 1
			}
		}
		sc.recordOp(summary)
		if sc.agentOutput() {
			sc.printAgentOperation(agentOperation{
				cause: "",
				op:    operation, record: opRecord, summary: summary, note: sc.footerNote(operation),
			})
		}
		if len(plan.Skipped) > 0 {
			renderSkipOnlyBlock(string(operation), sc.targetLine(), plan.Skipped, sc.nameWidth, sc.footerNote(operation))
		} else if !ui.Muted() {
			msg := "ℹ️  No applicable tools found"
			if len(projectTypes) == 0 {
				msg = "⚠️  No project types detected"
			}
			if note := sc.footerNote(operation); note != "" {
				msg += " · " + note
			}
			fmt.Println(msg)
		}
		if coreHere {
			totalTools, failed := 1, 0
			status := doneStatus(!coreFailed)
			if coreFailed {
				failed = 1
			}
			ui.Emit(uievent.Event{
				TS:              0,
				ThrottleID:      "",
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
				Msg:             "",
				Level:           "",
				Runs:            0,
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
				Type:            uievent.TypeDone, OpID: runOpID, Status: status, Op: string(operation), Tools: totalTools, Failed: failed,
			})
		}
		if coreHere {
			printCoreFindings(coreFindings, sc.nameWidth, sc.cwdPath)
			if coreFailed {
				return coreFindingFailure(coreFindings)
			}
		}
		return nil
	}

	// Correlation id for every typed event of THIS operation (phase start/done,
	// and the parent of each tool_run/chunk op id). Generated once here, captured
	// by the executor callbacks below.
	runOpID := uievent.NextOpID("run")
	ui.Emit(uievent.Event{
		TS:              0,
		ThrottleID:      "",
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
		Msg:             "",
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

		Type:   uievent.TypePhase,
		OpID:   runOpID,
		Status: uievent.StatusStart,
		Op:     string(operation),
	})
	sc.emitDiagnostics(runOpID, coreEvents)

	mode := term.DetectMode()
	if !ui.Muted() {
		fmt.Println()
	}
	printResultsHeader := func() {
		if !ui.Muted() {
			fmt.Println(phaseTop(string(operation)))
			if line := sc.targetLine(); line != "" {
				fmt.Println(line)
			}
		}
	}
	if mode != term.Interactive {
		printResultsHeader()
	}

	results, stopped, peakActive, execErr := sc.executeWithProgress(ctx, operation, plan, opRecord, runOpID, mode)
	if mode == term.Interactive {
		printResultsHeader()
	}

	cause := stopFailFast
	if interruption(ctx) != nil {
		cause = stopInterrupted
	}
	for _, task := range unreachedTasks(plan, results, sc.executor.TaskDir, cause) {
		stopped = append(stopped, task)
		emitStopped(runOpID, task)
		opRecord.Stopped(task.cancel())
	}
	sc.emitDiagnostics(runOpID, opRecord.Flush())
	// An interruption can stop a run between two groups that passed, with no
	// failed result to show for it; the tasks it stopped still fail the
	// operation.
	incomplete := len(stopped) > 0

	// The cache is shared across check phases; the footer describes only this one.
	cacheHits, cacheMisses := 0, 0
	if sc.projectCache != nil {
		stats := sc.projectCache.GetStats()
		cacheHits, cacheMisses = int(stats.Hits-cacheBefore.Hits), int(stats.Misses-cacheBefore.Misses)
	}

	// Calculate total wall-clock time and failure state. A core placement
	// finding that reaches the threshold fails the lint operation like a
	// gating tool finding does — the lint operation owns these findings, a
	// fix-only operation never does.
	hasFailures := execErr != nil || incomplete || coreFailed
	var totalWallClockTime int64
	for _, groupResult := range results {
		totalWallClockTime += groupResult.WallClockDuration
		if !groupResult.Success {
			hasFailures = true
		}
	}

	// Close the operation block: per-tool body lines, skipped-tool lines, then the
	// summary footer (the footer doubles as the "complete" marker, so no separate
	// line is printed). The print helpers self-suppress in JSON-L mode.
	toolGroups := groupResultsByTool(results)
	coreTools, coreFailures := 0, 0
	if coreHere {
		coreTools = 1
		if coreFailed {
			coreFailures = 1
		}
	}
	if coreHere || len(toolGroups) > 0 {
		sc.openCommandRegion()
	}
	if len(toolGroups) > 0 || len(plan.Skipped) > 0 || len(stopped) > 0 || coreHere {
		printStoppedTasks(stopped, sc.nameWidth)
		printUnrunFiles(results, sc.rootPath, sc.nameWidth, cause)
		printSkippedTools(plan.Skipped, sc.nameWidth)
		if coreHere && !coreFailed {
			printCoreFindings(coreFindings, sc.nameWidth, sc.cwdPath)
		}
		var beforeFailures func()
		if coreFailed {
			beforeFailures = func() { printCoreFindings(coreFindings, sc.nameWidth, sc.cwdPath) }
		}
		printGroupedResults(toolGroups, sc.nameWidth, env.IsTimingsEnabled(), beforeFailures)
		note := sc.footerNote(operation)
		if mode == term.Interactive && peakActive > 1 {
			if note != "" {
				note += " · "
			}
			note += fmt.Sprintf("peak %d active tasks", peakActive)
		}
		printOperationFooter(toolGroups, totalWallClockTime, cacheHits, cacheMisses, len(plan.Skipped), len(stopped), note, coreTools, coreFailures)
	}

	// Typed completion event for this operation (the JSON-L twin of the footer).
	totalRuns := 0
	failedTools := 0
	for _, group := range toolGroups {
		totalRuns += group.totalRuns
		if group.failedRuns > 0 {
			failedTools++
		}
	}
	totalTools := len(toolGroups) + coreTools
	failedTools += coreFailures
	ui.Emit(uievent.Event{
		TS:              0,
		ThrottleID:      "",
		Tool:            "",
		Dir:             "",
		Name:            "",
		BytesDone:       0,
		BytesTotal:      0,
		Percent:         0,
		Index:           0,
		Total:           0,
		Success:         nil,
		Msg:             "",
		Level:           "",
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

		Type:       uievent.TypeDone,
		OpID:       runOpID,
		Status:     doneStatus(!hasFailures),
		Op:         string(operation),
		Tools:      totalTools,
		Runs:       totalRuns,
		Failed:     failedTools,
		Skipped:    len(plan.Skipped),
		Cancelled:  nonZero(len(stopped)),
		DurationMs: totalWallClockTime,
	})
	opDuration = totalWallClockTime
	summary := opSummary{
		incomplete: false,
		unstarted:  false,

		op:         operation,
		tools:      totalTools,
		runs:       totalRuns,
		failed:     failedTools,
		skipped:    len(plan.Skipped),
		cancelled:  len(stopped),
		partial:    partialTasks(results),
		durationMs: totalWallClockTime,
	}
	sc.recordOp(summary)
	if sc.agentOutput() {
		sc.printAgentOperation(agentOperation{
			op: operation, record: opRecord, cause: cause, summary: summary, note: sc.footerNote(operation),
		})
	}

	sc.recordSkips(plan.Skipped)
	sc.recordCoverage(plan)

	if hasFailures {
		return errors.New("operation failed")
	}

	return nil
}

func (sc *sharedContext) executeWithProgress(ctx context.Context, operation config.OperationType, plan *tooling.ExecutionPlan, opRecord *report.OperationRecord, runOpID string, mode term.Mode) ([]tooling.GroupExecutionResult, []stoppedTask, int, error) {
	// Calculate total file processing count for progress bar
	totalFileProcessing := 0
	for _, group := range plan.Groups {
		for _, task := range group.Tasks {
			if config.RunsPerFile(task.OpConfig, len(task.Files)) {
				// One process per file: count each file
				totalFileProcessing += len(task.Files)
			} else {
				// One process for the whole task: count as 1 unit
				totalFileProcessing++
			}
		}
	}

	// Track progress
	progressTracker := make(map[string]*toolExecutionGroup)
	type activeTask struct{ dir, name, target string }
	activeTasks := make(map[string]activeTask)

	// Initialize tracker with all expected tools
	toolOrder := 0
	for _, group := range plan.Groups {
		for _, task := range group.Tasks {
			if _, exists := progressTracker[task.ToolName]; !exists {
				progressTracker[task.ToolName] = &toolExecutionGroup{
					scope:         "",
					totalRuns:     0,
					succeededRuns: 0,
					failedRuns:    0,
					totalTime:     0,
					wallTime:      0,
					minDir:        "",
					maxDir:        "",
					wallStart:     time.Time{},
					wallEnd:       time.Time{},

					toolName:       task.ToolName,
					executions:     []executionInstance{},
					firstSeenIndex: toolOrder,
					minTime:        -1, // -1 means not set yet
					maxTime:        -1,
				}
				toolOrder++
			}
		}
	}

	// Interactive runs redraw one activity frame; CI and pipes keep append-only progress.
	disp := ui.New(mode)
	restore := ui.Activate(disp)

	// Ensure cleanup on exit. Completing the task and closing the display (which
	// flushes and tears down the shared bar container) BEFORE any summaries are
	// printed keeps result output free of progress artifacts.
	progressFinalized := false
	stopActivityWatch := func() {}
	finalizeProgress := func() {
		if progressFinalized {
			return
		}
		progressFinalized = true
		stopActivityWatch()

		progressMu.Lock()
		t := currentTask
		currentTask = nil
		progressMu.Unlock()
		if t != nil {
			t.Complete()
		}
		disp.Close()
		restore()
	}
	defer finalizeProgress()

	// ensureTask lazily starts append-only progress. Caller must hold progressMu.
	ensureTask := func() *ui.Task {
		if currentTask == nil && totalFileProcessing > 0 {
			currentTask = disp.Task("Starting…", int64(totalFileProcessing))
		}
		return currentTask
	}

	peakActive := 0
	fileTargets := make(map[string]string)
	nameWidth := 0
	if mode == term.Interactive {
		for _, group := range plan.Groups {
			for _, task := range group.Tasks {
				nameWidth = max(nameWidth, runewidth.StringWidth(toolText(task.ToolName)))
				if task.OpConfig.Scope == config.ToolScopePerFile && len(task.Files) == 1 {
					fileTargets[task.ID] = filepath.Base(task.Files[0])
				}
			}
		}
	}
	var activeLabels []ui.ActiveTool
	var sortedTasks []activeTask
	completedFiles, shownFiles := 0, 0
	activityStarted := time.Now()
	var shownElapsed time.Duration
	rowsDirty := false
	renderActive := func() {
		shownFiles = completedFiles
		shownElapsed = time.Since(activityStarted).Truncate(time.Second)
		disp.ShowExecutionActivity(string(operation), completedFiles, totalFileProcessing, len(activeTasks), nameWidth, shownElapsed, activeLabels)
	}
	showActive := func() {
		rowsDirty = false
		sortedTasks = sortedTasks[:0]
		for _, task := range activeTasks {
			sortedTasks = append(sortedTasks, task)
		}
		sort.Slice(sortedTasks, func(i, j int) bool {
			a, b := sortedTasks[i], sortedTasks[j]
			if a.name != b.name {
				return progressTracker[a.name].firstSeenIndex < progressTracker[b.name].firstSeenIndex
			}
			return a.target < b.target
		})
		activeLabels = activeLabels[:0]
		for i := 0; i < len(sortedTasks); {
			j := i + 1
			for j < len(sortedTasks) && sortedTasks[j].name == sortedTasks[i].name {
				j++
			}
			var row strings.Builder
			count := j - i
			if count > 1 {
				for k, task := range sortedTasks[i:min(i+2, j)] {
					if k > 0 {
						row.WriteString(", ")
					}
					if task.target == "" {
						row.WriteString("root")
					} else {
						row.WriteString(task.target)
					}
				}
				if hidden := count - 2; hidden > 0 {
					fmt.Fprintf(&row, " +%d", hidden)
				}
			}
			activeLabels = append(activeLabels, ui.ActiveTool{
				Name: toolText(sortedTasks[i].name), Count: count, Detail: toolText(row.String()),
			})
			i = j
		}
		renderActive()
	}

	if mode == term.Interactive && !ui.Quiet() && !ui.Muted() {
		stop, stopped := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(stopped)
			ticker := time.NewTicker(120 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stop:
					return
				case <-ticker.C:
					progressMu.Lock()
					switch {
					case rowsDirty:
						showActive()
					case len(activeTasks) > 0 && (completedFiles != shownFiles ||
						time.Since(activityStarted).Truncate(time.Second) != shownElapsed || disp.ExecutionActivityResized()):
						renderActive()
					}
					progressMu.Unlock()
				}
			}
		}()
		stopActivityWatch = func() {
			close(stop)
			<-stopped
		}
	}

	// Set up task start callback
	sc.executor.SetTaskStartCallback(func(taskID, toolName, relativeDir string) {
		ui.Emit(uievent.Event{
			TS:              0,
			ThrottleID:      "",
			Op:              "",
			Name:            "",
			BytesDone:       0,
			BytesTotal:      0,
			Percent:         0,
			Index:           0,
			Total:           0,
			Success:         nil,
			DurationMs:      0,
			Msg:             "",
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

			Type:   uievent.TypeToolRun,
			OpID:   toolOpID(runOpID, taskID),
			Status: uievent.StatusStart,
			Tool:   toolName,
			Dir:    relativeDir,
		})

		progressMu.Lock()
		if mode == term.Interactive {
			target := relativeDir
			if file := fileTargets[taskID]; file != "" {
				target = filepath.Join(relativeDir, file)
			}
			activeTasks[taskID] = activeTask{dir: relativeDir, name: toolName, target: target}
			peakActive = max(peakActive, len(activeTasks))
			if len(activeTasks) == 1 {
				showActive()
			} else {
				rowsDirty = true
			}
		} else {
			activeTasks[taskID] = activeTask{name: "", dir: relativeDir, target: ""}
			ensureTask().SetLabel(toolText(formatToolWithDir(toolName, relativeDir)))
		}
		progressMu.Unlock()
	})

	// Set up file progress callback
	sc.executor.SetFileProgressCallback(func(taskID, toolName string, fileIndex, totalFiles int, success bool) {
		status := "✓"
		if !success {
			status = "✗"
		}

		progressMu.Lock()
		var t *ui.Task
		if mode == term.Interactive {
			completedFiles++
		} else {
			t = ensureTask()
		}
		dir := activeTasks[taskID].dir
		progressMu.Unlock()

		ui.Emit(uievent.Event{
			TS:              0,
			ThrottleID:      "",
			Op:              "",
			Name:            "",
			BytesDone:       0,
			BytesTotal:      0,
			Percent:         0,
			DurationMs:      0,
			Msg:             "",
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

			Type:    uievent.TypeChunk,
			OpID:    toolOpID(runOpID, taskID),
			Status:  chunkStatus(fileIndex, totalFiles),
			Tool:    toolName,
			Dir:     dir,
			Index:   fileIndex,
			Total:   totalFiles,
			Success: new(success),
		})

		if mode != term.Interactive {
			label := status + " " + toolName
			if dir != "" {
				label += " (" + dir + ")"
			}
			t.SetLabel(toolText(fmt.Sprintf("%s [%d/%d]", label, fileIndex, totalFiles)))
		}
		t.Increment()
	})

	// Tasks the run stopped before they finished: cancelled after they started,
	// never started, or never reached at all.
	var stopped []stoppedTask

	// Set up progress tracking callback
	sc.executor.SetResultCallback(func(result tooling.ExecutionResult) {
		// A cancelled task is not a failure: it ends its chain with a skip event
		// and is listed apart from the results, never as a failed run.
		finished := opRecord.AddTask(result)
		if result.IsCancelled() {
			task := stoppedFromResult(result)
			stopped = append(stopped, task)
			emitStopped(runOpID, task)
			opRecord.Stopped(task.cancel())
		} else {
			opID := toolOpID(runOpID, result.TaskID)
			var levels levelCounts
			for _, d := range result.Diagnostics {
				levels.add(d.Severity)
			}
			ui.Emit(uievent.Event{
				TS:          0,
				ThrottleID:  "",
				Op:          "",
				Name:        "",
				BytesDone:   0,
				BytesTotal:  0,
				Percent:     0,
				Index:       0,
				Total:       0,
				Msg:         "",
				Level:       "",
				Tools:       0,
				Runs:        0,
				Failed:      0,
				Skipped:     0,
				Cancelled:   nil,
				Complete:    nil,
				Format:      "",
				Path:        "",
				File:        "",
				Row:         0,
				Col:         0,
				EndRow:      0,
				EndCol:      0,
				Severity:    "",
				Code:        "",
				Source:      "",
				Fingerprint: "",
				Provenance:  "",
				Reported:    nil,
				Gates:       nil,
				Baselined:   false,
				Schema:      "",
				Events:      "",
				Annotations: "",

				Type:            uievent.TypeToolRun,
				OpID:            opID,
				Status:          doneStatus(result.Success),
				Tool:            result.ToolName,
				Dir:             result.RelativeDir,
				Success:         new(result.Success),
				DurationMs:      result.Duration,
				FindingsError:   new(levels[0]),
				FindingsWarning: new(levels[1]),
				FindingsInfo:    new(levels[2]),
				FindingsHint:    new(levels[3]),
				Cached:          new(result.Cached),
			})
			if !result.Success {
				ui.Emit(uievent.Event{
					TS:              0,
					Status:          "",
					ThrottleID:      "",
					Op:              "",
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

					Type: uievent.TypeError,
					OpID: opID,
					Tool: result.ToolName,
					Dir:  result.RelativeDir,
					Msg:  resultErrorMessage(result),
				})
			}
		}

		if group, exists := progressTracker[result.ToolName]; exists {
			group.totalRuns++
			if result.Success {
				group.succeededRuns++
			} else {
				group.failedRuns++
			}

			progressMu.Lock()
			_, wasActive := activeTasks[result.TaskID]
			delete(activeTasks, result.TaskID)
			if mode == term.Interactive && wasActive {
				showActive()
			}
			progressMu.Unlock()
		}
		sc.emitDiagnostics(runOpID, finished)
	})

	sc.executor.SetStepCallback(sc.stepCallback(ctx, operation, opRecord))
	execSpan := trace.Start(trace.CatExec, "executePlan")
	results, execErr := sc.executor.Execute(ctx, plan)
	execSpan.EndWith(trace.A("groups", len(plan.Groups)))
	// Finalize progress before printing any summaries/errors to avoid interleaved output.
	finalizeProgress()
	return results, stopped, peakActive, execErr
}

func (sc *sharedContext) reportEarlyOperation(operation config.OperationType, plan *tooling.ExecutionPlan, opRecord *report.OperationRecord, coreFindings []diagnostic.Diagnostic, coreEvents []report.ToolFinding, coreRan, coreFailed, interrupted, setupFailed bool) {
	var stopped []stoppedTask
	if interrupted {
		stopped = unreachedTasks(plan, nil, sc.executor.TaskDir, stopInterrupted)
	}
	if !coreRan {
		opRecord.EndUnstarted()
	}
	runOpID := uievent.NextOpID("run")
	ui.Emit(uievent.Event{
		TS:              0,
		ThrottleID:      "",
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
		Msg:             "",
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
		Type:            uievent.TypePhase, OpID: runOpID, Status: uievent.StatusStart, Op: string(operation),
	})
	sc.emitDiagnostics(runOpID, coreEvents)
	for _, task := range stopped {
		emitStopped(runOpID, task)
		opRecord.Stopped(task.cancel())
	}
	if coreRan {
		sc.annotations.executed = true
	}
	if !ui.Muted() {
		fmt.Println()
		fmt.Println(phaseTop(string(operation)))
		if line := sc.targetLine(); line != "" {
			fmt.Println(line)
		}
		if coreRan {
			sc.openCommandRegion()
		}
		printStoppedTasks(stopped, sc.nameWidth)
		printSkippedTools(plan.Skipped, sc.nameWidth)
		printCoreFindings(coreFindings, sc.nameWidth, sc.cwdPath)
		printOperationFooter(nil, 0, 0, 0, len(plan.Skipped), len(stopped), sc.footerNote(operation), boolCount(coreRan), boolCount(coreFailed))
	}
	summary := opSummary{
		runs:       0,
		partial:    0,
		durationMs: 0,
		op:         operation, tools: boolCount(coreRan), failed: boolCount(coreFailed), skipped: len(plan.Skipped), cancelled: len(stopped), incomplete: setupFailed || len(stopped) > 0, unstarted: !coreRan,
	}
	ui.Emit(uievent.Event{
		TS:              0,
		ThrottleID:      "",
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
		Msg:             "",
		Level:           "",
		Runs:            0,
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
		Type:            uievent.TypeDone, OpID: runOpID, Status: doneStatus(!coreFailed && !summary.incomplete), Op: string(operation), Tools: summary.tools, Failed: summary.failed, Skipped: summary.skipped, Cancelled: new(summary.cancelled),
	})
	sc.recordOp(summary)
	if sc.agentOutput() {
		sc.printAgentOperation(agentOperation{
			cause: "",
			op:    operation, record: opRecord, summary: summary, note: sc.footerNote(operation),
		})
	}
}

// reportParseProblems warns about what the parsers could not parse: each module
// that did not load, each parser key its module does not list, and each tool
// whose output failed to parse, once per run however many invocations and
// operations hit it; and, in one line, the tools whose failOn threshold a
// module that predates the severity contract left unenforced. It runs once
// every operation has, so a warning names every tool the problem reached.
func (sc *sharedContext) reportParseProblems() {
	if sc.parseProblems == nil {
		return
	}
	for _, msg := range sc.parseProblems.pending() {
		logger.Logger.Warn(msg)
	}
	if tools := sc.ignoredFailOn.names(); len(tools) > 0 {
		logger.Logger.Warn("failOn ignored for " + strings.Join(tools, ", ") +
			": parser module predates the severity contract")
	}
}

// severityContract reports whether module's levels come only from what its
// tools printed; a module that cannot be described does not, and its failure
// is reported with the parse problems.
func (sc *sharedContext) severityContract(module string) bool {
	ok, err := sc.parserMgr.SeverityContract(context.Background(), module)
	return err == nil && ok
}

// recordSkips accumulates unsupported-platform skips (deduped by tool name) so
// --fail-on-skip can fail the run afterwards. Intentional config skips are not
// recorded — they never fail the run.
func (sc *sharedContext) recordSkips(skipped []tooling.SkippedTool) {
	if sc.narrowed == nil {
		sc.narrowed = make(map[string]struct{})
	}
	for _, s := range skipped {
		switch s.Reason {
		case tooling.SkipReasonUnsupportedPlatform:
			sc.platformSkipped[s.ToolName] = struct{}{}
			sc.narrowed[s.ToolName] = struct{}{}
		case tooling.SkipReasonNotNarrowable:
			sc.narrowed[s.ToolName] = struct{}{}
		case tooling.SkipReasonConfig:
			// Declared, documented, and permanent: a repository that opts a tool
			// out has not given an incomplete answer, it has given its answer.
		}
	}
}

// recordNarrowingSkips records what bears on coverage, leaving --fail-on-skip
// untouched. Explain mode uses it: --fail-on-skip is about a host lacking a
// binary, which only matters if something was going to run, and
// TestExplainFlagMatrix pins it as inert there.
//
// Coverage is a different question, so this records the same reasons the
// executing path does. A tool with no binary for this host will not answer,
// whether or not the plan is executed; recording only not-narrowable let
// `--explain --require-coverage=unit` pass where the real run failed, and two
// answers to one assertion make it worthless as a CI gate.
func (sc *sharedContext) recordNarrowingSkips(skipped []tooling.SkippedTool) {
	if sc.narrowed == nil {
		sc.narrowed = make(map[string]struct{})
	}
	for _, s := range skipped {
		switch s.Reason {
		case tooling.SkipReasonNotNarrowable, tooling.SkipReasonUnsupportedPlatform:
			sc.narrowed[s.ToolName] = struct{}{}
		case tooling.SkipReasonConfig:
			// Declared, documented and permanent: a repository that opts a tool
			// out has not given an incomplete answer, it has given its answer.
		}
	}
}

// recordCoverage notes tasks that ran over only part of their unit.
func (sc *sharedContext) recordCoverage(plan *tooling.ExecutionPlan) {
	for _, group := range plan.Groups {
		for _, task := range group.Tasks {
			if task.Coverage == tooling.CoveragePartial {
				sc.narrowed[task.ToolName] = struct{}{}
			}
		}
	}
}

// coverageFailure enforces --require-coverage.
//
// "unit" asserts every unit the run touched was fully analysed; "repo" adds that
// the run targeted the repository at all. The second clause is not a formality:
// per-task coverage is stamped on the units that ran, so without it
// `check --require-coverage=repo pkg/x.ts` would pass having checked one unit of
// nine — there is no denominator anywhere else.
func (sc *sharedContext) coverageFailure() error {
	level := config.WidenTo(sc.opts.RequireCoverage)
	if level == "" {
		return nil
	}

	var reasons []string
	if len(sc.narrowed) > 0 {
		names := make([]string, 0, len(sc.narrowed))
		for n := range sc.narrowed {
			names = append(names, n)
		}
		sort.Strings(names)
		reasons = append(reasons, fmt.Sprintf("%d tool(s) did not answer completely: %s",
			len(names), strings.Join(names, ", ")))
	}
	if level == config.WidenToRepo && sc.selection.Mode != tooling.SelectionAll {
		reasons = append(reasons, fmt.Sprintf("the run targeted %s, not the whole repository", sc.selection))
	}

	if len(reasons) == 0 {
		return nil
	}
	return exitcode.CoverageErrorf("--require-coverage=%s: %s", level, strings.Join(reasons, "; "))
}

// errReportWithExplain rejects a report of a run that runs nothing: --explain
// prints the plan and stops, so the report asked for could never be written.
var errReportWithExplain = exitcode.UsageError{Err: errors.New(
	"--report cannot be combined with --explain: a plan runs nothing to report")}

// errRequireCoverageWithTools rejects a combination that cannot mean anything:
// --tools drops the skip entries of unselected tools before anything can observe
// them, so the assertion would be trivially true over a debug subset.
var errRequireCoverageWithTools = exitcode.UsageError{Err: errors.New(
	"--require-coverage cannot be combined with --tools: the assertion would only cover the selected subset")}

// targetLine announces that the run covers less than the repository, so a green
// result is not mistaken for a full one. Empty for a whole-repository run, which
// is the common case and needs no annotation.
func (sc *sharedContext) targetLine() string {
	switch sc.selection.Mode {
	case tooling.SelectionAll:
		return ""
	case tooling.SelectionEmpty:
		return clr.Faint("┃ ◑ target: nothing staged · narrowed run")
	case tooling.SelectionPaths:
		noun := "files"
		if len(sc.selection.Paths) == 1 {
			noun = "file"
		}
		names := relativeToRoot(sc.selection.Paths, sc.rootPath)
		shown := strings.Join(names, " ")
		if len(names) > 3 {
			shown = strings.Join(names[:3], " ") + fmt.Sprintf(" +%d more", len(names)-3)
		}
		return clr.Faint(toolText(fmt.Sprintf("┃ ◑ target: %d %s · %s · narrowed run",
			len(names), noun, shown)))
	case tooling.SelectionSubtree:
		dir := sc.selection.Dir
		if rel, err := filepath.Rel(sc.rootPath, dir); err == nil {
			dir = rel
		}
		return clr.Faint(toolText(fmt.Sprintf("┃ ◑ target: %s · narrowed run", dir)))
	}
	return ""
}

// relativeToRoot renders paths relative to the git root so the line stays
// readable and stable regardless of where the repository lives.
func relativeToRoot(paths []string, root string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if rel, err := filepath.Rel(root, p); err == nil {
			out = append(out, rel)
			continue
		}
		out = append(out, p)
	}
	return out
}

// printSkippedTools renders faint "┃ ⊘ name   skipped (reason)" body lines,
// aligned to nameWidth like the per-tool result rows. No-op for an empty list.
func printSkippedTools(skipped []tooling.SkippedTool, nameWidth int) {
	if ui.Muted() {
		return
	}
	for _, s := range skipped {
		pad := max(nameWidth-utf8.RuneCountInString(s.ToolName), 0) + 2
		line := clr.Faint("┃ ⊘ ") + clr.Faint(s.ToolName) +
			strings.Repeat(" ", pad) + clr.Faint("skipped ("+s.ReasonText()+")")
		fmt.Println(line)
	}
}

// renderSkipOnlyBlock prints a minimal operation block containing only skipped
// tools, used when planning produced skips but nothing runnable.
func renderSkipOnlyBlock(operation, targetLine string, skipped []tooling.SkippedTool, nameWidth int, note string) {
	if ui.Muted() {
		return
	}
	fmt.Println()
	fmt.Println(phaseTop(operation))
	if targetLine != "" {
		fmt.Println(targetLine)
	}
	fmt.Println(clr.Faint("┃"))
	printSkippedTools(skipped, nameWidth)
	printOperationFooter(nil, 0, 0, 0, len(skipped), 0, note, 0, 0)
}

func (sc *sharedContext) footerNote(operation config.OperationType) string {
	if operation == config.OpLint && sc.afterFailedFix {
		return "lint ran after a failed fix"
	}
	return ""
}

// RunSequential runs multiple operations in sequence, reusing shared context
// (config, git root, file listing, planner, cache, executor). Under fail-fast
// an operation that fails stops the ones after it; otherwise every operation
// runs and the first failure is returned.
func RunSequential(
	operations []config.OperationType,
	args []string,
	explainMode string,
	fileScoped bool,
	selectedToolsFlag string,
	failOnSkip bool,
	opts Options,
	loadConfigFunc func() (*config.Config, string, error),
) error {
	return runSequential(operations, args, explainMode, fileScoped, selectedToolsFlag, loadConfigFunc, commandName(operations), failOnSkip, opts)
}

// RunContinuation runs a single operation as a continuation of another command's
// output (e.g. config reconcile's post-fix). It reuses the banner already shown by the
// caller instead of printing a second one.
func RunContinuation(
	operation config.OperationType,
	args []string,
	explainMode string,
	fileScoped bool,
	selectedToolsFlag string,
	loadConfigFunc func() (*config.Config, string, error),
) error {
	// Continuations (e.g. config reconcile's post-fix) never harden on skips,
	// and belong to their command: no banner, no run-level report.
	return runSequential([]config.OperationType{operation}, args, explainMode, fileScoped, selectedToolsFlag, loadConfigFunc, "", false, Options{
		WidenTo:         "",
		RequireCoverage: "",
		FailFast:        nil,
		FailOn:          "",
		Reports:         nil,
		AllowPartial:    false,
		AllDiagnostics:  false,
		Annotations:     "",
		Output:          "",
		Baseline:        nil,
	})
}

func runSequential(
	operations []config.OperationType,
	args []string,
	explainMode string,
	fileScoped bool,
	selectedToolsFlag string,
	loadConfigFunc func() (*config.Config, string, error),
	command string,
	failOnSkip bool,
	opts Options,
) error {
	showBanner := command != ""
	started := time.Now()
	// Before the configuration loads, and before the deferred timing report,
	// which must still see it muted; the command layer refused agent output
	// beside a JSON-L stream.
	if opts.Output == OutputAgent {
		ui.SetMuted(true)
		defer ui.SetMuted(false)
	}
	sc, err := initSharedContext(args, explainMode, fileScoped, selectedToolsFlag, failOnSkip, opts, loadConfigFunc)
	if err != nil {
		// A run that could not start — no git root, a config that does not load
		// — still ends its event stream with a failed, incomplete summary. A
		// usage error is not a run: it is refused before one begins.
		if _, usage := errors.AsType[exitcode.UsageError](err); command != "" && explainMode == "" && !usage {
			elapsedMs := time.Since(started).Milliseconds()
			if len(operations) > 1 {
				(&sharedContext{
					repoContext:          repository.Context{Root: "", Kind: "", GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""},
					cfg:                  nil,
					rootPath:             "",
					cwdPath:              "",
					selection:            tooling.Selection{Mode: 0, Dir: "", Paths: nil},
					files:                nil,
					selectedTools:        nil,
					explainLevel:         "",
					planner:              nil,
					projectCache:         nil,
					executor:             nil,
					binMgr:               nil,
					preparedTools:        false,
					parserPrewarmed:      false,
					timings:              nil,
					parserMgr:            nil,
					parseProblems:        nil,
					ignoredFailOn:        nil,
					nameWidth:            0,
					failOnSkip:           false,
					platformSkipped:      nil,
					narrowed:             nil,
					failFast:             false,
					afterFailedFix:       false,
					summaries:            nil,
					fileScoped:           false,
					report:               nil,
					secrets:              nil,
					annotator:            nil,
					baselineMatcher:      nil,
					placement:            nil,
					bundledFixFindings:   nil,
					bundledFixChanges:    nil,
					bundledLintFindings:  nil,
					bundledLintErr:       nil,
					completedBundledLint: false,
					startedAt:            time.Time{},
					ci:                   cienv.Info{Vendor: "", IsCI: false, IsPR: false, SHA: "", Ref: "", BaseRef: "", PRNumber: ""},
					ciRuntime:            cienv.Runtime{EventName: "", Workspace: "", StepSummaryPath: "", EventPath: ""},
					annotations:          annotationState{mode: "", export: "", why: "", recorded: false, regionOpen: false, executed: false},
					opts:                 opts,
				}).printRunClosing(command, operations, elapsedMs)
			}
			omitReports(opts.Reports, err)
			(&sharedContext{
				repoContext:          repository.Context{Root: "", Kind: "", GitRoot: "", GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""},
				cfg:                  nil,
				rootPath:             "",
				cwdPath:              "",
				selection:            tooling.Selection{Mode: 0, Dir: "", Paths: nil},
				opts:                 Options{WidenTo: "", RequireCoverage: "", FailFast: nil, FailOn: "", Reports: nil, AllowPartial: false, AllDiagnostics: false, Annotations: "", Output: "", Baseline: nil},
				files:                nil,
				selectedTools:        nil,
				explainLevel:         "",
				planner:              nil,
				projectCache:         nil,
				executor:             nil,
				binMgr:               nil,
				preparedTools:        false,
				parserPrewarmed:      false,
				timings:              nil,
				parserMgr:            nil,
				parseProblems:        nil,
				ignoredFailOn:        nil,
				nameWidth:            0,
				failOnSkip:           false,
				platformSkipped:      nil,
				narrowed:             nil,
				failFast:             false,
				afterFailedFix:       false,
				summaries:            nil,
				fileScoped:           false,
				report:               nil,
				secrets:              nil,
				annotator:            nil,
				baselineMatcher:      nil,
				placement:            nil,
				bundledFixFindings:   nil,
				bundledFixChanges:    nil,
				bundledLintFindings:  nil,
				bundledLintErr:       nil,
				completedBundledLint: false,
				startedAt:            time.Time{},
				ci:                   cienv.Info{Vendor: "", IsCI: false, IsPR: false, SHA: "", Ref: "", BaseRef: "", PRNumber: ""},
				ciRuntime:            cienv.Runtime{EventName: "", Workspace: "", StepSummaryPath: "", EventPath: ""},
				annotations:          annotationState{mode: "", export: "", why: "", recorded: false, regionOpen: false, executed: false},
			}).emitRunDone(command, operations, elapsedMs, false)
		}
		return err
	}
	defer func() {
		// Timing reports are human output (bare fmt). Suppress in JSON-L mode so
		// DATAMITSU_TIMINGS doesn't leak a non-JSON block onto the clean streams.
		if !ui.Muted() {
			sc.timings.Print()
			sc.planner.GetTimings().Print()
		}
		sc.shutdown()
	}()

	// Branded banner once at the top (skipped in explain/json so that output
	// stays clean/machine-readable, and when running as a continuation).
	if showBanner && sc.explainLevel == "" {
		ui.Current().Banner(ldflags.PackageName, ldflags.Version, toolText(sc.cfg.DisplayName()), toolText(sc.cfg.Version))
	}

	ctx, stopInterrupt := notifyInterrupt(context.Background())
	defer stopInterrupt()

	opErr := sc.runOperations(ctx, operations)
	if _, refused := errors.AsType[refusedReportsError](opErr); refused {
		return opErr
	}
	sc.reportParseProblems()

	if sc.explainLevel != "" {
		return sc.outcome(ctx, opErr)
	}
	elapsedMs := sc.timings.Elapsed().Milliseconds()
	run, targets := sc.buildReport(operations)
	err = sc.writeReports(run, targets, sc.outcome(ctx, opErr))
	summary := sc.writeStepSummary(run)
	sc.printAnnotations(ctx, run, annotationsRest(run, summary))
	if len(operations) > 1 {
		sc.printRunClosing(command, operations, elapsedMs)
	}
	if command != "" {
		sc.emitRunDone(command, operations, elapsedMs, err == nil)
	}
	return err
}

func (sc *sharedContext) scanRepository(ctx context.Context, onDir func(string)) ([]string, error) {
	return traverser.WalkRepository(ctx, sc.repoContext, onDir)
}

// runOperations walks the repository, runs the bundled fix and placement
// checks, then executes operations. Bundled lint runs immediately before the
// lint operation so configured fixers cannot leave it checking stale files.
// A failed walk or bundled check is a setup error, not a tool failure.
func (sc *sharedContext) runOperations(ctx context.Context, operations []config.OperationType) error {
	hasFix := slices.Contains(operations, config.OpFix)
	// One walk, three consumers: bundled fix, bundled lint, and the planner.
	//
	// All three want the same gitignore-aware list of the same tree, and the
	// planner used to walk for it again a few milliseconds later. Their agreement
	// is not just a saving — buildIgnoreMatcher validates the .datamitsuignore
	// files this list yields and the planner applies their rules, so a divergence
	// would mean linting one set of rules and enforcing another.
	//
	// The core config-placement check rides the same walk: the callback collects
	// the .datamitsu directories it descends into, FindPlacementViolations
	// matches the reserved names in the file list.
	onDir, reservedDirs := reservedDirCollector()
	allFiles, err := sc.scanRepository(ctx, onDir)
	if err != nil {
		return fmt.Errorf("scanning %s: %w", sc.rootPath, err)
	}
	rootIgnoreFile, hasRootIgnore := bundled.RootIgnoreFile(allFiles, sc.rootPath)
	var ignoreFiles []string
	if hasRootIgnore {
		ignoreFiles = []string{rootIgnoreFile}
	}
	sc.planner.SeedFiles(allFiles)
	if sc.explainLevel == "" {
		if err := sc.refuseCrowdedReports(ctx, operations); err != nil {
			return err
		}
		sc.checkConfigPlacement(bundled.FindPlacementViolations(sc.rootPath, allFiles, reservedDirs()))
	}

	var preparedFix *tooling.ExecutionPlan
	sc.bundledFixFindings = nil
	finishInterruptedFix := func() {
		if preparedFix == nil {
			return
		}
		sc.executor.AssignTaskIDs(preparedFix)
		record := sc.beginReportOperation(config.OpFix, preparedFix)
		coreRan := len(sc.bundledFixFindings) > 0
		var findings []report.ToolFinding
		if coreRan {
			sc.annotations.executed = true
			findings = record.AddCoreFindings(placementTool, sc.bundledFixFindings)
			record.ClassifyCoreChanges(sc.bundledFixChanges)
			record.End(false, 0)
		} else {
			record.EndUnstarted()
		}
		if len(preparedFix.Groups) > 0 {
			record.ChangesNotObserved(report.ChangesNotExecuted, "")
		}
		stopped := unreachedTasks(preparedFix, nil, sc.executor.TaskDir, stopInterrupted)
		sc.recordSkips(preparedFix.Skipped)
		summary := opSummary{
			runs:       0,
			failed:     0,
			partial:    0,
			durationMs: 0,
			op:         config.OpFix, tools: boolCount(coreRan), skipped: len(preparedFix.Skipped), cancelled: len(stopped), incomplete: true, unstarted: !coreRan,
		}
		sc.recordOp(summary)
		id := uievent.NextOpID("run")
		ui.Emit(uievent.Event{
			TS:              0,
			ThrottleID:      "",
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
			Msg:             "",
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
			Type:            uievent.TypePhase, OpID: id, Op: "fix", Status: uievent.StatusStart,
		})
		sc.emitDiagnostics(id, findings)
		for _, task := range stopped {
			emitStopped(id, task)
			record.Stopped(task.cancel())
		}
		ui.Emit(uievent.Event{
			TS:              0,
			ThrottleID:      "",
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
			Msg:             "",
			Level:           "",
			Runs:            0,
			Failed:          0,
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
			Type:            uievent.TypeDone, OpID: id, Op: "fix", Status: uievent.StatusFail, Tools: summary.tools, Skipped: summary.skipped, Cancelled: new(summary.cancelled),
		})
		if sc.agentOutput() {
			sc.printAgentOperation(agentOperation{
				cause: "",
				note:  "",
				op:    config.OpFix, record: record, summary: summary,
			})
		} else if !ui.Muted() {
			fmt.Println()
			fmt.Println(phaseTop("fix"))
			if line := sc.targetLine(); line != "" {
				fmt.Println(line)
			}
			if coreRan {
				sc.openCommandRegion()
			}
			printStoppedTasks(stopped, sc.nameWidth)
			printSkippedTools(preparedFix.Skipped, sc.nameWidth)
			printCoreFindings(sc.bundledFixFindings, sc.nameWidth, sc.cwdPath)
			printOperationFooter(nil, 0, 0, 0, summary.skipped, summary.cancelled, "interrupted", summary.tools, 0)
		}
	}
	if hasFix && sc.explainLevel == "" {
		preparedOps := operations
		if hasFix && slices.Contains(operations, config.OpLint) {
			preparedOps = []config.OperationType{config.OpFix}
		}
		plans := make([]*tooling.ExecutionPlan, 0, len(preparedOps))
		recordUnstarted := func(planned []*tooling.ExecutionPlan) {
			for i, plan := range planned {
				sc.executor.AssignTaskIDs(plan)
				opRecord := sc.beginReportOperation(preparedOps[i], plan)
				if preparedOps[i] == config.OpFix && len(plan.Groups) > 0 {
					opRecord.ChangesNotObserved(report.ChangesNotExecuted, "")
				}
				opRecord.EndUnstarted()
				sc.recordSkips(plan.Skipped)
				sc.recordOp(opSummary{
					tools:      0,
					runs:       0,
					failed:     0,
					cancelled:  0,
					partial:    0,
					durationMs: 0,
					op:         preparedOps[i], skipped: len(plan.Skipped), incomplete: true, unstarted: true,
				})
			}
		}
		for _, op := range preparedOps {
			plan, err := sc.planner.Plan(ctx, op, sc.selection, sc.selectedTools)
			if err != nil {
				recordUnstarted(plans)
				return fmt.Errorf("failed to create execution plan: %w", err)
			}
			plans = append(plans, plan)
			if op == config.OpFix {
				preparedFix = plan
			}
			if refs := plan.ManagedConfigRefs(); len(refs) > 0 {
				if err := managedconfig.CheckConfigFiles(sc.rootPath, sc.cfg.ManagedConfigs, refs); err != nil {
					recordUnstarted(plans)
					return err
				}
			}
		}
		if err := sc.prepareTools(ctx, plans); err != nil {
			if ctx.Err() != nil {
				finishInterruptedFix()
			} else {
				recordUnstarted(plans)
			}
			return err
		}
		if err := sc.prewarmParserModules(ctx, plans); err != nil {
			if ctx.Err() != nil {
				finishInterruptedFix()
			} else {
				recordUnstarted(plans)
			}
			return err
		}
	}
	if hasFix && sc.explainLevel == "" {
		if err := ctx.Err(); err != nil {
			finishInterruptedFix()
			return fmt.Errorf("before bundled fix: %w", err)
		}
		if err := sc.observeBundledFix(ctx, ignoreFiles, func() error {
			return bundled.RunFix(sc.rootPath, ignoreFiles, func(path string) {
				sc.bundledFixFindings = append(sc.bundledFixFindings, coreFixFinding(sc.rootPath, path))
			})
		}); err != nil {
			if ctx.Err() != nil {
				finishInterruptedFix()
			} else if preparedFix != nil {
				sc.executor.AssignTaskIDs(preparedFix)
				record := sc.beginReportOperation(config.OpFix, preparedFix)
				if len(preparedFix.Groups) > 0 {
					record.ChangesNotObserved(report.ChangesNotExecuted, "")
				}
				unstarted := len(sc.bundledFixFindings) == 0
				sc.recordSkips(preparedFix.Skipped)
				sc.recordOp(opSummary{
					runs:       0,
					failed:     0,
					cancelled:  0,
					partial:    0,
					durationMs: 0,
					op:         config.OpFix, tools: boolCount(!unstarted), skipped: len(preparedFix.Skipped), incomplete: true, unstarted: unstarted,
				})
				if len(sc.bundledFixFindings) == 0 {
					record.EndUnstarted()
				} else {
					record.AddCoreFindings(placementTool, sc.bundledFixFindings)
					record.ClassifyCoreChanges(sc.bundledFixChanges)
					record.End(false, 0)
				}
			}
			return err
		}
		if err := ctx.Err(); err != nil {
			finishInterruptedFix()
			return fmt.Errorf("after bundled fix: %w", err)
		}
	}

	// Under keep-going a later operation can fail for a different reason than
	// an earlier one — lint's install after fix's tool failure — and that
	// reason must not be lost behind the first.
	var errs []error
	for _, op := range operations {
		if ctx.Err() != nil || (len(errs) > 0 && sc.failFast) {
			if op == config.OpFix && ctx.Err() != nil {
				finishInterruptedFix()
			}
			break
		}
		if op == config.OpLint {
			if hasFix && configuredFixer(sc.cfg.Tools) && sc.explainLevel == "" {
				placementDir, placementDirs := reservedDirCollector()
				files, err := sc.scanRepository(ctx, placementDir)
				if err != nil {
					return errors.Join(append(errs, fmt.Errorf("scanning %s after fix: %w", sc.rootPath, err))...)
				}
				sc.planner.Invalidate()
				sc.preparedTools = false
				sc.parserPrewarmed = false
				sc.planner.SeedFiles(files)
				rootIgnoreFile, hasRootIgnore = bundled.RootIgnoreFile(files, sc.rootPath)
				ignoreFiles = nil
				if hasRootIgnore {
					ignoreFiles = []string{rootIgnoreFile}
				}
				sc.checkConfigPlacement(bundled.FindPlacementViolations(sc.rootPath, files, placementDirs()))
			}
			sc.bundledLintFindings = nil
			sc.bundledLintErr = bundled.RunLint(sc.rootPath, sc.cfg.Tools, ignoreFiles, func(d diagnostic.Diagnostic) {
				sc.bundledLintFindings = append(sc.bundledLintFindings, d)
			})
			if sc.bundledLintErr != nil && sc.explainLevel != "" {
				return sc.bundledLintErr
			}
			if len(sc.bundledLintFindings) > 0 {
				if err := anchorCoreFindings(sc.bundledLintFindings); err != nil {
					return errors.Join(append(errs, fmt.Errorf("anchoring bundled lint findings: %w", err))...)
				}
				if sc.baselineMatcher != nil {
					sc.baselineMatcher.Mark(tooling.Task{
						ID:          "",
						Tool:        config.Tool{Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", Operations: nil, OutputParser: nil},
						OpConfig:    config.ToolOperation{App: "", Args: nil, Scope: "", Arity: "", Granularity: "", Globs: nil, ExcludeGlobs: nil, Cache: nil, InvalidateOn: nil, Env: nil, InheritEnv: nil, FailOn: "", Input: "", LSP: nil, Output: "", ManagedConfigRefs: nil},
						Files:       nil,
						ProjectPath: "",
						UnitDir:     "",
						UnitMembers: nil,
						UnitGuards:  nil,
						Coverage:    "",
						ToolName:    placementTool, Operation: config.OpLint,
					}, &tooling.ProcessResult{
						ID:              "",
						Files:           nil,
						State:           "",
						ExitCode:        nil,
						Success:         false,
						Extraction:      "",
						ParseError:      "",
						Provenance:      "",
						ParserModule:    "",
						OutputTail:      nil,
						DurationMs:      0,
						FailOn:          "",
						GateActive:      false,
						ThresholdFailed: false,
						Diagnostics:     sc.bundledLintFindings,
					})
				}
				for i := range sc.bundledLintFindings {
					d := &sc.bundledLintFindings[i]
					d.Reported = !d.Baselined
					d.Gates = !d.Baselined
				}
			}
			sc.completedBundledLint = sc.bundledLintErr == nil && ctx.Err() == nil
		}
		sc.afterFailedFix = op == config.OpLint && len(errs) > 0
		err := runSingleOperation(ctx, sc, op)
		if err != nil && !slices.ContainsFunc(errs, func(e error) bool { return e.Error() == err.Error() }) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func configuredFixer(tools config.MapOfTools) bool {
	for _, tool := range tools {
		if _, ok := tool.Operations[config.OpFix]; ok && !tool.Skip {
			return true
		}
	}
	return false
}

// outcome picks the error a run returns. An interruption wins, because the run
// did not finish; then a tool failure (exit 1); then what the run did not cover
// (exit 4): --fail-on-skip and --require-coverage, both reported, in that order,
// when both fail. Only unsupported-platform skips count for --fail-on-skip;
// intentional config skips (skip: true) never fail the run.
func (sc *sharedContext) outcome(ctx context.Context, opErr error) error {
	if err := interruption(ctx); err != nil {
		return err
	}
	var incomplete []error
	if err := sc.skipFailure(); err != nil {
		incomplete = append(incomplete, err)
	}
	if err := sc.coverageFailure(); err != nil {
		incomplete = append(incomplete, err)
	}
	switch {
	case opErr != nil && len(incomplete) > 0:
		// The tool failure decides the exit code; the assertions that also
		// failed are still reported, but not wrapped, so their code cannot win.
		msgs := make([]string, 0, len(incomplete))
		for _, err := range incomplete {
			msgs = append(msgs, err.Error())
		}
		return fmt.Errorf("%w\n%s", opErr, strings.Join(msgs, "\n"))
	case opErr != nil:
		return opErr
	case len(incomplete) > 1:
		return exitcode.CoverageError{Err: errors.Join(incomplete...)}
	case len(incomplete) == 1:
		return incomplete[0]
	}
	return nil
}

// skipFailure returns a non-nil error when --fail-on-skip is set and at least one
// tool was skipped because its binary is unavailable for this host. Intentional
// config skips are never recorded, so they never trigger this.
func (sc *sharedContext) skipFailure() error {
	if !sc.failOnSkip || len(sc.platformSkipped) == 0 {
		return nil
	}
	names := make([]string, 0, len(sc.platformSkipped))
	for n := range sc.platformSkipped {
		names = append(names, n)
	}
	sort.Strings(names)
	return exitcode.CoverageErrorf("--fail-on-skip: %d tool(s) have no binary for this host: %s",
		len(names), strings.Join(names, ", "))
}

// Options carries the run-shaping flags. It exists because the entry points had
// grown to seven positional parameters and the coverage work adds two more.
type Options struct {
	// WidenTo overrides how far the core may widen beyond the selection, in
	// either direction. Empty means "no override".
	WidenTo string
	// RequireCoverage asserts the run answered completely: "unit" for every unit
	// it touched, "repo" for the repository. Empty disables the assertion.
	RequireCoverage string
	// FailFast overrides whether the first failing tool stops the run; nil defers
	// to DATAMITSU_FAIL_FAST and the default.
	FailFast *bool
	// FailOn raises every operation's failOn to this level (a config.Severity
	// name); empty raises nothing. It never lowers an operation's own.
	FailOn string
	// Reports are written once the last operation has ended, whether or not
	// its tools failed.
	Reports []render.Spec
	// AllowPartial writes a report that lists findings for a narrowed run
	// instead of refusing the run.
	AllowPartial bool
	// AllDiagnostics makes the JSON-L stream carry every finding as a
	// diagnostic event, not only those at or above failOn.
	AllDiagnostics bool
	// Annotations is the workflow-annotation mode asked for: auto, github or
	// off; empty prints none.
	Annotations string
	// Output is how the run shows its results: human, or agent for a program
	// that reads them; empty is human.
	Output string
	// Baseline holds the fingerprints of findings the run neither reports nor
	// gates on; nil matches none.
	Baseline report.BaselineSet
}

// validate rejects unknown flag values. Rank() reads an unvalidated string
// through a map, so anything unrecognised ranks 0 — the same as "target", the
// strictest level. Left unchecked, --widen-to=Repo would ask for the widest
// policy and silently get the narrowest, and --require-coverage=Repo would arm
// the assertion while never matching the level that carries the selection
// clause.
func (o Options) validate() error {
	if o.FailOn != "" && !config.Severity(o.FailOn).Valid() {
		return exitcode.UsageErrorf("invalid --fail-on value: %q (must be %s)", o.FailOn, config.SeverityChoices())
	}
	if o.WidenTo != "" && !config.ValidWidenTo(config.WidenTo(o.WidenTo)) {
		return exitcode.UsageErrorf("invalid --widen-to value: %s (must be target, unit or repo)", o.WidenTo)
	}
	switch config.WidenTo(o.RequireCoverage) {
	case "", config.WidenToUnit, config.WidenToRepo:
		return nil
	case config.WidenToTarget:
		return exitcode.UsageErrorf("invalid --require-coverage value: %s (must be unit or repo; "+
			"target asserts only what was named, which is always true)", o.RequireCoverage)
	default:
		// "target" is excluded on purpose: it asserts only what was named, which
		// is always true and so never fails.
		return exitcode.UsageErrorf("invalid --require-coverage value: %s (must be unit or repo)", o.RequireCoverage)
	}
}

// Run executes a single tool operation (fix, lint, etc.)
func Run(
	operation config.OperationType,
	args []string,
	explainMode string,
	fileScoped bool,
	selectedToolsFlag string,
	failOnSkip bool,
	opts Options,
	loadConfigFunc func() (*config.Config, string, error),
) error {
	return RunSequential(
		[]config.OperationType{operation},
		args, explainMode, fileScoped, selectedToolsFlag, failOnSkip, opts, loadConfigFunc,
	)
}

// formatToolWithDir formats a tool name with optional directory context
func formatToolWithDir(toolName, relativeDir string) string {
	if relativeDir != "" {
		return fmt.Sprintf("⏳ %s (%s)", toolName, relativeDir)
	}
	return "⏳ " + toolName
}

// toolOpID is the correlation id of one task's events: the operation's run id
// and the task's ID, which the executor makes unique within the operation. A
// task's start, its progress chunks and its terminal event share it, and no
// other task's do.
func toolOpID(runOpID, taskID string) string {
	return runOpID + ":" + taskID
}

// chunkStatus reports a chunk event's status: done once a tool's last file unit
// is reached, progress otherwise (progress updates are throttled by the sink).
func chunkStatus(index, total int) string {
	if total > 0 && index >= total {
		return uievent.StatusDone
	}
	return uievent.StatusProgress
}

// doneStatus maps a success flag to a terminal event status.
func doneStatus(success bool) string {
	if success {
		return uievent.StatusDone
	}
	return uievent.StatusFail
}

// resultErrorMessage builds a concise message for a failed tool_run's error
// event: the underlying error when present, otherwise a non-zero exit summary.
func resultErrorMessage(result tooling.ExecutionResult) string {
	if result.Error != nil {
		return result.Error.Error()
	}
	return fmt.Sprintf("exited with code %d", result.ExitCode)
}

// groupResultsByTool groups execution results by tool name
func groupResultsByTool(groupResults []tooling.GroupExecutionResult) []toolExecutionGroup {
	toolMap := make(map[string]*toolExecutionGroup)
	var toolOrder int

	for _, groupResult := range groupResults {
		for _, result := range groupResult.Results {
			// Cancelled tasks are listed apart (printStoppedTasks), never as runs.
			if result.IsCancelled() {
				continue
			}
			if _, exists := toolMap[result.ToolName]; !exists {
				toolMap[result.ToolName] = &toolExecutionGroup{
					totalRuns:     0,
					succeededRuns: 0,
					failedRuns:    0,
					totalTime:     0,
					wallTime:      0,
					minDir:        "",
					maxDir:        "",
					wallStart:     time.Time{},
					wallEnd:       time.Time{},

					toolName:       result.ToolName,
					scope:          result.Scope,
					executions:     []executionInstance{},
					minTime:        -1,
					maxTime:        -1,
					firstSeenIndex: toolOrder,
				}
				toolOrder++
			}

			group := toolMap[result.ToolName]
			group.totalRuns++
			group.totalTime += result.Duration

			// Track the wall-clock window (earliest start, latest end) so parallel
			// runs report real elapsed time instead of the summed serial total.
			if !result.StartedAt.IsZero() {
				if group.wallStart.IsZero() || result.StartedAt.Before(group.wallStart) {
					group.wallStart = result.StartedAt
				}
				if result.EndedAt.After(group.wallEnd) {
					group.wallEnd = result.EndedAt
				}
			}

			// Track min/max execution times
			if group.minTime == -1 || result.Duration < group.minTime {
				group.minTime = result.Duration
				group.minDir = result.RelativeDir
			}
			if group.maxTime == -1 || result.Duration > group.maxTime {
				group.maxTime = result.Duration
				group.maxDir = result.RelativeDir
			}

			if result.Success {
				group.succeededRuns++
			} else {
				group.failedRuns++
			}

			group.executions = append(group.executions, executionInstance{
				result:      result,
				relativeDir: result.RelativeDir,
			})
		}
	}

	// Resolve each tool's wall-clock span. Fall back to the summed duration when
	// runs carry no timestamps (e.g. dry-run paths) so the column is never empty.
	for _, group := range toolMap {
		if !group.wallStart.IsZero() && group.wallEnd.After(group.wallStart) {
			group.wallTime = group.wallEnd.Sub(group.wallStart).Milliseconds()
		} else {
			group.wallTime = group.totalTime
		}
	}

	// Sort by first seen index to preserve execution order
	groups := make([]toolExecutionGroup, 0, len(toolMap))
	for _, group := range toolMap {
		groups = append(groups, *group)
	}
	sort.Slice(groups, func(i, j int) bool {
		return groups[i].firstSeenIndex < groups[j].firstSeenIndex
	})

	return groups
}

// printGroupedResults prints per-tool results as bracketed body lines (┃). Each
// line is compact by default — status, name, total time, run count — with the
// detailed timings (scope, avg, min/max) appended only when `detailed` is set
// (DATAMITSU_TIMINGS). Failed tools show a red ✗ and a bordered detail box.
func printGroupedResults(toolGroups []toolExecutionGroup, nameWidth int, detailed bool, beforeFailures func()) {
	if ui.Muted() {
		return
	}

	// Slowest tool in this run anchors the duration heatmap (by wall-clock).
	var maxMs int64
	for _, group := range toolGroups {
		if group.wallTime > maxMs {
			maxMs = group.wallTime
		}
	}

	printGroup := func(group toolExecutionGroup) {
		status := clr.Green("✓")
		nameDisplay := clr.Bold(group.toolName)
		if group.failedRuns > 0 {
			status = clr.Red("✗")
			nameDisplay = clr.Red(group.toolName)
		}

		// Align the duration column to nameWidth (the widest tool name across the
		// whole run, computed once) + a 2-space gap, so every operation block —
		// fix and lint alike — uses the same columns.
		pad := max(nameWidth-utf8.RuneCountInString(group.toolName), 0) + 2

		// Reserve a fixed-width slot for the duration so anything after it (the run
		// count) stays in a stable column instead of floating with the duration
		// width. Pad only when something follows, to avoid trailing whitespace.
		views, hidden, baselined := groupViews(group)
		durStr := ui.FormatDurationShort(group.wallTime)
		if group.totalRuns > 1 || group.failedRuns > 0 || detailed || hidden.total() > 0 || baselined > 0 {
			durStr = fmt.Sprintf("%-*s", durationColWidth, durStr)
		}
		line := clr.Faint("┃ ") + status + " " + nameDisplay + strings.Repeat(" ", pad) + heatDuration(group.wallTime, maxMs, durStr)
		if group.totalRuns > 1 {
			line += " " + clr.Faint(fmt.Sprintf("×%d", group.totalRuns))
		}
		if group.failedRuns > 0 {
			line += "  " + clr.Red(fmt.Sprintf("(%d failed)", group.failedRuns))
		}
		if hidden.total() > 0 {
			line += "  " + clr.Faint("· "+hidden.String())
		}
		if baselined > 0 {
			line += "  " + clr.Faint(fmt.Sprintf("· %d baselined", baselined))
		}
		if detailed {
			line += "  " + clr.Faint(toolDetail(group))
		}
		fmt.Println(line)

		runNum := 0
		for i, exec := range group.executions {
			switch {
			case !exec.result.Success:
				runNum++
				printFailedExecution(runNum, exec)
			case views[i].unenforced:
				printUnenforcedExecution(exec, views[i])
			}
		}
	}
	if len(toolGroups) == 0 && beforeFailures == nil {
		fmt.Println(clr.Faint("┃"))
		return
	}
	spacer := false
	for _, group := range toolGroups {
		if group.failedRuns == 0 {
			if !spacer {
				fmt.Println(clr.Faint("┃"))
				spacer = true
			}
			printGroup(group)
		}
	}
	if beforeFailures != nil {
		beforeFailures()
		spacer = false
	}
	for _, group := range toolGroups {
		if group.failedRuns > 0 {
			if !spacer {
				fmt.Println(clr.Faint("┃"))
				spacer = true
			}
			printGroup(group)
		}
	}
}

// groupViews is viewOf for every execution of a tool, and the findings they
// leave out between them: below the threshold, and held by the baseline.
func groupViews(group toolExecutionGroup) ([]taskView, levelCounts, int) {
	views := make([]taskView, len(group.executions))
	var hidden levelCounts
	baselined := 0
	for i, exec := range group.executions {
		views[i] = viewOf(exec.result)
		hidden.merge(views[i].hidden)
		baselined += views[i].baselined
	}
	return views, hidden, baselined
}

// heatFloorMs is the duration below which a tool is always shown "cool" (faint):
// trivial and cached runs never draw attention, only genuinely slow tools warm
// up. This avoids false alarms on fast runs (e.g. "all 5ms, one 10ms").
const heatFloorMs = 250

// heatPalette is an xterm-256 ramp from warm (yellow) to hot (red); the slowest
// tool above the floor is reddest.
var heatPalette = []int{220, 214, 208, 202, 196}

// heatDuration colors the already-formatted duration text by how slow the tool
// is relative to the slowest in this run, normalized over the notable range
// [heatFloorMs, maxMs]. Sub-floor (and trivial) runs stay faint.
func heatDuration(ms, maxMs int64, text string) string {
	if ms < heatFloorMs || maxMs <= heatFloorMs {
		return clr.Faint(text)
	}
	ratio := float64(ms-heatFloorMs) / float64(maxMs-heatFloorMs)
	idx := int(ratio * float64(len(heatPalette)))
	idx = max(min(idx, len(heatPalette)-1), 0)
	return clr.Color256(heatPalette[idx])(text)
}

// toolDetail renders the verbose per-tool timing detail (scope, avg, min/max),
// shown only in detailed mode.
func toolDetail(group toolExecutionGroup) string {
	avg := group.totalTime
	if group.totalRuns > 0 {
		avg = group.totalTime / int64(group.totalRuns)
	}
	parts := make([]string, 0, 4)
	if group.scope != "" {
		parts = append(parts, "["+string(group.scope)+"]")
	}
	parts = append(parts, "avg "+formatDuration(avg))
	if group.totalRuns > 1 && group.minTime >= 0 && group.maxTime >= 0 {
		parts = append(parts, "min "+formatDuration(group.minTime), "max "+formatDuration(group.maxTime))
		// The headline column is wall-clock; surface the summed serial time so the
		// parallelism speedup (cpu ≫ wall) is visible.
		parts = append(parts, "cpu "+formatDuration(group.totalTime))
	}
	return strings.Join(parts, " · ")
}

// formatDiagnostic renders one parsed diagnostic as
// "file:row:col severity message [code]", the severity colored by level.
func formatDiagnostic(d diagnostic.Diagnostic) string {
	return formatDiagnosticRelativeTo(d, "")
}

// formatDiagnosticRelativeTo is formatDiagnostic with paths shortened against
// baseDir. Every path the executor hands over is absolute, which in a monorepo
// pushes the useful part of the line off-screen; the box already prints the Cwd
// these are relative to.
func formatDiagnosticRelativeTo(d diagnostic.Diagnostic, baseDir string) string {
	loc := fmt.Sprintf("%d:%d", d.Row, d.Col)
	if d.File != "" {
		loc = relativeToBase(d.File, baseDir) + ":" + loc
	}
	line := fmt.Sprintf("%s %s %s", clr.Faint(loc), severityColor(d.Severity)(d.Severity.String()), d.Message)
	if d.Code != "" {
		line += " " + clr.Faint("["+d.Code+"]")
	}
	if d.Baselined {
		line += " " + clr.Faint("(baselined)")
	}
	return line
}

// relativeToBase shortens an absolute diagnostic path against baseDir, keeping
// the original whenever that is not possible or would escape upwards ("../..")
// — a wrong-looking short path is worse than a long correct one.
func relativeToBase(file, baseDir string) string {
	if baseDir == "" || !filepath.IsAbs(file) {
		return file
	}
	rel, err := filepath.Rel(baseDir, file)
	if err != nil || strings.HasPrefix(rel, "..") {
		return file
	}
	return rel
}

// severityColor maps a severity to its display color.
func severityColor(s diagnostic.Severity) func(a ...any) string {
	switch s {
	case diagnostic.SeverityError:
		return clr.Red
	case diagnostic.SeverityWarning:
		return clr.Yellow
	case diagnostic.SeverityInfo:
		return clr.Cyan
	case diagnostic.SeverityHint:
		return clr.Faint
	default:
		return clr.Faint
	}
}

// usableDiagnostics reports whether the parsed diagnostics are worth showing in
// place of the tool's raw output. --no-parse asks for the raw output.
//
// One batch invocation covers many files, so a diagnostic without a file is
// unattributable — and the raw output the parsed view replaces almost always did
// name the file. Rather than silently degrade whenever a batch tool's parser
// does not report paths, fall back to the raw text. Per-file runs, and batches
// of one file, are unaffected: the executor stamps the one file the process was
// given, and even unstamped they are read in the context of a single file.
func usableDiagnostics(result tooling.ExecutionResult) bool {
	if len(result.Diagnostics) == 0 || parsingDisabled() {
		return false
	}
	if !result.Batch {
		return true
	}
	for _, d := range result.Diagnostics {
		if d.File != "" {
			return true
		}
	}
	return false
}

// printFailedExecution prints details of a failed execution in a bordered format
// showing all context needed to interpret error output in monorepo setups
func printFailedExecution(runNum int, exec executionInstance) {
	result := exec.result
	view := viewOf(result)

	// Build header with tool name and scope
	header := "─ " + clr.Red(result.ToolName)
	if result.Scope != "" {
		header += " " + clr.Faint("["+string(result.Scope)+"]")
	}
	header += fmt.Sprintf(" (run #%d) ", runNum)

	border := clr.Red
	label := clr.Faint

	fmt.Printf("  %s%s%s\n", border("┌"), header, border(strings.Repeat("─", 20)))
	printFrameContext(exec, border)

	// Command details
	if result.Command != "" {
		printFramed(border, label("Command:  ")+" ", result.Command)
	}

	// Exit info
	fmt.Printf("  %s  %s %s\n", border("│"), label("Exit code:"), clr.Red(strconv.Itoa(result.ExitCode)))
	if gating := gatingFindings(result); gating > 0 {
		noun := "findings"
		if gating == 1 {
			noun = "finding"
		}
		fmt.Printf("  %s  %s %s\n", border("│"), label("Failed on:"),
			clr.Red(fmt.Sprintf("%d %s at or above failOn=%s", gating, noun, failOnOf(result))))
	}
	fmt.Printf("  %s  %s %s\n", border("│"), label("Duration: "), formatDuration(result.Duration))

	switch {
	// Parsed diagnostics, when the tool has an outputParser, are clearer than the
	// raw output (often JSON) and take its place.
	case !view.raw:
		printFindings(view, result, border)
		for _, failure := range result.UnparsedFailures {
			fmt.Printf("  %s\n", border("│"))
			printFramed(border, "", failure)
		}
		printHiddenLine(view, result, border)
	case strings.TrimSpace(result.Output) != "":
		fmt.Printf("  %s\n", border("│"))
		printFramed(border, "", strings.TrimRight(result.Output, "\n"))
	case result.Error != nil:
		fmt.Printf("  %s\n", border("│"))
		printFramed(border, "", result.Error.Error())
	}

	fmt.Printf("  %s%s\n", border("└"), border(strings.Repeat("─", 57)))
	fmt.Println()
}

// printUnenforcedExecution prints the findings of a passed task at or above a
// threshold nobody enforced, in a yellow frame: the parser module predates the
// severity contract, so the exit code decided, and a user who asked for the
// threshold sees what it would have caught.
func printUnenforcedExecution(exec executionInstance, view taskView) {
	result := exec.result
	border := clr.Yellow
	header := "─ " + clr.Yellow(result.ToolName)
	if result.Scope != "" {
		header += " " + clr.Faint("["+string(result.Scope)+"]")
	}
	header += fmt.Sprintf(" (failOn=%s not enforced) ", failOnOf(result))

	fmt.Printf("  %s%s%s\n", border("┌"), header, border(strings.Repeat("─", 20)))
	printFrameContext(exec, border)
	fmt.Printf("  %s  %s\n", border("│"), clr.Faint("its parser module predates the severity contract; the exit code decided"))
	if view.raw {
		fmt.Printf("  %s\n", border("│"))
		printFramed(border, "", strings.TrimRight(result.Output, "\n"))
	} else {
		printFindings(view, result, border)
		printHiddenLine(view, result, border)
	}
	fmt.Printf("  %s%s\n", border("└"), border(strings.Repeat("─", 57)))
	fmt.Println()
}

// printFrameContext prints the directories a frame's paths are relative to.
func printFrameContext(exec executionInstance, border func(a ...any) string) {
	if exec.relativeDir != "" {
		fmt.Printf("  %s  %s %s\n", border("│"), clr.Faint("Dir:      "), toolText(exec.relativeDir))
	}
	if exec.result.WorkingDir != "" {
		fmt.Printf("  %s  %s %s\n", border("│"), clr.Faint("Cwd:      "), toolText(exec.result.WorkingDir))
	}
}

func printFindings(view taskView, result tooling.ExecutionResult, border func(a ...any) string) {
	if len(view.shown) == 0 {
		return
	}
	fmt.Printf("  %s\n", border("│"))
	for _, d := range view.shown {
		printFramed(border, "", formatDiagnosticRelativeTo(d, result.WorkingDir))
	}
}

// printFramed prints text behind a frame's border, every line of it: tool text
// that reached the left margin could be read as a workflow command or match a
// problem matcher. A carriage return ends a line as a line feed does, as it
// does for GitHub's runner. label heads the first line; a blank line prints
// the border alone.
func printFramed(border func(a ...any) string, label, text string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	for i, line := range strings.Split(text, "\n") {
		if i == 0 {
			line = label + line
		}
		if strings.TrimSpace(line) == "" {
			fmt.Printf("  %s\n", border("│"))
			continue
		}
		fmt.Printf("  %s  %s\n", border("│"), toolText(line))
	}
}

// printHiddenLine closes a frame with what it left out: the findings below the
// threshold and those the baseline held, counted rather than dropped.
func printHiddenLine(view taskView, result tooling.ExecutionResult, border func(a ...any) string) {
	if view.hidden.total() > 0 {
		fmt.Printf("  %s  %s\n", border("│"),
			clr.Faint(fmt.Sprintf("+ %s hidden (failOn=%s)", view.hidden.String(), failOnOf(result))))
	}
	if view.baselined > 0 {
		fmt.Printf("  %s  %s\n", border("│"), clr.Faint(fmt.Sprintf("+ %d baselined", view.baselined)))
	}
}

// gatingFindings counts the findings that failed a process that exited 0.
func gatingFindings(result tooling.ExecutionResult) int {
	n := 0
	for _, proc := range result.Processes {
		if !proc.ThresholdFailed {
			continue
		}
		for _, d := range proc.Diagnostics {
			if d.Gates {
				n++
			}
		}
	}
	return n
}

// durationColWidth reserves a fixed slot for the per-tool duration (covers
// values like "11.35s"/"120ms"/"1m05s") so the run count after it never floats.
const durationColWidth = 7

// phaseTop renders the opening bracket rule for an operation.
func phaseTop(operation string) string {
	return ui.RuleLine("┏", operation, clr.Bold(operation))
}

// printOperationFooter renders the closing bracket rule that summarizes the
// operation (tool/run counts, wall-clock time, failures, cancelled tasks, skips,
// cache hit rate and an optional note).
func printOperationFooter(toolGroups []toolExecutionGroup, wallClockTime int64, cacheHits, cacheMisses, skipped, cancelled int, note string, placementTools, placementFailed int) {
	if ui.Muted() {
		return
	}
	totalTools := len(toolGroups) + placementTools
	totalRuns := 0
	failedTools := placementFailed
	for _, group := range toolGroups {
		totalRuns += group.totalRuns
		if group.failedRuns > 0 {
			failedTools++
		}
	}

	dur := ui.FormatDurationShort(wallClockTime)
	plain := fmt.Sprintf("%d tools · %d runs · done in %s", totalTools, totalRuns, dur)
	colored := clr.Bold(fmt.Sprintf("%d tools", totalTools)) + fmt.Sprintf(" · %d runs · done in %s", totalRuns, dur)
	if failedTools > 0 {
		plain += fmt.Sprintf(" · %d failed", failedTools)
		colored += " · " + clr.Red(fmt.Sprintf("%d failed", failedTools))
	}
	if cancelled > 0 {
		cancelText := fmt.Sprintf(" · %d cancelled", cancelled)
		plain += cancelText
		colored += clr.Faint(cancelText)
	}
	var hidden levelCounts
	baselined := 0
	for _, group := range toolGroups {
		_, groupHidden, groupBaselined := groupViews(group)
		hidden.merge(groupHidden)
		baselined += groupBaselined
	}
	if hidden.total() > 0 {
		hiddenText := fmt.Sprintf(" · %s hidden", hidden.String())
		plain += hiddenText
		colored += clr.Faint(hiddenText)
	}
	if baselined > 0 {
		baselinedText := fmt.Sprintf(" · %d baselined", baselined)
		plain += baselinedText
		colored += clr.Faint(baselinedText)
	}
	if skipped > 0 {
		unit := "tools"
		if skipped == 1 {
			unit = "tool"
		}
		skipText := fmt.Sprintf(" · %d %s skipped", skipped, unit)
		plain += skipText
		colored += clr.Faint(skipText)
	}
	if cacheHits+cacheMisses > 0 {
		pct := float64(cacheHits) / float64(cacheHits+cacheMisses) * 100
		hitLabel := "hits"
		if cacheHits == 1 {
			hitLabel = "hit"
		}
		cacheText := fmt.Sprintf(" · cache %.0f%% (%d %s)", pct, cacheHits, hitLabel)
		plain += cacheText
		colored += clr.Faint(cacheText)
	}
	if note != "" {
		plain += " · " + note
		colored += " · " + clr.Yellow(note)
	}

	fmt.Println(ui.RuleLine("┗", plain, colored))
}

func partialTasks(results []tooling.GroupExecutionResult) int {
	n := 0
	for _, group := range results {
		for _, r := range group.Results {
			if r.FilesNotRun > 0 {
				n++
			}
		}
	}
	return n
}

func nonZero(n int) *int {
	if n == 0 {
		return nil
	}
	return &n
}

func normalizeFilePaths(files []string, cwdPath string) []string {
	for i, file := range files {
		if !filepath.IsAbs(file) {
			files[i] = filepath.Join(cwdPath, file)
		}
	}
	return files
}

func formatDuration(ms int64) string {
	if ms < 100 {
		return fmt.Sprintf("%dms", ms)
	}

	seconds := float64(ms) / 1000.0
	if seconds < 60 {
		return fmt.Sprintf("%.2fs (%dms)", seconds, ms)
	}

	minutes := int(seconds / 60)
	remainingSeconds := seconds - float64(minutes*60)
	return fmt.Sprintf("%dm%.2fs (%dms)", minutes, remainingSeconds, ms)
}

func formatExecutionPlan(
	plan *tooling.ExecutionPlan,
	rootPath, cwdPath string,
	operation config.OperationType,
	explainLevel string,
) string {
	var formatter tooling.PlanFormatter

	switch explainLevel {
	case "summary":
		formatter = tooling.NewSummaryFormatter()
	case "detailed":
		formatter = tooling.NewDetailedFormatter()
	case "json":
		formatter = tooling.NewJSONFormatter()
	default:
		formatter = tooling.NewSummaryFormatter()
	}

	return formatter.Format(plan, rootPath, cwdPath, operation)
}

func getStagedFiles(ctx context.Context, rootPath string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "diff", "--cached", "--name-only", "--diff-filter=ACMR")
	cmd.Dir = rootPath
	cmd.Env = gitenv.Environ()

	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to get staged files: %w", err)
	}

	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	var files []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		absPath := filepath.Join(rootPath, line)
		files = append(files, absPath)
	}

	return filterSymlinkPaths(files), nil
}

func createCache(cacheDir string, projectPath string, cfg config.Config, selectedTools []string) (*cache.Cache, error) {
	return cache.NewCache(cacheDir, projectPath, cfg, selectedTools, logger.Logger)
}
