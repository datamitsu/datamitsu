package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	clr "github.com/datamitsu/datamitsu/internal/color"
	"github.com/mattn/go-runewidth"
	terminal "github.com/vbauerster/cupwriter"
	"github.com/vbauerster/mpb/v8"
)

var activityWhitespace = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ")

type executionActivity struct {
	*terminal.Writer

	width, height int
	vt            bool
	refresh       chan any
	rows          []*liveTextRow
	getTermSize   func() (int, int, error)
}

func (a *executionActivity) GetTermSize() (int, int, error) {
	if a.getTermSize != nil {
		return a.getTermSize()
	}
	width, height, err := a.Writer.GetTermSize()
	if err != nil {
		return 0, 0, fmt.Errorf("get execution activity terminal size: %w", err)
	}
	return width, height, nil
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
	if err != nil {
		d.clearActivityLocked()
		return false
	}
	return width != d.activity.width || height != d.activity.height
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
	if !d.liveEnabledLocked() || d.liveUnavailable || (d.prog != nil && d.activity == nil) {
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
		d.activity = &executionActivity{Writer: writer, width: 0, height: 0, vt: false, refresh: nil, rows: nil, getTermSize: nil}
	}
	width, height, err := d.activity.GetTermSize()
	if err != nil {
		d.clearActivityLocked()
		return
	}
	d.activity.width, d.activity.height = width, height
	if width < 2 || height < 2 {
		d.eraseActivityLocked()
		return
	}
	d.ensureActivityProgressLocked()
	d.activity.vt = d.liveWriter.vt
	width = min(width-1, 72)
	vt := d.activity.vt
	titleWidth := min(width, runewidth.StringWidth(operation))
	progress := activityProgress(done, total, active, elapsed, width-titleWidth-2)
	gap := 0
	if progress != "" {
		gap = max(0, width-titleWidth-runewidth.StringWidth(progress))
	}
	title := activityStyle(vt, clr.Bold, runewidth.Truncate(operation, width, "…"))
	lines := []string{title + strings.Repeat(" ", gap) + activityStyle(vt, clr.Faint, progress)}
	if height > 2 {
		separator := strings.Repeat("─", width/runewidth.RuneWidth('─'))
		lines = append(lines, activityStyle(vt, clr.Faint, separator))
	}
	countWidth := runewidth.RuneWidth('×') + len(strconv.Itoa(max(total, active)))
	for _, tool := range tools[:min(len(tools), max(0, height-1-len(lines)))] {
		lines = append(lines, activityLine(tool, nameWidth, countWidth, width, vt))
	}
	if !d.setActivityRowsLocked(lines, width) {
		d.eraseActivityLocked()
		return
	}
	select {
	case d.activity.refresh <- time.Now():
	default:
	}
}

func (d *Display) ensureActivityProgressLocked() {
	if d.prog != nil {
		if _, err := d.prog.Write(nil); err == nil {
			return
		}
		d.eraseActivityLocked()
	}
	refresh := make(chan any, 1)
	d.activity.refresh = refresh
	d.prog, d.liveWriter = newLiveProgress(d.out, true, mpb.WithManualRefresh(refresh))
}

func (d *Display) setActivityRowsLocked(lines []string, width int) bool {
	for i, line := range lines {
		if i == len(d.activity.rows) {
			row, err := newLiveTextRow(d.prog, i)
			if err != nil {
				return false
			}
			d.activity.rows = append(d.activity.rows, row)
			d.bars++
		}
		d.activity.rows[i].update(i, line, width)
	}
	for len(d.activity.rows) > len(lines) {
		last := len(d.activity.rows) - 1
		d.activity.rows[last].text.Store(&liveTextValue{text: "", viewWidth: 0})
		d.activity.rows[last].bar.Abort(true)
		d.activity.rows = d.activity.rows[:last]
		d.bars--
	}
	if len(lines) == 0 {
		d.drainIdleProgressLocked()
	}
	return true
}

func (d *Display) eraseActivityLocked() {
	if d.activity == nil {
		return
	}
	for _, row := range d.activity.rows {
		row.bar.Abort(true)
		d.bars--
	}
	d.activity.rows = nil
	d.activity.refresh = nil
	d.drainIdleProgressLocked()
}

func (d *Display) clearActivityLocked() {
	d.eraseActivityLocked()
	d.activity = nil
}
