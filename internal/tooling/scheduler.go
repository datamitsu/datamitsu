package tooling

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/env"
)

type taskNode struct {
	task         Task
	dependencies []int
}

func (p *ExecutionPlan) graph() []taskNode {
	type toolOperation struct {
		name string
		kind config.OperationType
	}
	type candidates struct {
		all   []int
		wide  []int
		files map[string][]int
	}
	var nodes []taskNode
	byTool := make(map[toolOperation]*candidates)
	for _, group := range p.Groups {
		for _, task := range group.Tasks {
			key := toolOperation{name: task.ToolName, kind: task.Operation}
			group := byTool[key]
			if group == nil {
				group = new(candidates)
				byTool[key] = group
			}
			index := len(nodes)
			group.all = append(group.all, index)
			if file := dependencyFile(task); file != "" {
				if group.files == nil {
					group.files = make(map[string][]int)
				}
				group.files[file] = append(group.files[file], index)
			} else {
				group.wide = append(group.wide, index)
			}
			nodes = append(nodes, taskNode{task: task, dependencies: nil})
		}
	}
	for i := range nodes {
		node := &nodes[i]
		file := dependencyFile(node.task)
		for _, name := range node.task.OpConfig.DependsOn {
			group := byTool[toolOperation{name: name, kind: node.task.Operation}]
			if group == nil {
				continue
			}
			indices := group.all
			if file != "" {
				node.dependencies = append(node.dependencies, group.files[file]...)
				indices = group.wide
			}
			for _, j := range indices {
				other := nodes[j].task
				if node.task.OpConfig.Scope == config.ToolScopeRepository ||
					other.OpConfig.Scope == config.ToolScopeRepository || scopesIntersect(node.task.ProjectPath, other.ProjectPath) {
					node.dependencies = append(node.dependencies, j)
				}
			}
		}
	}
	return nodes
}

func dependencyFile(task Task) string {
	if task.OpConfig.Scope == config.ToolScopePerFile && len(task.Files) == 1 {
		return task.Files[0]
	}
	return ""
}

func scopesIntersect(a, b string) bool {
	return containsPath(a, b) || containsPath(b, a)
}

