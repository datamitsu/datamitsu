package junit

import (
	"strings"
	"testing"
	"time"

	"github.com/datamitsu/datamitsu/internal/report"
)

func TestUnnamedParserSkipRemainsAttributedAndSkipped(t *testing.T) {
	const task = "schepherd:workspace:1"
	const reason = "unsupported validator profile"
	run := &report.Run{Fingerprint: "", Datamitsu: report.Producer{Version: "", Configuration: ""}, StartedAt: time.Time{}, EndedAt: time.Time{}, Selection: report.Selection{Mode: "", Dir: "", Paths: nil, Tools: nil, FileScoped: false, ExcludedTools: nil}, FailFast: false, Complete: false, Incomplete: nil, RedactedReasons: nil, Exports: nil, CI: report.CIEnvironment{Vendor: "", SHA: "", Ref: "", BaseRef: "", PRNumber: ""}, Operations: []report.Operation{{
		Success: false, Duration: 0, Skipped: nil, Cancelled: nil, ChangesObserved: false, ChangesReason: "", ChangesDetail: "", ChangesScope: nil, Changes: nil,
		Name: "lint", Ran: true,
		Tools: []report.ToolRun{{
			App: report.AppRef{Name: "", Kind: "", Version: "", OfficialURL: ""}, Parser: nil, GateActive: false, Category: "", Complete: false, Incomplete: nil, RedactedReasons: nil,
			Name: "schepherd", FailOn: "error",
			Invocations: []report.Invocation{{
				Dir: "", Scope: "", Granularity: "", Arity: "", Coverage: "", WholeUnit: false, RedactedState: 0, Success: false, FailureKind: "", Duration: 0, Extraction: "", RedactedExtraction: 0, Provenance: "", Files: nil, Findings: nil, Step: 0, Changes: nil, OutputTail: "",
				ID: task + "#1", TaskID: task, State: "ran", ExitCode: new(0),
				Skipped: []report.InputSkip{{File: "", Category: "", Reason: reason}},
			}},
		}},
	}}}
	doc, _ := decode(t, run)
	suite := doc.suite(t, "lint/schepherd")
	if suite.Skipped != 1 || suite.Failures != 0 || suite.Errors != 0 {
		t.Fatalf("parser skip was not represented as a skipped outcome: %+v", suite)
	}
	for _, result := range suite.Cases {
		if result.Skipped == nil {
			continue
		}
		if !strings.Contains(result.Name, task) || !strings.Contains(result.Skipped.Message, reason) {
			t.Fatalf("unnamed skipped input lost task or reason: %+v", result)
		}
		if result.Failure != nil || result.Error != nil {
			t.Fatalf("skipped input also reported a failure: %+v", result)
		}
		return
	}
	t.Fatal("no skipped test case was emitted")
}
