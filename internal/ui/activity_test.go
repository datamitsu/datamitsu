package ui

import (
	"strings"
	"testing"
	"time"

	clr "github.com/datamitsu/datamitsu/internal/color"
	"github.com/mattn/go-runewidth"
)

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
