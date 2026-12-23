// Package engine builds and drives the goja JavaScript runtime used to
// evaluate datamitsu configuration, exposing facts, console, colors, formats
// and tool helpers to config scripts.
package engine

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/datamitsu/datamitsu/internal/facts"
	"github.com/datamitsu/datamitsu/internal/timing"
	"github.com/datamitsu/datamitsu/internal/trace"

	"github.com/dop251/goja"
)

// Engine wraps a goja runtime together with the collected project facts and
// the resolved root path used when evaluating config scripts.
type Engine struct {
	vm           *goja.Runtime
	facts        *facts.Facts
	rootPath     string
	timeoutDepth int
	// nonDeterminism names the first clock or entropy source config JS read in
	// this VM, or "" if it read none. Written only from the goroutine driving
	// the VM (goja is single-threaded by construction), so it needs no lock.
	nonDeterminism string
	// sideEffect names the first output config JS produced that a stored
	// artifact cannot reproduce, or "" if it produced none. Same single-goroutine
	// argument as nonDeterminism.
	sideEffect string
}

// testInitHook is called at the end of New() during tests to inject custom init behavior.
// It must be nil in production; tests set it to simulate failure scenarios.
var testInitHook func(*Engine)

// Options tweaks engine construction for special-purpose callers.
type Options struct {
	// TolerateGitRootFailure degrades a broken git context (a .git directory
	// exists but git cannot run) to "not in a git repository" instead of
	// failing construction — see facts.CollectOptions.TolerateGitFailure.
	// A failure caused by a cancelled or expired context is never tolerated.
	TolerateGitRootFailure bool
}

// New collects environment facts and constructs an Engine with a fully
// initialized goja runtime ready to evaluate datamitsu config scripts.
func New(ctx context.Context, binaryCommandOverride string) (*Engine, error) {
	return NewWithOptions(ctx, binaryCommandOverride, Options{TolerateGitRootFailure: false})
}

// NewWithOptions is New with explicit Options.
func NewWithOptions(ctx context.Context, binaryCommandOverride string, opts Options) (e *Engine, err error) {
	defer timing.StartStartupPhase(timing.PhaseEngineNew)()
	defer trace.Start(trace.CatEngine, "engine.New").End()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("engine initialization panic: %v", r)
		}
	}()

	// Collect facts about the environment
	factsSpan := trace.Start(trace.CatEngine, "facts.Collect")
	projectFacts, _, err := facts.CollectWithOptions(ctx, binaryCommandOverride,
		facts.CollectOptions{TolerateGitFailure: opts.TolerateGitRootFailure})
	factsSpan.End()
	if err != nil {
		return nil, err
	}
	repoContext, repoErr := facts.GetRepoContext(ctx)
	if repoErr != nil && (!opts.TolerateGitRootFailure || ctx.Err() != nil) {
		return nil, repoErr
	}
	repoRoot := ""
	if repoErr == nil {
		repoRoot = repoContext.Root
	}
	rootPath, err := computeRootPath(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("failed to compute root path: %w", err)
	}

	vmSpan := trace.Start(trace.CatEngine, "goja.New")
	vm := goja.New()
	vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
	vmSpan.End()

	e = &Engine{
		timeoutDepth:   0,
		nonDeterminism: "",
		sideEffect:     "",
		vm:             vm,
		facts:          projectFacts,
		rootPath:       rootPath,
	}

	globalsSpan := trace.Start(trace.CatEngine, "engine.initGlobals")
	e.initConsole()
	e.initColors()
	e.initFormats()
	if err := e.initJSONStringifyOptions(); err != nil {
		return nil, err
	}
	e.initMerge()
	e.initTools()
	e.initFacts()
	e.initPNPMWorkspaceDefaults()
	if err := e.initSourceFarm(); err != nil {
		return nil, err
	}
	e.initConfigInputs()
	e.initNonDeterminismShims()
	globalsSpan.End()

	if testInitHook != nil {
		testInitHook(e)
	}

	return e, nil
}

// VM returns the underlying goja runtime backing the engine.
func (e *Engine) VM() *goja.Runtime {
	return e.vm
}

// Facts returns the project facts collected when the engine was created.
func (e *Engine) Facts() *facts.Facts {
	return e.facts
}

// RunWithTimeout executes a JS script string with a watchdog timeout.
func (e *Engine) RunWithTimeout(script string, timeout time.Duration) (goja.Value, error) {
	done := e.withTimeout(timeout)
	defer done()
	val, err := e.vm.RunString(script)
	if err != nil {
		return val, fmt.Errorf("run script: %w", err)
	}
	return val, nil
}

// RunProgramWithTimeout executes an already-compiled program with a watchdog
// timeout. It exists so a caller can separate compilation from execution —
// which is both what the trace needs to attribute the two costs and what makes
// a compiled program reusable across VMs within one process.
func (e *Engine) RunProgramWithTimeout(program *goja.Program, timeout time.Duration) (goja.Value, error) {
	done := e.withTimeout(timeout)
	defer done()
	val, err := e.vm.RunProgram(program)
	if err != nil {
		return val, fmt.Errorf("run program: %w", err)
	}
	return val, nil
}

// CallWithTimeout invokes a goja.Callable with a watchdog timeout.
func (e *Engine) CallWithTimeout(fn goja.Callable, timeout time.Duration, args ...goja.Value) (goja.Value, error) {
	return e.CallWithTimeoutThis(fn, goja.Undefined(), timeout, args...)
}

// CallWithTimeoutThis invokes fn with an explicit receiver and watchdog.
func (e *Engine) CallWithTimeoutThis(fn goja.Callable, this goja.Value, timeout time.Duration, args ...goja.Value) (goja.Value, error) {
	done := e.withTimeout(timeout)
	defer done()
	return fn(this, args...)
}

// initFacts exposes the facts() function to JavaScript.
//
// Through DeterministicValue, not ToValue: facts().env is a Go map, and its
// enumeration order is a config input the cache key cannot represent.
func (e *Engine) initFacts() {
	_ = e.vm.Set("facts", func() goja.Value {
		return DeterministicValue(e.vm, e.facts)
	})
}

// computeRootPath returns git root if non-empty, otherwise cwd.
func computeRootPath(gitRoot string) (string, error) {
	if gitRoot != "" {
		return gitRoot, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}
	return cwd, nil
}

// withTimeout arms a watchdog goroutine that interrupts the VM after timeout.
// The returned function stops and joins this watchdog. Only the outermost call
// clears the interrupt, so a nested invocation cannot erase its caller's timeout.
// Only vm.Interrupt is called from the goroutine, which goja guarantees is safe
// to call from a different goroutine.
func (e *Engine) withTimeout(timeout time.Duration) (done func()) {
	e.timeoutDepth++
	doneCh := make(chan struct{})
	exitCh := make(chan struct{})
	go func() {
		defer close(exitCh)
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			e.vm.Interrupt("execution timeout")
		case <-doneCh:
		}
	}()
	return func() {
		close(doneCh)
		<-exitCh
		e.timeoutDepth--
		if e.timeoutDepth == 0 {
			e.vm.ClearInterrupt()
		}
	}
}
