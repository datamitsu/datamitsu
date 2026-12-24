package markdown

import (
	"bytes"
	"strings"
	"testing"

	"github.com/datamitsu/datamitsu/internal/report"
)

func TestParserSkippedInputRetainsItsFileAndReason(t *testing.T) {
	const file = "configuration.json"
	const reason = "unsupported validator profile"
	const category = "draft-profile"
	var run report.Run
	run.Operations = []report.Operation{{
		Success: false, Duration: 0, Skipped: nil, Cancelled: nil, ChangesObserved: false, ChangesReason: "", ChangesDetail: "", ChangesScope: nil, Changes: nil,
		Name: "lint", Ran: true,
		Tools: []report.ToolRun{{App: report.AppRef{Name: "", Kind: "", Version: "", OfficialURL: ""}, Parser: nil, FailOn: "", GateActive: false, Category: "", Complete: false, Incomplete: nil, RedactedReasons: nil, Name: "schepherd", Invocations: []report.Invocation{{
			ID: "", TaskID: "", Dir: "", Scope: "", Granularity: "", Arity: "", Coverage: "", WholeUnit: false, RedactedState: 0, Success: false, FailureKind: "", Duration: 0, Extraction: "", RedactedExtraction: 0, Provenance: "", Files: nil, Findings: nil, Step: 0, Changes: nil, OutputTail: "",
			State: "ran", ExitCode: new(0),
			Skipped: []report.InputSkip{{File: file, Reason: reason, Category: category}},
		}}}},
	}}
	var output bytes.Buffer
	if err := (Renderer{}).Render(&output, &run, nil); err != nil {
		t.Fatal(err)
	}
	for _, detail := range []string{file, reason, category} {
		if !strings.Contains(output.String(), detail) {
			t.Errorf("skipped input lost %q in Markdown: %s", detail, output.String())
		}
	}
}
