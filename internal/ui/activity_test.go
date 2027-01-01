package ui

import (
	"bytes"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	clr "github.com/datamitsu/datamitsu/internal/color"
	"github.com/datamitsu/datamitsu/internal/term"
	"github.com/mattn/go-runewidth"
	terminal "github.com/vbauerster/cupwriter"
	"github.com/vbauerster/mpb/v8"
)

type failFirstWrite struct {
	calls  int
	output bytes.Buffer
}

func (w *failFirstWrite) Write(p []byte) (int, error) {
	w.calls++
	if w.calls == 1 {
		return 0, errors.New("temporary write failure")
	}
	return w.output.Write(p)
}

type partialFailWriter struct {
	calls  int
	output bytes.Buffer
}

func (w *partialFailWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls == 1 {
		written := min(2, len(p))
		_, _ = w.output.Write(p[:written])
		return written, errors.New("temporary partial write")
	}
	return w.output.Write(p)
}

func TestLiveTerminalDrainsRedirectedRowsOnce(t *testing.T) {
	var output bytes.Buffer
	writer := &liveTerminal{
		Writer: terminal.New(&output, false), out: &output, vt: false,
		cursorHidden: false, unboundedRows: false, restoreMode: nil,
		flushNative: nil, isTerminal: func() bool { return false }, frameLines: 0,
		pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil,
		getTermSize: func() (int, int, error) {
			t.Fatal("redirected output must not query terminal dimensions")
			return 0, 0, errors.New("not a terminal")
		},
	}
	if _, err := writer.Write([]byte("diagnostic\n")); err != nil {
		t.Fatal(err)
	}
	for _, row := range []string{"header\n", "active tool\n"} {
		if _, err := writer.ReadFrom(strings.NewReader(row)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Flush(99); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "diagnostic\nheader\nactive tool\n"; got != want {
		t.Fatalf("redirected output = %q, want %q", got, want)
	}
	if _, err := writer.Write([]byte("next diagnostic\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(99); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	if got, want := output.String(), "diagnostic\nheader\nactive tool\nnext diagnostic\n"; got != want {
		t.Fatalf("redirected output repeated rows or diagnostics: got %q, want %q", got, want)
	}
}

func TestLiveTerminalReplaysRedirectedDiagnosticAfterPartialWrite(t *testing.T) {
	output := &partialFailWriter{calls: 0, output: bytes.Buffer{}}
	writer := &liveTerminal{
		Writer: terminal.New(output, false), out: output, vt: false,
		cursorHidden: false, unboundedRows: false, restoreMode: nil,
		flushNative: nil, isTerminal: func() bool { return false }, frameLines: 0,
		pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil,
		getTermSize: nil,
	}
	if _, err := writer.Write([]byte("diagnostic\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ReadFrom(strings.NewReader("stale live row\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(1); err == nil {
		t.Fatal("Flush succeeded after a partial output failure")
	}
	if got := output.output.String(); got != "di" {
		t.Fatalf("partial output = %q, want %q", got, "di")
	}
	writer.Close()
	writer.Close()
	if got, want := output.output.String(), "diagnostic\n"; got != want {
		t.Fatalf("redirected diagnostic replay lost or repeated bytes: got %q, want %q", got, want)
	}
}

func TestLiveTerminalSeparatesProgressHeightFromViewport(t *testing.T) {
	var output bytes.Buffer
	writer := &liveTerminal{
		Writer: terminal.New(&output, false), out: &output, vt: true,
		cursorHidden: false, unboundedRows: true, restoreMode: nil,
		flushNative: nil, isTerminal: func() bool { return true }, frameLines: 0,
		pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil,
		getTermSize: func() (int, int, error) { return 80, 3, nil },
	}
	writer.flushNative = func(lines int) error {
		if lines > 2 {
			t.Fatalf("frame would rewind beyond the viewport: %d rows", lines)
		}
		_, _ = output.Write(writer.Bytes())
		writer.Reset()
		return nil
	}
	width, height, err := writer.GetTermSize()
	if err != nil || width != 80 || height != math.MaxInt {
		t.Fatalf("progress dimensions = %dx%d, %v; want 80xMaxInt", width, height, err)
	}
	if _, err := writer.ReadFrom(strings.NewReader("header\nfirst tool\nhidden tool\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(99); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	want := "\x1b[?25l"
	want += "header\nfirst tool\n\x1b[J\x1b[?25h"
	if got := output.String(); got != want {
		t.Fatalf("physical viewport clipping or cursor cleanup failed: got %q, want %q", got, want)
	}
}

func TestLiveTerminalRetriesCursorShow(t *testing.T) {
	output := &failFirstWrite{calls: 0, output: bytes.Buffer{}}
	writer := &liveTerminal{
		Writer:        terminal.New(output, false),
		out:           output,
		vt:            true,
		cursorHidden:  true,
		isTerminal:    func() bool { return true },
		flushNative:   func(int) error { return nil },
		unboundedRows: false, restoreMode: nil, frameLines: 0, pendingRows: nil,
		pendingPermanent: nil, permanentWrites: nil, flushErr: nil, getTermSize: nil,
	}
	restored := false
	writer.restoreMode = func() {
		restored = true
		_, _ = output.output.WriteString("mode-restored")
	}
	writer.Close()
	want := string(rune(27)) + "[?25h" + "mode-restored"
	if output.calls != 2 || output.output.String() != want || writer.cursorHidden || !restored {
		t.Fatalf("cursor restore = %q after %d writes, hidden=%t", output.output.String(), output.calls, writer.cursorHidden)
	}
}

func TestLiveTerminalCountsOnlyTransientRows(t *testing.T) {
	var output bytes.Buffer
	writer := &liveTerminal{
		Writer:       terminal.New(&output, false),
		out:          &output,
		vt:           false,
		isTerminal:   func() bool { return true },
		getTermSize:  func() (int, int, error) { return 104, 14, nil },
		cursorHidden: false, unboundedRows: false, restoreMode: nil, flushNative: nil,
		frameLines: 0, pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil,
	}
	var rewinds []int
	writer.flushNative = func(lines int) error {
		rewinds = append(rewinds, lines)
		_, _ = output.Write(writer.Bytes())
		writer.Reset()
		return nil
	}
	newline := string(rune(10))
	for _, frame := range []struct{ message, row string }{
		{"first completed" + newline, "second active" + newline},
		{"second completed" + newline, "third active" + newline},
	} {
		if _, err := writer.Write([]byte(frame.message)); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.ReadFrom(strings.NewReader(frame.row)); err != nil {
			t.Fatal(err)
		}
		if err := writer.Flush(99); err != nil {
			t.Fatal(err)
		}
	}
	if len(rewinds) != 2 || rewinds[0] != 1 || rewinds[1] != 1 {
		t.Fatalf("native rewind counts = %v, want [1 1]", rewinds)
	}
	want := "first completed" + newline + "second active" + newline + "second completed" + newline + "third active" + newline
	if got := output.String(); got != want {
		t.Fatalf("permanent lines were lost or counted as live rows: %q", got)
	}
}

func TestLiveTerminalReservesViewportForPermanentOutput(t *testing.T) {
	var output bytes.Buffer
	writer := &liveTerminal{
		Writer:      terminal.New(&output, false),
		out:         &output,
		isTerminal:  func() bool { return true },
		getTermSize: func() (int, int, error) { return 80, 4, nil },
		vt:          false, cursorHidden: false, unboundedRows: false, restoreMode: nil, flushNative: nil,
		frameLines: 0, pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil,
	}
	var rewinds []int
	writer.flushNative = func(lines int) error {
		rewinds = append(rewinds, lines)
		_, _ = output.Write(writer.Bytes())
		writer.Reset()
		return nil
	}
	newline := string(rune(10))
	if _, err := writer.Write([]byte("permanent" + newline)); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ReadFrom(strings.NewReader("activity header" + newline + "first row" + newline + "second row" + newline)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(99); err != nil {
		t.Fatal(err)
	}
	if len(rewinds) != 1 || rewinds[0] != 2 {
		t.Fatalf("rewind counts = %v, want 2 transient rows", rewinds)
	}
	if got, want := output.String(), "permanent"+newline+"activity header"+newline+"first row"+newline; got != want {
		t.Fatalf("frame exceeded the viewport or lost permanent output: got %q, want %q", got, want)
	}
}

func TestLiveTerminalReservesWrappedPermanentRows(t *testing.T) {
	var output bytes.Buffer
	writer := &liveTerminal{
		Writer:      terminal.New(&output, false),
		out:         &output,
		isTerminal:  func() bool { return true },
		getTermSize: func() (int, int, error) { return 80, 4, nil },
		vt:          false, cursorHidden: false, unboundedRows: false, restoreMode: nil, flushNative: nil,
		frameLines: 0, pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil,
	}
	var rewind int
	writer.flushNative = func(lines int) error {
		rewind = lines
		_, _ = output.Write(writer.Bytes())
		writer.Reset()
		return nil
	}
	newline := string(rune(10))
	if _, err := writer.Write([]byte(strings.Repeat("x", 81) + newline)); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ReadFrom(strings.NewReader("header" + newline + "first" + newline + "second" + newline)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(99); err != nil {
		t.Fatal(err)
	}
	if rewind != 1 || !strings.Contains(output.String(), "header"+newline) || strings.Contains(output.String(), "first") {
		t.Fatalf("wrapped permanent output exceeded the viewport: rewind=%d output=%q", rewind, output.String())
	}
}

func TestLiveWrappedRowsHonorsWideCellsAndTabMargins(t *testing.T) {
	for _, test := range []struct {
		name string
		text string
		want int
	}{
		{name: "double-width glyphs", text: "aaaa界界界", want: 3},
		{name: "tab at right margin", text: "1234" + string(rune(9)) + "X", want: 2},
		{name: "exact right margin", text: "12345", want: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := liveWrappedRows([]byte(test.text), 5); got != test.want {
				t.Fatalf("liveWrappedRows(%q, 5) = %d, want %d", test.text, got, test.want)
			}
		})
	}
}

func TestLiveTerminalIgnoresQueuedCursorControlInHeightBudget(t *testing.T) {
	var output bytes.Buffer
	writer := &liveTerminal{
		Writer:      terminal.New(&output, false),
		out:         &output,
		isTerminal:  func() bool { return true },
		getTermSize: func() (int, int, error) { return 80, 4, nil },
		vt:          false, cursorHidden: false, unboundedRows: false, restoreMode: nil, flushNative: nil,
		frameLines: 0, pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil,
	}
	var rewind int
	writer.flushNative = func(lines int) error {
		rewind = lines
		_, _ = output.Write(writer.Bytes())
		writer.Reset()
		return nil
	}
	control := string(rune(27)) + "[1A" + string(rune(27)) + "[J"
	if _, err := writer.Writer.Write([]byte(control)); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte("permanent" + string(rune(10)))); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ReadFrom(strings.NewReader("header" + string(rune(10)) + "first" + string(rune(10)) + "second" + string(rune(10)))); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(99); err != nil {
		t.Fatal(err)
	}
	if rewind != 2 || !strings.Contains(output.String(), "first"+string(rune(10))) || strings.Contains(output.String(), "second") {
		t.Fatalf("queued control bytes consumed the physical row budget: rewind=%d output=%q", rewind, output.String())
	}
}

func TestLiveTerminalRewindsBeforeCursorRestore(t *testing.T) {
	var output bytes.Buffer
	writer := &liveTerminal{
		Writer:        terminal.New(&output, false),
		out:           &output,
		vt:            true,
		cursorHidden:  true,
		isTerminal:    func() bool { return true },
		unboundedRows: false, restoreMode: nil, flushNative: nil, frameLines: 0,
		pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil, getTermSize: nil,
	}
	flushes := 0
	writer.flushNative = func(lines int) error {
		flushes++
		if lines != 0 || (flushes == 1 && writer.Len() != 0) || (flushes == 2 && writer.Len() == 0) {
			t.Fatalf("native flush = %d lines with %d buffered bytes on call %d", lines, writer.Len(), flushes)
		}
		_, _ = output.WriteString("native-flush")
		writer.Reset()
		return nil
	}
	want := "native-flush" + string(rune(27)) + "[J" + string(rune(27)) + "[?25h"
	if err := writer.Flush(0); err != nil {
		t.Fatal(err)
	}
	if output.String() != want || flushes != 1 {
		t.Fatalf("empty flush = %q with %d native calls, want %q and one call", output.String(), flushes, want)
	}
	output.Reset()
	writer.cursorHidden = true
	control := string(rune(27)) + "[1A" + string(rune(27)) + "[J"
	if _, err := writer.Writer.Write([]byte(control)); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	if output.String() != want || flushes != 2 {
		t.Fatalf("close = %q with %d native calls, want %q and two calls", output.String(), flushes, want)
	}
}

func TestLiveTerminalClearsAfterSizeError(t *testing.T) {
	var output bytes.Buffer
	writer := &liveTerminal{
		Writer:        terminal.New(&output, false),
		out:           &output,
		vt:            true,
		cursorHidden:  true,
		isTerminal:    func() bool { return true },
		getTermSize:   func() (int, int, error) { return 80, 4, nil },
		unboundedRows: false, restoreMode: nil, flushNative: nil, frameLines: 0,
		pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil,
	}
	flushes := 0
	writer.flushNative = func(lines int) error {
		flushes++
		if flushes == 1 {
			if lines != 1 {
				t.Fatalf("initial rewind = %d, want one row", lines)
			}
			_, _ = output.Write(writer.Bytes())
			writer.Reset()
			_, _ = writer.Writer.Write([]byte("queued-rewind"))
			return nil
		}
		if lines != 0 {
			t.Fatalf("cleanup rewind = %d, want zero after reset", lines)
		}
		_, _ = output.Write(writer.Bytes())
		writer.Reset()
		return nil
	}
	if _, err := writer.ReadFrom(strings.NewReader("previous frame" + string(rune(10)))); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(1); err != nil {
		t.Fatal(err)
	}
	writer.getTermSize = func() (int, int, error) { return 0, 0, errors.New("size unavailable") }
	if _, err := writer.ReadFrom(strings.NewReader("stale row" + string(rune(10)))); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(1); err == nil {
		t.Fatal("Flush succeeded without terminal size")
	}
	writer.Close()
	want := "previous frame" + string(rune(10)) + "queued-rewind" + string(rune(27)) + "[J" + string(rune(27)) + "[?25h"
	if flushes != 2 || output.String() != want {
		t.Fatalf("size-error cleanup = %q with %d native calls, want %q", output.String(), flushes, want)
	}
}

func TestLiveTerminalDoesNotRetryFailedFlush(t *testing.T) {
	var output bytes.Buffer
	writer := &liveTerminal{
		Writer:        terminal.New(&output, false),
		out:           &output,
		vt:            true,
		cursorHidden:  true,
		isTerminal:    func() bool { return true },
		unboundedRows: false, restoreMode: nil, flushNative: nil, frameLines: 0,
		pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil, getTermSize: nil,
	}
	flushes := 0
	writer.flushNative = func(int) error {
		flushes++
		_, _ = output.WriteString("permanent")
		return errors.New("native flush failed")
	}
	if _, err := writer.Writer.Write([]byte("live row")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(1); err == nil {
		t.Fatal("Flush succeeded after the native writer failed")
	}
	writer.Close()
	if flushes != 1 || writer.cursorHidden {
		t.Fatalf("failed flush cleanup retried native flush or left cursor hidden: calls=%d hidden=%t", flushes, writer.cursorHidden)
	}
	if got := output.String(); got != "permanent"+string(rune(27))+"[?25h" {
		t.Fatalf("failed flush cleanup altered prior output: %q", got)
	}
}

func TestLiveTerminalReplaysUndeliveredPermanentWrite(t *testing.T) {
	var output bytes.Buffer
	writer := &liveTerminal{
		Writer:        terminal.New(&output, false),
		out:           &output,
		vt:            true,
		cursorHidden:  true,
		isTerminal:    func() bool { return true },
		unboundedRows: false, restoreMode: nil, flushNative: nil, frameLines: 0,
		pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil, getTermSize: nil,
	}
	flushes := 0
	writer.flushNative = func(int) error {
		flushes++
		data := writer.Bytes()
		_, _ = output.Write(data[:4])
		writer.Next(4)
		return errors.New("partial native flush")
	}
	if _, err := writer.Write([]byte("diagnostic" + string(rune(10)))); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(0); err == nil {
		t.Fatal("Flush succeeded after partial output")
	}
	writer.Close()
	want := "diagnostic" + string(rune(10)) + string(rune(27)) + "[?25h"
	if flushes != 1 || output.String() != want {
		t.Fatalf("diagnostic replay = %q with %d native calls, want %q", output.String(), flushes, want)
	}
}

func TestLiveTerminalRetainsFailedReplaySuffix(t *testing.T) {
	output := &partialFailWriter{calls: 0, output: bytes.Buffer{}}
	writer := &liveTerminal{
		Writer: terminal.New(output, false), out: output, flushErr: errors.New("flush failed"),
		vt: false, cursorHidden: false, unboundedRows: false, restoreMode: nil, flushNative: nil,
		isTerminal: nil, frameLines: 0, pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, getTermSize: nil,
	}
	writer.pendingPermanent = []byte("diagnostic")
	writer.Close()
	if output.output.String() != "di" || string(writer.pendingPermanent) != "agnostic" {
		t.Fatalf("first replay = %q with pending %q", output.output.String(), writer.pendingPermanent)
	}
	writer.Close()
	if output.output.String() != "diagnostic" || len(writer.pendingPermanent) != 0 {
		t.Fatalf("retry replay = %q with %d pending bytes", output.output.String(), len(writer.pendingPermanent))
	}
}

func TestDisplayRetriesPartialDiagnosticReplay(t *testing.T) {
	output := &partialFailWriter{calls: 0, output: bytes.Buffer{}}
	display := New(term.Interactive)
	display.out = output
	display.err = output
	display.liveWriter = &liveTerminal{
		Writer:           terminal.New(output, false),
		out:              output,
		flushErr:         errors.New("flush failed"),
		pendingPermanent: []byte("diagnostic"),
		vt:               false, cursorHidden: false, unboundedRows: false, restoreMode: nil, flushNative: nil,
		isTerminal: nil, frameLines: 0, pendingRows: nil, permanentWrites: nil, getTermSize: nil,
	}
	display.Close()
	if output.output.String() != "diagnostic" {
		t.Fatalf("display close lost diagnostic bytes: %q", output.output.String())
	}
}

func TestDisplayWritesAfterProgressFailure(t *testing.T) {
	var output bytes.Buffer
	progress := mpb.New()
	progress.Shutdown()
	progress.Wait()
	if _, err := progress.Write(nil); err == nil {
		t.Fatal("progress container still accepts writes after shutdown")
	}
	display := New(term.Interactive)
	display.out = &output
	display.err = &output
	display.prog = progress
	display.liveWriter = &liveTerminal{
		Writer: terminal.New(&output, false), out: &output,
		vt: false, cursorHidden: false, unboundedRows: false, restoreMode: nil, flushNative: nil,
		isTerminal: nil, frameLines: 0, pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil, getTermSize: nil,
	}
	display.bars = 1
	display.writeLine(display.out, "late diagnostic")
	if got := output.String(); got != "late diagnostic"+string(rune(10)) {
		t.Fatalf("diagnostic was lost after progress failure: %q", got)
	}
}

func TestExecutionActivityClearsAfterSizeError(t *testing.T) {
	var output bytes.Buffer
	progress := mpb.New(mpb.WithOutput(&output))
	row, err := newLiveTextRow(progress, 0)
	if err != nil {
		t.Fatal(err)
	}
	display := New(term.Interactive)
	display.out = &output
	display.err = &output
	display.prog = progress
	display.liveWriter = &liveTerminal{
		Writer: terminal.New(&output, false), out: &output,
		vt: false, cursorHidden: false, unboundedRows: false, restoreMode: nil, flushNative: nil,
		isTerminal: nil, frameLines: 0, pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil, getTermSize: nil,
	}
	display.bars = 1
	display.activity = &executionActivity{
		Writer: terminal.New(&output, false),
		rows:   []*liveTextRow{row},
		width:  0, height: 0, vt: false, refresh: nil,
		getTermSize: func() (int, int, error) {
			return 0, 0, errors.New("size unavailable")
		},
	}
	display.ShowExecutionActivity("lint", 0, 1, 1, 0, 0, nil)
	if display.activity != nil || display.prog != nil || display.bars != 0 {
		t.Fatalf("failed size query retained activity state: activity=%t progress=%t bars=%d", display.activity != nil, display.prog != nil, display.bars)
	}
}

func TestExecutionActivityResizedClearsAfterSizeError(t *testing.T) {
	var output bytes.Buffer
	display := New(term.Interactive)
	display.out = &output
	display.err = &output
	display.activity = &executionActivity{
		Writer: terminal.New(&output, false),
		width:  0, height: 0, vt: false, refresh: nil, rows: nil,
		getTermSize: func() (int, int, error) {
			return 0, 0, errors.New("size unavailable")
		},
	}
	if display.ExecutionActivityResized() {
		t.Fatal("resized check succeeded without terminal size")
	}
	if display.activity != nil {
		t.Fatal("failed resize check retained stale activity state")
	}
}

func TestLiveRowsRejectClosedProgress(t *testing.T) {
	progress := mpb.New()
	progress.Shutdown()
	if _, err := newLiveTextRow(progress, 0); err == nil {
		t.Fatal("newLiveTextRow accepted a stopped progress container")
	}
	if _, err := liveCounter(progress, 1); err == nil {
		t.Fatal("liveCounter accepted a stopped progress container")
	}
	if _, err := liveSpinner(progress); err == nil {
		t.Fatal("liveSpinner accepted a stopped progress container")
	}
	if _, err := liveText(progress, 0); err == nil {
		t.Fatal("liveText accepted a stopped progress container")
	}
}

func TestActivityProgressPreservesCountsAndElapsed(t *testing.T) {
	for _, tt := range []struct {
		width, active int
		want          string
	}{
		{66, 7, "5/56 done · active tasks: 7 · 12s"},
		{26, 7, "5/56 · active: 7 · 12s"},
		{66, 1, "5/56 done · active tasks: 1 · 12s"},
		{26, 1, "5/56 · active: 1 · 12s"},
	} {
		if got := activityProgress(5, 56, tt.active, 12*time.Second, tt.width); got != tt.want {
			t.Errorf("width %d, active %d: got %q, want %q", tt.width, tt.active, got, tt.want)
		}
	}
}

func TestActivityRowWidthIgnoresColor(t *testing.T) {
	oldBold, oldFaint, oldCyan := clr.Bold, clr.Faint, clr.Cyan
	t.Cleanup(func() { clr.Bold, clr.Faint, clr.Cyan = oldBold, oldFaint, oldCyan })
	uncolored := func(a ...any) string { return a[0].(string) }
	clr.Bold, clr.Faint, clr.Cyan = uncolored, uncolored, uncolored
	tool := ActiveTool{Name: "eslint", Count: 4, Detail: "root, packages/datamitsu-config-with-a-long-name +2"}
	plain := activityLine(tool, 12, 2, 48, true)
	if runewidth.StringWidth(plain) > 48 || !strings.HasSuffix(plain, "… +2") {
		t.Fatalf("wide row %q", plain)
	}
	if narrow := activityLine(tool, 12, 2, 32, true); strings.TrimSpace(narrow) != "eslint        ×4" {
		t.Fatalf("narrow row %q", narrow)
	}
	clr.Faint = func(a ...any) string { return "\x1b[2m" + a[0].(string) + "\x1b[0m" }
	clr.Cyan = func(a ...any) string { return "\x1b[36m" + a[0].(string) + "\x1b[0m" }
	styled := activityLine(tool, 12, 2, 48, true)
	if native := activityLine(tool, 12, 2, 48, false); native != plain {
		t.Fatalf("native fallback %q, want %q without escapes", native, plain)
	}
	withoutStyle := strings.NewReplacer("\x1b[2m", "", "\x1b[36m", "", "\x1b[0m", "").Replace(styled)
	if withoutStyle != plain || !strings.Contains(styled, "\x1b[36m×4\x1b[0m") {
		t.Fatalf("plain %q, styled %q", plain, styled)
	}
}
