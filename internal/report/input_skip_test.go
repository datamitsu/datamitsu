package report

import (
	"slices"
	"testing"
	"time"

	"github.com/datamitsu/datamitsu/internal/tooling"
)

func TestAccumulatorDoesNotDeclareSkippedInputComplete(t *testing.T) {
	task := perFileTask("hadolint::1", "settings.yaml")
	processID := task.ID + "#1"
	accumulator := NewAccumulator(testOptions())
	operation := accumulator.BeginOperation("lint", &tooling.ExecutionPlan{ConfigName: "", FailOn: "", Skipped: nil, Groups: []tooling.TaskGroup{{Priority: 0, Tasks: []tooling.Task{task}}}}, nil)
	operation.AddTask(tooling.ExecutionResult{
		Output: "", Error: nil, Duration: 0, Command: "", ExitCode: 0, WorkingDir: "", RelativeDir: "", Scope: "", Batch: false, Cancelled: false, FailureReason: 0, StartedAt: time.Time{}, EndedAt: time.Time{}, FilesNotRun: 0, UnparsedFailures: nil, CapturedStdout: "", Diagnostics: nil, ParseFailed: false, FailOn: "", Cached: false, WholeUnit: false, UnitDir: "",
		ToolName: task.ToolName, TaskID: task.ID, Success: true, Files: task.Files,
		Processes: []tooling.ProcessResult{{
			ParseError: "", Provenance: "", ParserModule: "", OutputTail: nil, Diagnostics: nil, InputPartial: false, ExtractionPartial: false, DurationMs: 0, FailOn: "", GateActive: false, ThresholdFailed: false,
			ID: processID, Files: task.Files, State: tooling.ProcessRan, ExitCode: new(0), Success: true,
			Extraction: tooling.ExtractionParsedClean,
			Skipped:    []tooling.InputSkip{{File: abs("settings.yaml"), Reason: "unsupported schema", Category: "compatibility"}},
		}},
		FileResults: []tooling.FileResult{{Edits: nil, Patch: "", File: abs("settings.yaml"), State: tooling.FileRan, ProcessID: processID, ExitCode: new(0), Success: true}},
	})
	operation.End(true, 1)
	run := accumulator.Build(BuildInfo{Version: "", Configuration: "", StartedAt: time.Time{}, EndedAt: time.Time{}, FailFast: false, Exports: nil, CI: CIEnvironment{Vendor: "", SHA: "", Ref: "", BaseRef: "", PRNumber: ""}, Selection: Selection{Dir: "", Paths: nil, Tools: nil, FileScoped: false, ExcludedTools: nil, Mode: "all"}})
	tool := run.Operations[0].Tools[0]
	if run.Complete || tool.Complete || !slices.Contains(tool.Incomplete, ReasonInputSkipped) {
		t.Fatalf("a successful process concealed its skipped input: %+v", run)
	}
	invocation := tool.Invocations[0]
	if len(invocation.Skipped) != 1 {
		t.Fatalf("skipped input was lost: %+v", invocation)
	}
	if got := invocation.Skipped[0]; got.File != "settings.yaml" || got.Reason != "unsupported schema" || got.Category != "compatibility" {
		t.Fatalf("skipped input lost project-relative attribution: %+v", got)
	}
}