func containsPath(dir, target string) bool {
	if dir == "" {
		return true
	}
	rel, err := filepath.Rel(dir, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

type writeScope struct {
	dir   string
	files map[string]struct{}
}

func writesListedFiles(task Task) bool {
	arity := config.EffectiveArity(task.OpConfig)
	return len(task.Files) > 0 && (arity == config.ArityOne || arity == config.ArityMany || task.OpConfig.Output == config.ToolOutputStdout)
}

func writeScopeOf(task Task) writeScope {
	if writesListedFiles(task) {
		files := make(map[string]struct{}, len(task.Files))
		for _, file := range task.Files {
			files[file] = struct{}{}
		}
		return writeScope{dir: "", files: files}
	}
	if task.OpConfig.Scope == config.ToolScopeRepository {
		return writeScope{dir: "", files: nil}
	}
	return writeScope{dir: task.ProjectPath, files: nil}
}

// FixPaths gives the scheduler's write scope as repository-relative snapshot
// paths. A nil slice denotes the entire repository.
func (task Task) FixPaths(root string) []string {
	var paths []string
	if writesListedFiles(task) {
		paths = task.Files
	} else if task.OpConfig.Scope != config.ToolScopeRepository && task.ProjectPath != "" && task.ProjectPath != root {
		paths = []string{task.ProjectPath}
	}
	relative := make([]string, 0, len(paths))
	for _, path := range paths {
		rel, err := filepath.Rel(root, path)
		if err == nil {
			relative = append(relative, filepath.ToSlash(rel))
		}
	}
	return relative
}

func (s writeScope) conflicts(other writeScope) bool {
	if s.files == nil && other.files == nil {
		return scopesIntersect(s.dir, other.dir)
	}
	if s.files == nil || (other.files != nil && len(s.files) > len(other.files)) {
		s, other = other, s
	}
	for file := range s.files {
		if other.files == nil {
			if containsPath(other.dir, file) {
				return true
			}
		} else if _, ok := other.files[file]; ok {
			return true
		}
	}
	return false
}

type taskCompletion struct {
	index  int
	result ExecutionResult
}

// Execute dispatches a selected plan until all runnable tasks have completed.
func (e *Executor) Execute(ctx context.Context, plan *ExecutionPlan) ([]GroupExecutionResult, error) {
	return e.ExecuteWhile(ctx, plan, nil)
}

// ExecuteWhile drains running work when allowStart refuses further dispatch.
// This lets an editor stop without killing an in-place formatter.
func (e *Executor) ExecuteWhile(ctx context.Context, plan *ExecutionPlan, allowStart func() bool) ([]GroupExecutionResult, error) {
	e.AssignTaskIDs(plan)
	nodes := plan.graph()
	if len(nodes) == 0 {
		return nil, nil
	}
	e.cmdInfos.Store(newCommandInfoMemo())
	defer e.cmdInfos.Store(nil)
	e.steps = 0
	limit := env.GetMaxParallelWorkers()
	e.processSlots = make(chan struct{}, limit)
	defer func() { e.processSlots = nil }()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	start := time.Now()
	depsLeft := make([]int, len(nodes))
	dependents := make([][]int, len(nodes))
	blocked := make([]bool, len(nodes))
	ready := make([]int, 0, len(nodes))
	writers := make([]writeScope, len(nodes))
	for i, node := range nodes {
		depsLeft[i] = len(node.dependencies)
		if depsLeft[i] == 0 {
			ready = append(ready, i)
		}
		for _, dep := range node.dependencies {
			dependents[dep] = append(dependents[dep], i)
		}
		if node.task.Operation == config.OpFix {
			writers[i] = writeScopeOf(node.task)
		}
	}

	done := make(chan taskCompletion, limit)
	active := make(map[int]struct{}, limit)
	observedFix := false
	var firstTaskFailure error
	results := make([]ExecutionResult, len(nodes))
	finish := func(i int, r ExecutionResult) {
		results[i] = r
		if e.resultCallback != nil {
			e.resultCallback(r)
		}
		for _, child := range dependents[i] {
			if !r.Success && !nodes[child].task.OpConfig.AllowFailedDependencies {
				blocked[child] = true
			}
			depsLeft[child]--
			if depsLeft[child] == 0 {
				ready = append(ready, child)
			}
		}
	}
	canWrite := func(i int) bool {
		if nodes[i].task.Operation != config.OpFix {
			return true
		}
		for j := range active {
			if nodes[j].task.Operation == config.OpFix && writers[i].conflicts(writers[j]) {
				return false
			}
		}
		return true
	}

	stopped := false
	for len(active) != 0 || len(ready) != 0 {
		for j := 0; j < len(ready) && len(active) < limit && !stopped && ctx.Err() == nil; {
			i := ready[j]
			if !blocked[i] && !canWrite(i) {
				j++
				continue
			}
			if !blocked[i] && allowStart != nil && !allowStart() {
				stopped = true
				break
			}
			if j == 0 {
				ready = ready[1:]
			} else {
				copy(ready[j:], ready[j+1:])
				ready = ready[:len(ready)-1]
			}
			task := nodes[i].task
			if blocked[i] {
				r := e.unstartedResult(ctx, task)
				r.FailureReason = FailureReasonDependency
				finish(i, r)
				continue
			}
			active[i] = struct{}{}
			go func() {
				result := e.executeTask(ctx, task)
				if e.failFast && !result.Success && !result.IsCancelled() {
					cancel(errFailFast)
				}
				done <- taskCompletion{index: i, result: result}
			}()
		}
		if len(active) == 0 {
			break
		}
		completion := <-done
		i, r := completion.index, completion.result
		delete(active, i)
		if !r.Success && !r.IsCancelled() && firstTaskFailure == nil {
			firstTaskFailure = fmt.Errorf("execution failed:\n%s: %w\n%s", r.ToolName, r.Error, r.Output)
		}
		finish(i, r)
		if e.stepCallback != nil && nodes[i].task.Operation == config.OpFix {
			e.endStep([]Task{nodes[i].task})
			observedFix = true
		}
	}
	if observedFix {
		e.endStep(nil)
	}
	result := GroupExecutionResult{Results: nil, Success: true, WallClockDuration: time.Since(start).Milliseconds()}
	for _, r := range results {
		if r.TaskID != "" {
			result.Results = append(result.Results, r)
			result.Success = result.Success && r.Success
		}
	}
	if !e.failFast {
		firstTaskFailure = nil
	}
	return []GroupExecutionResult{result}, firstTaskFailure
}
