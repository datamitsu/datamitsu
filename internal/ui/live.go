package ui

import (
	"fmt"
	"io"
	"math"
	"sync/atomic"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
	terminal "github.com/vbauerster/cupwriter"
	"github.com/vbauerster/mpb/v8"
	"github.com/vbauerster/mpb/v8/decor"
)

func setLiveCursorVisible(out io.Writer, visible bool) {
	sequence := "\x1b[?25h"
	if !visible {
		sequence = "\x1b[?25l"
	}
	_, _ = io.WriteString(out, sequence)
}

func newLiveProgress(out io.Writer, unboundedRows bool, options ...mpb.ContainerOption) (*mpb.Progress, *liveTerminal) {
	vt, restore := liveTerminalVT(out)
	writer := &liveTerminal{
		Writer: terminal.New(out, false), out: out, vt: vt, unboundedRows: unboundedRows, restoreMode: restore,
		cursorHidden: false, flushNative: nil, isTerminal: nil, frameLines: 0,
		pendingRows: nil, pendingPermanent: nil, permanentWrites: nil, flushErr: nil, getTermSize: nil,
	}
	options = append([]mpb.ContainerOption{mpb.WithWidth(60), mpb.WithOutput(out), mpb.WithConsoleWriter(writer)}, options...)
	return mpb.New(options...), writer
}

type liveTerminal struct {
	*terminal.Writer

	out              io.Writer
	vt               bool
	cursorHidden     bool
	unboundedRows    bool
	restoreMode      func()
	flushNative      func(int) error
	isTerminal       func() bool
	frameLines       int
	pendingRows      [][]byte
	pendingPermanent []byte
	permanentWrites  []permanentWrite
	flushErr         error
	getTermSize      func() (int, int, error)
}

type permanentWrite struct {
	bufferStart int
	shadowStart int
	length      int
}

func (w *liveTerminal) GetTermSize() (int, int, error) {
	width, height, err := w.terminalSize()
	if err == nil && w.unboundedRows {
		height = math.MaxInt
	}
	return width, height, err
}

func (w *liveTerminal) IsTerminal() bool {
	if w.isTerminal != nil {
		return w.isTerminal()
	}
	return w.Writer.IsTerminal()
}

func (w *liveTerminal) Write(p []byte) (int, error) {
	before := w.Len()
	n, _ := w.Writer.Write(p)
	if n > 0 {
		start := len(w.pendingPermanent)
		w.pendingPermanent = append(w.pendingPermanent, p[:n]...)
		w.permanentWrites = append(w.permanentWrites, permanentWrite{bufferStart: before, shadowStart: start, length: n})
	}
	return n, nil
}

func (w *liveTerminal) ReadFrom(r io.Reader) (int64, error) {
	data, err := io.ReadAll(r)
	if len(data) > 0 {
		w.pendingRows = append(w.pendingRows, data)
	}
	return int64(len(data)), err
}

func livePhysicalRows(data []byte, width int) int {
	if len(data) == 0 {
		return 0
	}
	width = max(width, 1)
	rows := 0
	start := 0
	for index, value := range data {
		if value == 10 {
			rows += liveWrappedRows(data[start:index], width)
			start = index + 1
		}
	}
	if start < len(data) {
		rows += liveWrappedRows(data[start:], width)
	}
	return rows
}

func liveWrappedRows(data []byte, width int) int {
	width = max(width, 1)
	rows := 1
	column := 0
	for index := 0; index < len(data); {
		value := data[index]
		if value == 0x1b && index+1 < len(data) && data[index+1] == '[' {
			index += 2
			for index < len(data) {
				code := data[index]
				index++
				if code >= 0x40 && code <= 0x7e {
					break
				}
			}
			continue
		}
		if value == 13 {
			column = 0
			index++
			continue
		}
		if value == 9 {
			if column >= width {
				rows++
				column = 0
			}
			column = min(width, column+8-column%8)
			index++
			continue
		}
		runeValue, size := utf8.DecodeRune(data[index:])
		if size == 0 {
			break
		}
		cellWidth := runewidth.RuneWidth(runeValue)
		if cellWidth > 0 {
			cellWidth = min(cellWidth, width)
			if column >= width || column+cellWidth > width {
				rows++
				column = 0
			}
			column += cellWidth
		}
		index += size
	}
	return rows
}

