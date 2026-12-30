package tooling

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/datamitsu/datamitsu/internal/binmanager"
	"github.com/datamitsu/datamitsu/internal/config"
)

// TestStepCallback checks failed writes are observed before the final sweep.
func TestStepCallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the tools are sh scripts")
	}
	root := t.TempDir()
	appManager := &mockAppManager{
		binaries: nil,
		err:      nil, commands: map[string]*binmanager.CommandInfo{
			"fails":   shellApp("exit 1"),
			"passes":  shellApp("exit 0"),
			"overlap": shellApp("exit 0"),
			"later":   shellApp("exit 0"),
		},
	}
	plan := &ExecutionPlan{
		ConfigName: "",
		FailOn:     "",
		Skipped:    nil, Groups: []TaskGroup{
			{Tasks: []Task{
				lintTask(t, "fails", config.ToolScopePerProject, filepath.Join(root, "a")),
				lintTask(t, "passes", config.ToolScopePerProject, filepath.Join(root, "b")),
				lintTask(t, "overlap", config.ToolScopeRepository, ""),
			}},
			{Tasks: []Task{lintTask(t, "later", config.ToolScopeRepository, "")}},
		},
	}
	t.Setenv("DATAMITSU_MAX_PARALLEL_WORKERS", "1")
	for _, group := range plan.Groups {
		for i := range group.Tasks {
			group.Tasks[i].Operation = config.OpFix
		}
	}
	tests := []struct {
		failFast bool
		want     []string
	}{
		{failFast: false, want: []string{"1:fails", "2:passes", "3:overlap", "4:later", "5:"}},
		{failFast: true, want: []string{"1:fails", "2:"}},
	}
	for _, tt := range tests {
		e := NewExecutor(root, false, tt.failFast, appManager, nil)
		var got []string
		seen := map[string]bool{}
		e.SetResultCallback(func(r ExecutionResult) { seen[r.ToolName] = true })
		e.SetStepCallback(func(step int, tasks []Task) {
			names := make([]string, 0, len(tasks))
			for _, task := range tasks {
				if !seen[task.ToolName] {
					t.Errorf("step %d reported before the result of %s", step, task.ToolName)
				}
				names = append(names, task.ToolName)
			}
			sort.Strings(names)
			got = append(got, fmt.Sprintf("%d:%s", step, strings.Join(names, ",")))
		})
		_, _ = e.Execute(context.Background(), plan)
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("failFast=%v: steps = %v, want %v", tt.failFast, got, tt.want)
		}
	}
}
