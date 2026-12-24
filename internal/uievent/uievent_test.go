package uievent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

// A sink keeps the first write error for the command to report; emitting goes
// on without panicking.
func TestJSONLSinkRecordsTheFirstWriteError(t *testing.T) {
	first := errors.New("no space left on device")
	s := NewJSONLSink(failingWriter{first})
	if s.Failed() != nil {
		t.Fatal("a sink that wrote nothing has failed")
	}
	s.Emit(Event{
		InputSkipped: 0,
		ThrottleID:   "",
		TS:           0, Status: "", Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Msg: "", Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeHello, OpID: "stream",
	})
	s.Emit(Event{
		InputSkipped: 0,
		ThrottleID:   "",
		TS:           0, Status: "", Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Msg: "", Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeLog, OpID: "log-1",
	})
	if err := s.Failed(); !errors.Is(err, first) {
		t.Errorf("Failed() = %v, want %v", err, first)
	}
}

func TestTypesListsTheStreamVocabulary(t *testing.T) {
	seen := map[Type]bool{}
	for _, typ := range Types() {
		if seen[typ] {
			t.Errorf("%s listed twice", typ)
		}
		seen[typ] = true
	}
	for _, want := range []Type{TypeHello, TypeDiagnostic, TypeReport, TypeToolRun} {
		if !seen[want] {
			t.Errorf("Types() lacks %s", want)
		}
	}
}

func TestNextOpIDUniqueAndPrefixed(t *testing.T) {
	a := NextOpID("run")
	b := NextOpID("run")
	if a == b {
		t.Fatalf("NextOpID returned duplicate ids: %q", a)
	}
	for _, id := range []string{a, b} {
		if !strings.HasPrefix(id, "run-") {
			t.Errorf("id %q missing prefix", id)
		}
	}
}

// decodeLines parses every line written to buf as a JSON object, failing if any
// line is not valid JSON or is missing the mandatory type/op_id fields.
func decodeLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	sc := bufio.NewScanner(buf)
	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("line is not valid JSON: %q: %v", line, err)
		}
		if _, ok := m["type"]; !ok {
			t.Errorf("line missing mandatory type: %q", line)
		}
		if _, ok := m["op_id"]; !ok {
			t.Errorf("line missing mandatory op_id: %q", line)
		}
		out = append(out, m)
	}
	return out
}

func TestJSONLSinkEmitsValidTypedLines(t *testing.T) {
	var buf bytes.Buffer
	s := NewJSONLSink(&buf)

	s.Emit(Event{
		InputSkipped: 0,
		ThrottleID:   "",
		TS:           0, Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Msg: "", Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypePhase, OpID: "run-1", Status: StatusStart, Op: "lint",
	})
	s.Emit(Event{
		InputSkipped: 0,
		ThrottleID:   "",
		TS:           0, Op: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, DurationMs: 0, Msg: "", Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeToolRun, OpID: "run-1:eslint:.", Status: StatusDone, Tool: "eslint", Success: new(true),
	})
	s.Emit(Event{
		InputSkipped: 0,
		ThrottleID:   "",
		TS:           0, Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Msg: "", Level: "", Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeDone, OpID: "run-1", Status: StatusDone, Op: "lint", Tools: 1, Runs: 1,
	})

	lines := decodeLines(t, &buf)
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3", len(lines))
	}
	// ts is stamped by the sink on every line.
	for _, m := range lines {
		if _, ok := m["ts"]; !ok {
			t.Errorf("line missing ts: %v", m)
		}
	}
	// Success:true must round-trip (pointer field, not dropped).
	if lines[1]["success"] != true {
		t.Errorf("success = %v, want true", lines[1]["success"])
	}
}

