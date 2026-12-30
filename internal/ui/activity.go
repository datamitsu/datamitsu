package ui

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	clr "github.com/datamitsu/datamitsu/internal/color"
	"github.com/datamitsu/datamitsu/internal/term"
	"github.com/mattn/go-runewidth"
	terminal "github.com/vbauerster/cupwriter"
)

var activityWhitespace = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ")

type executionActivity struct {
	*terminal.Writer

	width, height int
	painted       bool
	vt            bool
	restoreMode   func()
}

// ActiveTool describes one row of the live execution frame.
type ActiveTool struct {
	Name   string
	Count  int
	Detail string
}

func activityStyle(vt bool, style func(...any) string, text string) string {
	if vt {
		return style(text)
	}
	return text
}

func activityLine(tool ActiveTool, nameWidth, countWidth, width int, vt bool) string {
	const indent = "  "
	count := fmt.Sprintf("×%d", tool.Count)
	name := activityWhitespace.Replace(tool.Name)
	available := width - len(indent) - 2 - countWidth
	if available < 1 {
		return runewidth.Truncate(name+" "+count, width, "…")
	}
	name = runewidth.Truncate(name, min(nameWidth, available), "…")
	gap := min(nameWidth, available) - runewidth.StringWidth(name) + 2
	styleCount := clr.Bold
	if tool.Count > 1 {
		styleCount = clr.Cyan
	}
	line := indent + activityStyle(vt, clr.Bold, name) + strings.Repeat(" ", gap) + activityStyle(vt, styleCount, count)
	detailWidth := available - min(nameWidth, available) - 2
	if width >= 48 && detailWidth >= 8 && tool.Detail != "" {
		detail := truncateActivityLabel(activityWhitespace.Replace(tool.Detail), detailWidth)
		line += strings.Repeat(" ", 2+countWidth-runewidth.StringWidth(count)) + activityStyle(vt, clr.Faint, detail)
	}
	return line
}

func truncateActivityLabel(label string, width int) string {
	if runewidth.StringWidth(label) <= width {
		return label
	}
	if i := strings.LastIndex(label, " +"); i >= 0 {
		if _, err := strconv.Atoi(label[i+2:]); err == nil && width > len(label)-i {
			return runewidth.Truncate(label[:i], width-(len(label)-i), "…") + label[i:]
		}
	}
	return runewidth.Truncate(label, width, "…")
}

// ExecutionActivityResized reports whether the last frame needs to refit.
func (d *Display) ExecutionActivityResized() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.activity == nil {
		return false
	}
	width, height, err := d.activity.GetTermSize()
	return err == nil && (width != d.activity.width || height != d.activity.height)
}

func activityProgress(done, total, active int, elapsed time.Duration, width int) string {
	progress := fmt.Sprintf("active tasks: %d · %s", active, elapsed)
	if total > 0 {
		progress = fmt.Sprintf("%d/%d done · %s", done, total, progress)
	}
	if runewidth.StringWidth(progress) <= width {
		return progress
	}
	progress = fmt.Sprintf("active: %d · %s", active, elapsed)
	if total > 0 {
		progress = fmt.Sprintf("%d/%d · %s", done, total, progress)
	}
	return runewidth.Truncate(progress, max(0, width), "…")
}

// ShowExecutionActivity replaces the entire live frame, including its counter.
func (d *Display) ShowExecutionActivity(operation string, done, total, active, nameWidth int, elapsed time.Duration, tools []ActiveTool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing || d.mode != term.Interactive || d.quiet || Muted() || d.prog != nil {
		return
	}
	if active == 0 {
		d.clearActivityLocked()
		return
	}
	if d.activity == nil {
		writer := terminal.New(d.out, false)
		if !writer.IsTerminal() {
			return
		}
		vt, restore := activityVT(d.out)
		d.activity = &executionActivity{Writer: writer, vt: vt, restoreMode: restore, width: 0, height: 0, painted: false}
	}
	width, height, err := d.activity.GetTermSize()
	if err != nil {
		return
	}
	d.activity.width, d.activity.height = width, height
	if width < 2 || height < 2 {
		d.eraseActivityLocked()
		return
	}
	vt := d.activity.vt
	if vt {
		if !d.activity.painted {
			_, _ = d.activity.WriteString("\x1b[?25l")
		}
		// The previous paint parked the cursor at the first row. Erase from
		// that anchor, not from the old bottom, which can move during reflow.
		_, _ = d.activity.WriteString("\r\x1b[J")
	}
	width = min(width, 72)
	titleWidth := min(width, runewidth.StringWidth(operation))
	progress := activityProgress(done, total, active, elapsed, width-titleWidth-2)
	gap := 0
	if progress != "" {
		gap = width - titleWidth - runewidth.StringWidth(progress)
	}
	title := activityStyle(vt, clr.Bold, runewidth.Truncate(operation, width, "…"))
	_, _ = fmt.Fprintln(d.activity, title+strings.Repeat(" ", gap)+activityStyle(vt, clr.Faint, progress))

	lines := 1
	// Leave a spare row so the final newline does not scroll the frame.
	if height > 2 {
		separator := strings.Repeat("─", width/runewidth.RuneWidth('─'))
		_, _ = fmt.Fprintln(d.activity, activityStyle(vt, clr.Faint, separator))
		lines++
	}
	countWidth := runewidth.RuneWidth('×') + len(strconv.Itoa(max(total, active)))
	for _, tool := range tools[:min(len(tools), height-1-lines)] {
		_, _ = fmt.Fprintln(d.activity, activityLine(tool, nameWidth, countWidth, width, vt))
		lines++
	}
	if vt {
		_, _ = fmt.Fprintf(d.activity, "\r\x1b[%dA", lines)
		lines = 0
	}
	// On consoles without VT support, the writer clears the previous frame
	// using native console APIs before writing this frame.
	_ = d.activity.Flush(lines)
	d.activity.painted = true
}

func (d *Display) eraseActivityLocked() {
	if d.activity != nil && d.activity.painted {
		if d.activity.vt {
			_, _ = io.WriteString(d.out, "\r\x1b[J\x1b[?25h")
		} else {
			_ = d.activity.Flush(0)
		}
		d.activity.painted = false
	}
}

func (d *Display) clearActivityLocked() {
	d.eraseActivityLocked()
	if d.activity != nil && d.activity.restoreMode != nil {
		d.activity.restoreMode()
	}
	d.activity = nil
}