func liveRowsPrefix(data []byte, limit, width int) []byte {
	if limit <= 0 {
		return nil
	}
	start := 0
	for index, value := range data {
		if value != 10 {
			continue
		}
		rows := liveWrappedRows(data[start:index], width)
		if rows > limit {
			return data[:start]
		}
		limit -= rows
		start = index + 1
	}
	if start < len(data) && liveWrappedRows(data[start:], width) > limit {
		return data[:start]
	}
	return data
}

func (w *liveTerminal) Flush(_ int) error {
	if err := w.materializeRows(); err != nil {
		return err
	}
	data := w.Bytes()
	lines := w.frameLines
	if !w.IsTerminal() {
		before := w.Len()
		_, err := w.WriteTo(w.out)
		if err != nil {
			err = fmt.Errorf("write live terminal buffer: %w", err)
			w.flushErr = err
			w.consumePermanentWrites(before - w.Len())
			return err
		}
		w.resetFrame()
		w.pendingPermanent = nil
		w.permanentWrites = nil
		return nil
	}
	if !w.vt {
		return w.flushConsole(lines)
	}
	if len(data) == 0 {
		if err := w.flushConsole(0); err != nil {
			return err
		}
		return w.showCursor(true)
	}
	if !w.cursorHidden {
		setLiveCursorVisible(w.out, false)
		w.cursorHidden = true
	}
	return w.flushConsole(lines)
}

func (w *liveTerminal) Close() {
	eraseFrame := w.flushErr == nil
	w.resetFrame()
	if eraseFrame && w.flushConsole(0) != nil {
		eraseFrame = false
	}
	if !eraseFrame {
		w.Reset()
		w.resetFrame()
		w.replayPermanentWrites()
	}
	_ = w.showCursor(eraseFrame)
	if w.cursorHidden {
		_ = w.showCursor(false)
	}
	if w.restoreMode != nil {
		restoreMode := w.restoreMode
		w.restoreMode = nil
		restoreMode()
	}
}

func (w *liveTerminal) terminalSize() (int, int, error) {
	if w.getTermSize != nil {
		return w.getTermSize()
	}
	width, height, err := w.Writer.GetTermSize()
	if err != nil {
		return 0, 0, fmt.Errorf("get terminal size: %w", err)
	}
	return width, height, nil
}

func (w *liveTerminal) materializeRows() error {
	if len(w.pendingRows) == 0 {
		return nil
	}
	if !w.IsTerminal() {
		for _, row := range w.pendingRows {
			_, _ = w.Writer.Write(row)
		}
		w.pendingRows = nil
		return nil
	}
	width, height, err := w.terminalSize()
	if err != nil {
		return err
	}
	width = max(width, 1)
	remaining := max(0, height-1-livePhysicalRows(w.pendingPermanent, width))
	for _, row := range w.pendingRows {
		selected := liveRowsPrefix(row, remaining, width)
		if len(selected) == 0 {
			continue
		}
		_, _ = w.Writer.Write(selected)
		lines := livePhysicalRows(selected, width)
		w.frameLines += lines
		remaining -= lines
	}
	w.pendingRows = nil
	return nil
}

func (w *liveTerminal) flushConsole(lines int) error {
	if w.flushErr != nil {
		return w.flushErr
	}
	before := w.Len()
	var err error
	if w.flushNative != nil {
		err = w.flushNative(lines)
	} else {
		err = w.Writer.Flush(lines)
	}
	if err != nil {
		err = fmt.Errorf("flush live terminal: %w", err)
		w.flushErr = err
		w.consumePermanentWrites(before - w.Len())
		return err
	}
	w.resetFrame()
	w.pendingPermanent = nil
	w.permanentWrites = nil
	return nil
}

