package runner

import (
	"slices"
	"strings"
	"testing"
	zerovalue_time "time"

	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/diagnostic"
	"github.com/datamitsu/datamitsu/internal/tooling"
)

// finding is one diagnostic at level, reported when it reaches failOn and
// gating when the gate was active.
func finding(level diagnostic.Severity, failOn config.Severity, active bool, message string) diagnostic.Diagnostic {
	reported := level <= diagnostic.Severity(failOn.Level())
	return diagnostic.Diagnostic{
		EndRow:    0,
		EndCol:    0,
		Source:    "",
		Code:      "",
		URL:       "",
		Baselined: false,
		Anchor:    nil,
		File:      "/w/a.txt", Row: 1, Col: 1, Severity: level, Message: message,
		Reported: reported, Gates: reported && active,
	}
}

func process(ok, active bool, failOn config.Severity, findings ...diagnostic.Diagnostic) tooling.ProcessResult {
	return tooling.ProcessResult{
		Skipped: nil, InputPartial: false, ExtractionPartial: false,
		ID:              "",
		Files:           nil,
		ExitCode:        nil,
		ParseError:      "",
		Provenance:      "",
		ParserModule:    "",
		OutputTail:      nil,
		DurationMs:      0,
		ThresholdFailed: false,
		State:           tooling.ProcessRan, Success: ok, GateActive: active, FailOn: failOn,
		Extraction: tooling.ExtractionParsedFindings, Diagnostics: findings,
	}
}

func messages(ds []diagnostic.Diagnostic) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, d.Message)
	}
	return out
}

func TestVisibleFindings(t *testing.T) {
	e := config.SeverityError
	w := config.SeverityWarning
	cases := []struct {
		name string
		proc tooling.ProcessResult
		want []string
	}{
		{
			"a failed process shows what reaches the threshold",
			process(false, true, e, finding(diagnostic.SeverityError, e, true, "err"), finding(diagnostic.SeverityWarning, e, true, "warn")),
			[]string{"err"},
		},
		{
			"a failed process none of whose findings reaches it shows them all",
			process(false, true, e, finding(diagnostic.SeverityWarning, e, true, "w1"), finding(diagnostic.SeverityInfo, e, true, "i1")),
			[]string{"w1", "i1"},
		},
		{
			"a passed process shows nothing",
			process(true, true, e, finding(diagnostic.SeverityWarning, e, true, "warn")),
			nil,
		},
		{
			"an unenforced raised threshold shows what it would have caught",
			process(true, false, w, finding(diagnostic.SeverityWarning, w, false, "warn"), finding(diagnostic.SeverityInfo, w, false, "info")),
			[]string{"warn"},
		},
		{
			"an unenforced default threshold shows nothing",
			process(true, false, e, finding(diagnostic.SeverityError, e, false, "err")),
			nil,
		},
		{
			"a process no gate saw shows what it always did",
			tooling.ProcessResult{Skipped: nil, InputPartial: false, ExtractionPartial: false, ID: "", Files: nil, ExitCode: nil, Success: false, Extraction: "", ParseError: "", Provenance: "", ParserModule: "", OutputTail: nil, DurationMs: 0, FailOn: "", GateActive: false, ThresholdFailed: false, State: tooling.ProcessRan, Diagnostics: []diagnostic.Diagnostic{{File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: 0, Source: "", Code: "", URL: "", Reported: false, Gates: false, Baselined: false, Anchor: nil, Message: "m"}}},
			[]string{"m"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := messages(visibleFindings(c.proc)); !slices.Equal(got, c.want) {
				t.Errorf("visibleFindings = %v, want %v", got, c.want)
			}
		})
	}
}

func TestLevelCountsString(t *testing.T) {
	cases := map[levelCounts]string{
		{}:            "",
		{0, 1, 0, 0}:  "1 warning",
		{0, 12, 3, 0}: "12 warnings, 3 info",
		{2, 0, 1, 5}:  "2 errors, 1 info, 5 hints",
	}
	for c, want := range cases {
		if got := c.String(); got != want {
			t.Errorf("%v.String() = %q, want %q", [4]int(c), got, want)
		}
	}
}