func TestJSONLSinkThrottlesProgressPerOp(t *testing.T) {
	var buf bytes.Buffer
	s := NewJSONLSink(&buf)

	base := time.Unix(1700000000, 0)
	clock := base
	s.nowFn = func() time.Time { return clock }

	emitProgress := func(op string) {
		s.Emit(Event{
			InputSkipped: 0,
			ThrottleID:   "",
			TS:           0, Op: "", Tool: "", Dir: "", BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Msg: "", Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeDownload, OpID: op, Status: StatusProgress, Name: "x", BytesDone: 1,
		})
	}

	// First progress for dl-1 passes; a second within the interval is dropped.
	emitProgress("dl-1")
	clock = base.Add(10 * time.Millisecond)
	emitProgress("dl-1")
	// A different op_id is NOT throttled by dl-1's clock.
	emitProgress("dl-2")
	// After the interval elapses, dl-1 passes again.
	clock = base.Add(150 * time.Millisecond)
	emitProgress("dl-1")
	// A terminal (done) event is never throttled, even immediately after.
	s.Emit(Event{
		InputSkipped: 0,
		ThrottleID:   "",
		TS:           0, Op: "", Tool: "", Dir: "", BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Msg: "", Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeDownload, OpID: "dl-1", Status: StatusDone, Name: "x", BytesDone: 2,
	})

	lines := decodeLines(t, &buf)
	// Expect: dl-1 progress, dl-2 progress, dl-1 progress (post-interval), dl-1 done
	// = 4 lines (the 10ms-later dl-1 progress is dropped).
	if len(lines) != 4 {
		t.Fatalf("got %d lines, want 4: %v", len(lines), lines)
	}
}

func TestJSONLSinkPreservesFirstSampleAfterDownloadRestart(t *testing.T) {
	var buf bytes.Buffer
	s := NewJSONLSink(&buf)
	s.nowFn = func() time.Time { return time.Unix(100, 0) }
	e := Event{
		InputSkipped:    0,
		TS:              0,
		Op:              "",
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
		Type:            TypeDownload, Status: StatusProgress, OpID: "masked", ThrottleID: "original",
	}
	for _, done := range []int64{0, 16, 0, 32} {
		e.BytesDone = done
		s.Emit(e)
	}
	lines := decodeLines(t, &buf)
	if len(lines) != 4 || lines[1]["bytes_done"] != float64(16) || lines[3]["bytes_done"] != float64(32) {
		t.Fatalf("download restart lost its first byte sample: %v", lines)
	}
}

func TestJSONLSinkDoesNotThrottlePhaseOrToolRun(t *testing.T) {
	var buf bytes.Buffer
	s := NewJSONLSink(&buf)
	clock := time.Unix(1700000000, 0)
	s.nowFn = func() time.Time { return clock } // frozen clock

	// All low-frequency event types fire back-to-back at the same instant and
	// must all survive (only download/chunk progress is throttled).
	s.Emit(Event{
		InputSkipped: 0,
		ThrottleID:   "",
		TS:           0, Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Msg: "", Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypePhase, OpID: "run-1", Status: StatusStart,
	})
	s.Emit(Event{
		InputSkipped: 0,
		ThrottleID:   "",
		TS:           0, Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Msg: "", Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeToolRun, OpID: "run-1:a:.", Status: StatusStart,
	})
	s.Emit(Event{
		InputSkipped: 0,
		ThrottleID:   "",
		TS:           0, Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Msg: "", Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeToolRun, OpID: "run-1:a:.", Status: StatusDone,
	})
	s.Emit(Event{
		InputSkipped: 0,
		ThrottleID:   "",
		TS:           0, Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Msg: "", Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeInstall, OpID: "inst-1", Status: StatusStart,
	})
	s.Emit(Event{
		InputSkipped: 0,
		ThrottleID:   "",
		TS:           0, Status: "", Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeError, OpID: "run-1:a:.", Msg: "boom",
	})

	if lines := decodeLines(t, &buf); len(lines) != 5 {
		t.Fatalf("got %d lines, want 5", len(lines))
	}
}

