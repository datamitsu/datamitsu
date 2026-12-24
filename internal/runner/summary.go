package runner

import (
	"fmt"
	"slices"
	"strings"

	clr "github.com/datamitsu/datamitsu/internal/color"
	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/ui"
	"github.com/datamitsu/datamitsu/internal/uievent"
)

// opSummary is what one operation of a run reported once it ran: the numbers
// of its footer and of its done event. An operation that never reached its
// tools — fail-fast stopped the run before it, or its setup failed — has none.
type opSummary struct {
	op         config.OperationType
	tools      int
	runs       int
	failed     int
	skipped    int
	inputSkips int
	cancelled  int
	// partial counts the tasks that failed with files fail-fast left unrun.
	partial    int
	incomplete bool
	unstarted  bool
	// durationMs is the operation's execution time, the "done in" of its footer.
	durationMs int64
}

func (sc *sharedContext) recordOp(s opSummary) {
	sc.summaries = append(sc.summaries, s)
}

func (sc *sharedContext) summaryOf(op config.OperationType) (opSummary, bool) {
	i := slices.IndexFunc(sc.summaries, func(s opSummary) bool { return s.op == op })
	if i < 0 {
		return opSummary{
			inputSkips: 0,
			incomplete: false,
			unstarted:  false,
			op:         "", tools: 0, runs: 0, failed: 0, skipped: 0, cancelled: 0, partial: 0, durationMs: 0,
		}, false
	}
	return sc.summaries[i], true
}

func commandName(operations []config.OperationType) string {
	if len(operations) > 1 {
		return "check"
	}
	if len(operations) == 1 {
		return string(operations[0])
	}
	return ""
}

// printRunClosing prints check's closing rule: the wall clock of the whole
// command, each operation's execution time — or that it did not run — and the
// rest as setup (config load, walk, bundled checks, planning, installs, parser
// prewarm).
func (sc *sharedContext) printRunClosing(command string, operations []config.OperationType, elapsedMs int64) {
	if ui.Quiet() {
		return
	}
	parts := []string{command, "done in " + ui.FormatDurationShort(elapsedMs)}
	setup := elapsedMs
	for _, op := range operations {
		s, ran := sc.summaryOf(op)
		if !ran || s.unstarted {
			parts = append(parts, string(op)+" not run")
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %s", op, ui.FormatDurationShort(s.durationMs)))
		if s.inputSkips > 0 {
			parts = append(parts, fmt.Sprintf("%s %d input skips", op, s.inputSkips))
		}
		setup -= s.durationMs
	}
	parts = append(parts, "setup "+ui.FormatDurationShort(max(setup, 0)))

	rest := " · " + strings.Join(parts[1:], " · ")
	if sc.opts.Output == OutputAgent {
		fmt.Println(parts[0] + rest)
		return
	}
	fmt.Println()
	fmt.Println(ui.RuleLine("┗", parts[0]+rest, clr.Bold(parts[0])+rest))
}

// emitRunDone writes the run-level done event: the sums over the operations
// that ran, the command's wall clock, and whether the run was complete — every
// planned operation ran, no task was cancelled or left unstarted, and no task
// stopped at a failing file with files left to run. Its op_id starts with
// "cmd-", an operation's with "run-".
func (sc *sharedContext) emitRunDone(command string, operations []config.OperationType, elapsedMs int64, success bool) {
	var total opSummary
	complete := true
	for _, op := range operations {
		s, ran := sc.summaryOf(op)
		if !ran {
			complete = false
			continue
		}
		total.tools += s.tools
		complete = complete && !s.incomplete
		total.runs += s.runs
		total.failed += s.failed
		total.skipped += s.skipped
		total.inputSkips += s.inputSkips
		total.cancelled += s.cancelled
		total.partial += s.partial
	}
	if total.cancelled > 0 || total.partial > 0 || total.inputSkips > 0 {
		complete = false
	}
	ui.Emit(uievent.Event{
		ThrottleID: "",

		TS:              0,
		Tool:            "",
		Dir:             "",
		Name:            "",
		BytesDone:       0,
		BytesTotal:      0,
		Percent:         0,
		Index:           0,
		Total:           0,
		Msg:             "",
		Level:           "",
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
		Type:            uievent.TypeDone,
		OpID:            uievent.NextOpID("cmd"),
		Status:          doneStatus(success),
		Op:              command,
		Success:         new(success),
		DurationMs:      elapsedMs,
		Tools:           total.tools,
		Runs:            total.runs,
		Failed:          total.failed,
		Skipped:         total.skipped,
		InputSkipped:    total.inputSkips,
		Cancelled:       new(total.cancelled),
		Complete:        new(complete),
	})
}