func frameOf(t *testing.T, result tooling.ExecutionResult) string {
	t.Helper()
	t.Setenv("CI", "true")
	group := toolExecutionGroup{
		scope:          "",
		succeededRuns:  0,
		failedRuns:     0,
		totalTime:      0,
		wallTime:       0,
		minDir:         "",
		maxDir:         "",
		wallStart:      zerovalue_time.Time{},
		wallEnd:        zerovalue_time.Time{},
		firstSeenIndex: 0,
		toolName:       result.ToolName, totalRuns: 1, minTime: -1, maxTime: -1,
		executions: []executionInstance{{relativeDir: "", result: result}},
	}
	if result.Success {
		group.succeededRuns = 1
	} else {
		group.failedRuns = 1
	}
	return captureStdout(t, func() {
		printGroupedResults([]toolExecutionGroup{group}, 10, false, nil)
		printOperationFooter([]toolExecutionGroup{group}, 0, 0, 0, 0, 0, "", 0, 0)
	})
}

// TestFramesFollowTheThreshold covers what a run prints of its findings: the
// ones at or above the threshold, with the rest counted on the tool line, at
// the end of the frame and in the footer.
func TestFramesFollowTheThreshold(t *testing.T) {
	e, w := config.SeverityError, config.SeverityWarning
	withProcesses := func(ok bool, failOn config.Severity, processes ...tooling.ProcessResult) tooling.ExecutionResult {
		r := tooling.ExecutionResult{TaskID: "", Output: "", Error: nil, Duration: 0, Command: "", WorkingDir: "", RelativeDir: "", Scope: "", Batch: false, Cancelled: false, FailureReason: 0, StartedAt: zerovalue_time.Time{}, EndedAt: zerovalue_time.Time{}, FilesNotRun: 0, UnparsedFailures: nil, CapturedStdout: "", Diagnostics: nil, ParseFailed: false, Files: nil, FileResults: nil, Cached: false, WholeUnit: false, UnitDir: "", ToolName: "tool", Success: ok, ExitCode: 1, FailOn: failOn, Processes: processes}
		for _, p := range processes {
			r.Diagnostics = append(r.Diagnostics, p.Diagnostics...)
		}
		return r
	}

	t.Run("two errors and five warnings at the default", func(t *testing.T) {
		findings := make([]diagnostic.Diagnostic, 0, 7)
		findings = append(findings, finding(diagnostic.SeverityError, e, true, "e1"), finding(diagnostic.SeverityError, e, true, "e2"))
		for range 5 {
			findings = append(findings, finding(diagnostic.SeverityWarning, e, true, "w"))
		}
		out := frameOf(t, withProcesses(false, e, process(false, true, e, findings...)))
		for _, want := range []string{"e1", "e2", "+ 5 warnings hidden (failOn=error)", "· 5 warnings", "· 5 warnings hidden"} {
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, " w\n") {
			t.Errorf("a warning below the threshold was printed:\n%s", out)
		}
	})

	t.Run("a failure with only warnings prints them all", func(t *testing.T) {
		out := frameOf(t, withProcesses(false, e, process(false, true, e,
			finding(diagnostic.SeverityWarning, e, true, "w1"), finding(diagnostic.SeverityWarning, e, true, "w2"))))
		if !strings.Contains(out, "w1") || !strings.Contains(out, "w2") || strings.Contains(out, "hidden") {
			t.Errorf("a failure without a reported finding should print all of them, hiding none:\n%s", out)
		}
	})

	t.Run("a raised threshold nobody enforced", func(t *testing.T) {
		out := frameOf(t, withProcesses(true, w, process(true, false, w,
			finding(diagnostic.SeverityWarning, w, false, "caught"), finding(diagnostic.SeverityInfo, w, false, "below"))))
		for _, want := range []string{"(failOn=warning not enforced)", "caught", "+ 1 info hidden (failOn=warning)"} {
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
		}
	})

	t.Run("the default threshold nobody enforced", func(t *testing.T) {
		out := frameOf(t, withProcesses(true, e, process(true, false, e, finding(diagnostic.SeverityError, e, false, "err"))))
		if strings.Contains(out, "┌") || strings.Contains(out, "err\n") {
			t.Errorf("a run that asked for nothing printed a frame:\n%s", out)
		}
		if !strings.Contains(out, "· 1 error") {
			t.Errorf("the finding is not counted:\n%s", out)
		}
	})

	t.Run("a pass below the threshold is counted", func(t *testing.T) {
		out := frameOf(t, withProcesses(true, e, process(true, true, e, finding(diagnostic.SeverityWarning, e, true, "w"))))
		if strings.Contains(out, "┌") || !strings.Contains(out, "· 1 warning") || !strings.Contains(out, "· 1 warning hidden") {
			t.Errorf("want no frame and the warning counted on the tool line and in the footer:\n%s", out)
		}
	})

	t.Run("--no-parse keeps the counters of a pass it prints no frame for", func(t *testing.T) {
		t.Setenv("DATAMITSU_NO_PARSE", "1")
		out := frameOf(t, withProcesses(true, e, process(true, true, e, finding(diagnostic.SeverityWarning, e, true, "w"))))
		if strings.Contains(out, "┌") || !strings.Contains(out, "· 1 warning") || !strings.Contains(out, "· 1 warning hidden") {
			t.Errorf("want no frame and the warning counted on the tool line and in the footer:\n%s", out)
		}
	})

	t.Run("a threshold failure says so", func(t *testing.T) {
		proc := process(false, true, e, finding(diagnostic.SeverityError, e, true, "err"))
		proc.ThresholdFailed = true
		result := withProcesses(false, e, proc)
		result.ExitCode = 0
		out := frameOf(t, result)
		if !strings.Contains(out, "Failed on: 1 finding at or above failOn=error") {
			t.Errorf("the frame does not name the threshold:\n%s", out)
		}
	})
}

