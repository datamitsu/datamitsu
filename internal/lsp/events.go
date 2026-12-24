package lsp

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/datamitsu/datamitsu/internal/tooling"
	"github.com/datamitsu/datamitsu/internal/ui"
	"github.com/datamitsu/datamitsu/internal/uievent"
)

// formatOp names a formatting request's phase and done events.
const formatOp = "format"

// emitLog writes a human-readable notice to the JSON-L stream. The server owns
// stdout for JSON-RPC and must add no notifications there, so stderr is where an
// editor finds out what the server decided.
func emitLog(opID, level, msg string) {
	ui.Emit(uievent.Event{
		InputSkipped: 0,
		ThrottleID:   "",
		TS:           0, Status: "", Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: uievent.TypeLog, OpID: opID, Level: level, Msg: msg,
	})
}

// formatTally is what a formatting request's done event summarizes.
type formatTally struct {
	tools   map[string]struct{}
	failed  map[string]struct{}
	runs    int
	skipped int // tasks left out by the editor policy, the watchdog or a cancel
}

// addResults counts executed tasks. Cancelled ones are fail-fast noise, as in
// the runner's footer.
func (t *formatTally) addResults(groups []tooling.GroupExecutionResult) {
	for _, group := range groups {
		for _, result := range group.Results {
			if cancelled(result) {
				continue
			}
			if t.tools == nil {
				t.tools = map[string]struct{}{}
				t.failed = map[string]struct{}{}
			}
			t.runs++
			t.tools[result.ToolName] = struct{}{}
			if !result.Success {
				t.failed[result.ToolName] = struct{}{}
			}
		}
	}
}

// emitFormatDone closes a request's format phase. Like the runner's done event,
// tools and failed count distinct tools and runs counts tasks. A cancelled
// format is a fail with msg "cancelled", not a status of its own: a client that
// predates cancellation treats only done and fail as terminal.
func emitFormatDone(opID string, started time.Time, tally formatTally, err error) {
	success := err == nil && len(tally.failed) == 0
	var msg string
	if errors.Is(err, errRequestCancelled) {
		msg = errRequestCancelled.Error()
	}
	ui.Emit(uievent.Event{
		InputSkipped: 0,
		ThrottleID:   "",

		TS:              0,
		Tool:            "",
		Dir:             "",
		Name:            "",
		BytesDone:       0,
		BytesTotal:      0,
		Percent:         0,
		Index:           0,
		Total:           0,
		Level:           "",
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
		Type:            uievent.TypeDone,
		OpID:            opID,
		Status:          terminalStatus(success),
		Op:              formatOp,
		Success:         new(success),
		DurationMs:      time.Since(started).Milliseconds(),
		Msg:             msg,
		Tools:           len(tally.tools),
		Runs:            tally.runs,
		Failed:          len(tally.failed),
		Skipped:         tally.skipped,
	})
}

// leftOutNotice lists the tools the editor policy kept out of a save, each tool
// and reason once. Empty when nothing was left out.
func leftOutNotice(file string, left []leftOut) string {
	if len(left) == 0 {
		return ""
	}
	seen := make(map[leftOut]struct{}, len(left))
	parts := make([]string, 0, len(left))
	for _, l := range left {
		if _, dup := seen[l]; dup {
			continue
		}
		seen[l] = struct{}{}
		parts = append(parts, fmt.Sprintf("%s (%s)", l.Tool, l.Reason))
	}
	return fmt.Sprintf("format %s: left out by the editor policy: %s", file, strings.Join(parts, ", "))
}

// watchdogNotice explains a save the watchdog cut short and how to avoid it.
func watchdogNotice(file string, ran, total, limitMs int, notRun []tooling.TaskGroup) string {
	return fmt.Sprintf(
		"format %s: stopped after %d of %d tool groups: the %dms format timeout elapsed; did not run: %s. "+
			"Raise datamitsu.format.timeoutMs / DATAMITSU_LSP_FORMAT_TIMEOUT_MS, or narrow format.widenTo",
		file, ran, total, limitMs, strings.Join(groupTools(notRun), ", "))
}

// cancelNotice says how far a cancelled save got. Every group that started ran
// to completion: a running tool is never interrupted.
func cancelNotice(file string, ran, total int, notRun []tooling.TaskGroup) string {
	switch {
	case ran == 0:
		return fmt.Sprintf("format %s: cancelled before any tool ran", file)
	case len(notRun) == 0:
		return fmt.Sprintf("format %s: cancelled after %d of %d tool groups; every group ran", file, ran, total)
	}
	return fmt.Sprintf("format %s: cancelled after %d of %d tool groups; did not run: %s",
		file, ran, total, strings.Join(groupTools(notRun), ", "))
}

func groupTools(groups []tooling.TaskGroup) []string {
	seen := map[string]struct{}{}
	var names []string
	for _, group := range groups {
		for _, task := range group.Tasks {
			if _, dup := seen[task.ToolName]; !dup {
				seen[task.ToolName] = struct{}{}
				names = append(names, task.ToolName)
			}
		}
	}
	return names
}

func countTasks(groups []tooling.TaskGroup) int {
	n := 0
	for _, group := range groups {
		n += len(group.Tasks)
	}
	return n
}

// toolRunOpID correlates a task's tool_run and error events with its request,
// in the runner's <op>:<task id> shape; a task ID is <tool>:<dir>:<seq>.
func toolRunOpID(opID, taskID string) string {
	return opID + ":" + taskID
}

func terminalStatus(success bool) string {
	if success {
		return uievent.StatusDone
	}
	return uievent.StatusFail
}

func cancelled(result tooling.ExecutionResult) bool {
	return result.Cancelled || result.FailureReason == tooling.FailureReasonCancelled
}

const maxErrorOutput = 4 << 10

// resultErrorMessage is the underlying error when there is one, otherwise the
// exit code — as on the runner's error events — followed by the tail of the
// tool's output: an editor has no terminal, so this is the only place a user
// can see why a formatter failed.
func resultErrorMessage(result tooling.ExecutionResult) string {
	msg := fmt.Sprintf("exited with code %d", result.ExitCode)
	if result.Error != nil {
		msg = result.Error.Error()
	}
	out := strings.TrimSpace(result.Output)
	if out == "" {
		return msg
	}
	if len(out) > maxErrorOutput {
		cut := len(out) - maxErrorOutput
		for cut < len(out) && !utf8.RuneStart(out[cut]) {
			cut++
		}
		out = "…" + out[cut:]
	}
	return msg + "\n" + out
}
