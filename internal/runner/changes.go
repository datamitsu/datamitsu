package runner

import (
	"context"
	"fmt"
	"time"

	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/gitutil"
	"github.com/datamitsu/datamitsu/internal/report"
	"github.com/datamitsu/datamitsu/internal/repository"
	"github.com/datamitsu/datamitsu/internal/tooling"
)

// takeSnapshot is gitutil.Take; tests replace it.
var takeSnapshot = gitutil.Take

// snapshotGrace is how long a snapshot may still run once the run was
// interrupted, before or while it runs; a variable so a test can shorten it.
var snapshotGrace = 10 * time.Second

func (sc *sharedContext) observeBundledFix(ctx context.Context, files []string, fix func() error) error {
	sc.bundledFixChanges = nil
	if sc.report == nil || len(files) == 0 {
		return fix()
	}
	env := gitutil.Environ()
	before, beforeErr := takeSnapshot(ctx, sc.rootPath, env)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("before bundled fix: %w", err)
	}
	err := fix()
	if beforeErr == nil && len(sc.bundledFixFindings) > 0 {
		if after, afterErr := sc.snapshotAfterWrite(ctx, env); afterErr == nil {
			sc.bundledFixChanges = before.Diff(after)
		}
	}
	return err
}

func (sc *sharedContext) snapshotAfterWrite(ctx context.Context, env []string, paths ...string) (gitutil.Snapshot, error) {
	snapCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(snapshotGrace, cancel) })
	defer stop()
	if len(paths) == 0 {
		return takeSnapshot(snapCtx, sc.rootPath, env)
	}
	return gitutil.TakePaths(snapCtx, sc.rootPath, env, paths)
}

// stepCallback observes a completed writer's scope before a conflicting writer
// can start. The final snapshot records changes outside those scopes without
// assigning them to a tool.
func (sc *sharedContext) stepCallback(ctx context.Context, operation config.OperationType, rec *report.OperationRecord) tooling.StepCallback {
	if operation != config.OpFix || rec == nil {
		return nil
	}
	if sc.repoContext.Kind != "" && sc.repoContext.Kind != repository.KindGit {
		rec.ChangesNotObserved(report.ChangesSnapshotFailed, "change snapshots are unavailable for "+string(sc.repoContext.Kind))
		return func(step int, tasks []tooling.Task) {
			ids := make([]string, len(tasks))
			for i, task := range tasks {
				ids[i] = task.ID
			}
			rec.Step(step, ids)
		}
	}
	env := gitutil.Environ()
	snapshot := func(paths ...string) (gitutil.Snapshot, error) {
		// A snapshot after an interruption must still run — a formatter may
		// have written part of its files — but for a while only.
		return sc.snapshotAfterWrite(ctx, env, paths...)
	}
	before, err := snapshot()
	observing := err == nil
	if observing {
		rec.ObserveChanges()
	} else {
		rec.ChangesNotObserved(report.ChangesSnapshotFailed, err.Error())
	}
	scoped := false
	return func(step int, tasks []tooling.Task) {
		ids := make([]string, len(tasks))
		for i, task := range tasks {
			ids[i] = task.ID
		}
		rec.Step(step, ids)
		if !observing {
			return
		}
		if len(tasks) == 0 && !scoped {
			return
		}
		var paths []string
		if len(tasks) == 1 {
			paths = tasks[0].FixPaths(sc.rootPath)
		}
		scoped = len(paths) != 0
		after, err := snapshot(paths...)
		if err != nil {
			observing = false
			rec.ChangesNotObserved(report.ChangesSnapshotFailed, err.Error())
			return
		}
		rec.Changed(step, before.Advance(after, paths))
	}
}