// TestViewCountsBaselined: a finding the baseline held is counted apart from
// those below the threshold, and a passed process shows none of them.
func TestViewCountsBaselined(t *testing.T) {
	e := config.SeverityError
	held := diagnostic.Diagnostic{Col: 0, EndRow: 0, EndCol: 0, Source: "", Code: "", URL: "", Reported: false, Gates: false, Anchor: nil, File: "/w/a.txt", Row: 1, Severity: diagnostic.SeverityError, Message: "old", Baselined: true}
	proc := process(true, true, e, held, finding(diagnostic.SeverityWarning, e, true, "warn"))
	v := viewOf(tooling.ExecutionResult{ToolName: "", TaskID: "", Output: "", Error: nil, Duration: 0, Command: "", ExitCode: 0, WorkingDir: "", RelativeDir: "", Scope: "", Batch: false, Cancelled: false, FailureReason: 0, StartedAt: zerovalue_time.Time{}, EndedAt: zerovalue_time.Time{}, FilesNotRun: 0, UnparsedFailures: nil, CapturedStdout: "", Diagnostics: nil, ParseFailed: false, FailOn: "", Files: nil, FileResults: nil, Cached: false, WholeUnit: false, UnitDir: "", Success: true, Processes: []tooling.ProcessResult{proc}})
	if len(v.shown) != 0 || v.baselined != 1 || v.hidden.total() != 1 {
		t.Errorf("view = %+v, want nothing shown, one baselined and one hidden", v)
	}
	if got := formatDiagnostic(held); !strings.HasSuffix(got, "(baselined)") {
		t.Errorf("formatDiagnostic = %q, want it marked baselined", got)
	}
}