func (w *liveTerminal) consumePermanentWrites(consumed int) {
	if consumed <= 0 || len(w.permanentWrites) == 0 {
		return
	}
	pending := make([]byte, 0, len(w.pendingPermanent))
	writes := make([]permanentWrite, 0, len(w.permanentWrites))
	for _, write := range w.permanentWrites {
		end := write.bufferStart + write.length
		if end <= consumed {
			continue
		}
		offset := max(0, consumed-write.bufferStart)
		data := w.pendingPermanent[write.shadowStart+offset : write.shadowStart+write.length]
		bufferStart := max(0, write.bufferStart-consumed)
		if write.bufferStart < consumed {
			bufferStart = 0
		}
		shadowStart := len(pending)
		pending = append(pending, data...)
		writes = append(writes, permanentWrite{bufferStart: bufferStart, shadowStart: shadowStart, length: len(data)})
	}
	w.pendingPermanent = pending
	w.permanentWrites = writes
}

func (w *liveTerminal) replayPermanentWrites() {
	data := w.pendingPermanent
	for len(data) > 0 {
		n, err := w.out.Write(data)
		if n > 0 {
			data = data[n:]
		}
		if err != nil || n == 0 {
			break
		}
	}
	w.pendingPermanent = data
	w.permanentWrites = nil
}

func (w *liveTerminal) resetFrame() {
	w.frameLines = 0
	w.pendingRows = nil
}

func (w *liveTerminal) showCursor(eraseFrame bool) error {
	if !w.vt || !w.cursorHidden {
		return nil
	}
	sequence := string(rune(27)) + "[?25h"
	if eraseFrame {
		sequence = string(rune(27)) + "[J" + sequence
	}
	_, err := io.WriteString(w.out, sequence)
	if err != nil {
		err = fmt.Errorf("show terminal cursor: %w", err)
	}
	if err == nil {
		w.cursorHidden = false
	}
	return err
}

type liveTextValue struct {
	text      string
	viewWidth int
}

type liveTextDecorator struct{ row *liveTextRow }

func (d liveTextDecorator) Sync() (*decor.Sync, bool) { return nil, false }

func (d liveTextDecorator) Format(text string) (string, int) { return text, 0 }

func (d liveTextDecorator) Decor(decor.Statistics) (string, int) {
	value := d.row.text.Load()
	if value == nil {
		return "", 0
	}
	return value.text, value.viewWidth
}

type liveTextRow struct {
	bar  *mpb.Bar
	text atomic.Pointer[liveTextValue]
}

func newLiveTextRow(progress *mpb.Progress, priority int) (*liveTextRow, error) {
	row := &liveTextRow{bar: nil, text: atomic.Pointer[liveTextValue]{}}
	bar, err := progress.Add(0, mpb.SpinnerStyle(" ").Build(),
		mpb.BarWidth(1),
		mpb.BarPriority(priority),
		mpb.PrependDecorators(liveTextDecorator{row: row}),
	)
	if err != nil {
		return nil, fmt.Errorf("add live text row: %w", err)
	}
	row.bar = bar
	return row, nil
}

func (row *liveTextRow) update(priority int, text string, width int) {
	row.text.Store(&liveTextValue{text: text, viewWidth: width})
	row.bar.SetPriority(priority)
}

func liveCounter(progress *mpb.Progress, total int64, options ...mpb.BarOption) (*mpb.Bar, error) {
	options = append([]mpb.BarOption{mpb.BarRemoveOnComplete()}, options...)
	bar, err := progress.Add(total, mpb.BarStyle().Build(), options...)
	if err != nil {
		return nil, fmt.Errorf("add live counter: %w", err)
	}
	return bar, nil
}

func liveSpinner(progress *mpb.Progress, options ...mpb.BarOption) (*mpb.Bar, error) {
	options = append([]mpb.BarOption{mpb.BarWidth(1), mpb.BarRemoveOnComplete()}, options...)
	bar, err := progress.Add(0, mpb.SpinnerStyle().Build(), options...)
	if err != nil {
		return nil, fmt.Errorf("add live spinner: %w", err)
	}
	return bar, nil
}

func liveText(progress *mpb.Progress, priority int, options ...mpb.BarOption) (*mpb.Bar, error) {
	options = append([]mpb.BarOption{mpb.BarWidth(1), mpb.BarPriority(priority)}, options...)
	bar, err := progress.Add(0, mpb.SpinnerStyle(" ").Build(), options...)
	if err != nil {
		return nil, fmt.Errorf("add live text bar: %w", err)
	}
	return bar, nil
}