// A done event carries cancelled only when it is set, and then even at zero:
// a pointer is what lets a summary say "nothing was cancelled" explicitly.
func TestJSONLSinkCancelledCounter(t *testing.T) {
	tests := []struct {
		name      string
		cancelled *int
		want      any // nil = key absent
	}{
		{"unset", nil, nil},
		{"zero", new(0), json.Number("0")},
		{"two", new(2), json.Number("2")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			NewJSONLSink(&buf).Emit(Event{
				InputSkipped: 0,
				ThrottleID:   "",
				TS:           0, Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Msg: "", Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeDone, OpID: "run-1", Status: StatusFail, Cancelled: tt.cancelled,
			})
			dec := json.NewDecoder(&buf)
			dec.UseNumber()
			var m map[string]any
			if err := dec.Decode(&m); err != nil {
				t.Fatal(err)
			}
			got, present := m["cancelled"]
			if tt.want == nil {
				if present {
					t.Errorf("cancelled = %v, want the key absent", got)
				}
				return
			}
			if got != tt.want {
				t.Errorf("cancelled = %v, want %v", got, tt.want)
			}
		})
	}
}

// A log event carries its level so a consumer can route a warning differently
// from a record; every other event leaves the field off the wire.
func TestJSONLSinkLogLevel(t *testing.T) {
	tests := []struct {
		name  string
		event Event
		want  any // nil = key absent
	}{
		{"debug log", Event{
			InputSkipped: 0,
			ThrottleID:   "",
			TS:           0, Status: "", Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeLog, OpID: "log-1", Level: LevelDebug, Msg: "detail",
		}, "debug"},
		{"info log", Event{
			InputSkipped: 0,
			ThrottleID:   "",
			TS:           0, Status: "", Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeLog, OpID: "lsp-1", Level: LevelInfo, Msg: "policy",
		}, "info"},
		{"warn log", Event{
			InputSkipped: 0,
			ThrottleID:   "",
			TS:           0, Status: "", Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeLog, OpID: "lsp-2", Level: LevelWarn, Msg: "timeout",
		}, "warn"},
		{"error log", Event{
			InputSkipped: 0,
			ThrottleID:   "",
			TS:           0, Status: "", Op: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeLog, OpID: "log-2", Level: LevelError, Msg: "failed",
		}, "error"},
		{"non-log event omits level", Event{
			InputSkipped: 0,
			ThrottleID:   "",
			TS:           0, Status: "", Tool: "", Dir: "", Name: "", BytesDone: 0, BytesTotal: 0, Percent: 0, Index: 0, Total: 0, Success: nil, DurationMs: 0, Msg: "", Level: "", Tools: 0, Runs: 0, Failed: 0, Skipped: 0, Cancelled: nil, Complete: nil, Format: "", Path: "", File: "", Row: 0, Col: 0, EndRow: 0, EndCol: 0, Severity: "", Code: "", Source: "", Fingerprint: "", Provenance: "", Reported: nil, Gates: nil, Baselined: false, FindingsError: nil, FindingsWarning: nil, FindingsInfo: nil, FindingsHint: nil, Cached: nil, Schema: "", Events: "", Annotations: "", Type: TypeDone, OpID: "fmt-1", Op: "format",
		}, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			NewJSONLSink(&buf).Emit(tt.event)

			lines := decodeLines(t, &buf)
			if len(lines) != 1 {
				t.Fatalf("got %d lines, want 1", len(lines))
			}
			got, present := lines[0]["level"]
			if tt.want == nil {
				if present {
					t.Errorf("level = %v, want the key absent", got)
				}
				return
			}
			if got != tt.want {
				t.Errorf("level = %v, want %v", got, tt.want)
			}
			if lines[0]["type"] != string(TypeLog) {
				t.Errorf("type = %v, want %q", lines[0]["type"], TypeLog)
			}
		})
	}
}
