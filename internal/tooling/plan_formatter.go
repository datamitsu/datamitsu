package tooling

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/env"
)

// PlanFormatter defines interface for formatting execution plans
type PlanFormatter interface {
	Format(plan *ExecutionPlan, rootPath, cwdPath string, operation config.OperationType) string
}

// ========================================
// JSON Output Structures
// ========================================

// PlanJSON represents the JSON structure for execution plan
type PlanJSON struct {
	// Configuration names the config this plan came from, so a reader of a stored
	// plan knows which one they are looking at.
	Configuration string            `json:"configuration,omitempty"`
	Operation     string            `json:"operation"`
	RootPath      string            `json:"rootPath"`
	CwdPath       string            `json:"cwdPath"`
	Tasks         []TaskJSON        `json:"tasks"`
	Skipped       []SkippedToolJSON `json:"skipped"`
	MaxWorkers    int               `json:"maxWorkers"`
}

// SkippedToolJSON represents a skipped tool in JSON format. Emitting skips here
// keeps --explain=json an accurate predictor of behavior: a skip:true or
// platform-unsupported tool must not look like it will run.
type SkippedToolJSON struct {
	ToolName  string `json:"toolName"`
	Operation string `json:"operation"`
	Reason    string `json:"reason"`
	Detail    string `json:"detail,omitempty"`
}

// TaskJSON represents a task in JSON format
type TaskJSON struct {
	ID           int      `json:"id"`
	DependsOn    []int    `json:"dependsOn,omitempty"`
	ToolName     string   `json:"toolName"`
	App          string   `json:"app"`
	Args         []string `json:"args"`
	Scope        string   `json:"scope"`
	Granularity  string   `json:"granularity"`
	Arity        string   `json:"arity"`
	Coverage     string   `json:"coverage"`
	WorkingDir   string   `json:"workingDir"`
	Globs        []string `json:"globs,omitempty"`
	ExcludeGlobs []string `json:"excludeGlobs,omitempty"`
	Files        []string `json:"files"`
	FileCount    int      `json:"fileCount"`
	FailOn       string   `json:"failOn"`
}

// ========================================
// Helper Functions
// ========================================

// getWorkingDirForTask returns the working directory for a task
// The working directory is now determined by the Planner and stored in task.ProjectPath
func getWorkingDirForTask(task Task, rootPath string) string {
	if task.ProjectPath != "" {
		return task.ProjectPath
	}
	return rootPath
}

// buildCommandTemplate builds a command string with placeholders (not expanded)
func buildCommandTemplate(task Task) string {
	parts := make([]string, 0, 1+len(task.OpConfig.Args))
	parts = append(parts, task.OpConfig.App)
	parts = append(parts, task.OpConfig.Args...)
	return strings.Join(parts, " ")
}

// makeRelativePath converts absolute path to relative from base directory
func makeRelativePath(path, baseDir string) string {
	relPath, err := filepath.Rel(baseDir, path)
	if err != nil {
		return path // Return absolute path if relative conversion fails
	}
	return relPath
}

// formatSkippedSection renders the human-readable "Skipped" block shared by the
// summary and detailed formatters. Empty string when nothing was skipped.
func formatSkippedSection(skipped []SkippedTool) string {
	if len(skipped) == 0 {
		return ""
	}
	var buf strings.Builder
	fmt.Fprintf(&buf, "\nSkipped (%d):\n", len(skipped))
	for _, s := range skipped {
		fmt.Fprintf(&buf, "  ⊘ %s — %s\n", s.ToolName, s.ReasonText())
	}
	return buf.String()
}

// ========================================
// Summary Formatter
// ========================================

// SummaryFormatter formats the plan in human-readable summary format (without file lists)
type SummaryFormatter struct{}

// planConfigSuffix names the configuration in a plan header, when the plan knows
// it. A plan read on its own says nothing about which configuration produced it.
func planConfigSuffix(plan *ExecutionPlan) string {
	if plan == nil || plan.ConfigName == "" {
		return ""
	}
	return " (" + plan.ConfigName + ")"
}

// NewSummaryFormatter creates a new summary formatter
func NewSummaryFormatter() *SummaryFormatter {
	return &SummaryFormatter{}
}

// Format formats the execution plan in summary mode
func (f *SummaryFormatter) Format(plan *ExecutionPlan, rootPath, cwdPath string, operation config.OperationType) string {
	if len(plan.Groups) == 0 {
		return "No applicable tools found for this operation.\n" + formatSkippedSection(plan.Skipped)
	}

	var buf strings.Builder

	fmt.Fprintf(&buf, "\nExecution Plan for '%s' operation%s:\n", operation, planConfigSuffix(plan))

	fmt.Fprintf(&buf, "\nProcess limit: %d\n\n", env.GetMaxParallelWorkers())
	for i, node := range plan.graph() {
		task := node.task
		workingDir := getWorkingDirForTask(task, rootPath)
		commandTemplate := buildCommandTemplate(task)

		fmt.Fprintf(&buf, "  ┌─ %d: %s\n", i+1, task.ToolName)
		if len(node.dependencies) != 0 {
			fmt.Fprintf(&buf, "  │  Depends on: %v\n", taskNumbers(node.dependencies))
		}
		fmt.Fprintf(&buf, "  │  Scope: %s\n", task.OpConfig.Scope)
		if failOn := config.EffectiveFailOn(task.OpConfig, plan.FailOn); failOn != config.DefaultFailOn {
			fmt.Fprintf(&buf, "  │  Fail on: %s\n", failOn)
		}
		fmt.Fprintf(&buf, "  │  Command: %s\n", commandTemplate)
		fmt.Fprintf(&buf, "  │  Working Dir: %s\n", workingDir)

		// Show file count without listing files
		if len(task.Files) == 0 {
			buf.WriteString("  │  Files: whole project\n")
		} else {
			fmt.Fprintf(&buf, "  │  Files: %d matched\n", len(task.Files))
		}
		buf.WriteString("  │\n")
	}

	buf.WriteString(formatSkippedSection(plan.Skipped))

	return buf.String()
}

// ========================================
// Detailed Formatter
// ========================================

// DetailedFormatter formats the plan in human-readable detailed format (with file lists)
type DetailedFormatter struct{}

// NewDetailedFormatter creates a new detailed formatter
func NewDetailedFormatter() *DetailedFormatter {
	return &DetailedFormatter{}
}

// Format formats the execution plan in detailed mode
func (f *DetailedFormatter) Format(plan *ExecutionPlan, rootPath, cwdPath string, operation config.OperationType) string {
	if len(plan.Groups) == 0 {
		return "No applicable tools found for this operation.\n" + formatSkippedSection(plan.Skipped)
	}

	var buf strings.Builder

	fmt.Fprintf(&buf, "\nExecution Plan for '%s' operation%s:\n", operation, planConfigSuffix(plan))

	fmt.Fprintf(&buf, "\nProcess limit: %d\n\n", env.GetMaxParallelWorkers())
	for i, node := range plan.graph() {
		task := node.task
		workingDir := getWorkingDirForTask(task, rootPath)
		commandTemplate := buildCommandTemplate(task)

		fmt.Fprintf(&buf, "  ┌─ %d: %s\n", i+1, task.ToolName)
		if len(node.dependencies) != 0 {
			fmt.Fprintf(&buf, "  │  Depends on: %v\n", taskNumbers(node.dependencies))
		}
		fmt.Fprintf(&buf, "  │  Scope: %s\n", task.OpConfig.Scope)
		if failOn := config.EffectiveFailOn(task.OpConfig, plan.FailOn); failOn != config.DefaultFailOn {
			fmt.Fprintf(&buf, "  │  Fail on: %s\n", failOn)
		}
		fmt.Fprintf(&buf, "  │  Command: %s\n", commandTemplate)
		fmt.Fprintf(&buf, "  │  Working Dir: %s\n", workingDir)

		// Show file lists in detailed mode
		if len(task.Files) == 0 {
			buf.WriteString("  │  Files: whole project\n")
		} else {
			fmt.Fprintf(&buf, "  │  Files (%d):\n", len(task.Files))
			for _, file := range task.Files {
				relPath := makeRelativePath(file, rootPath)
				fmt.Fprintf(&buf, "  │    • %s\n", relPath)
			}
		}
		buf.WriteString("  │\n")
	}

	buf.WriteString(formatSkippedSection(plan.Skipped))

	return buf.String()
}

// ========================================
// JSON Formatter
// ========================================

// JSONFormatter formats the plan in JSON format
type JSONFormatter struct{}

// NewJSONFormatter creates a new JSON formatter
func NewJSONFormatter() *JSONFormatter {
	return &JSONFormatter{}
}

// Format formats the execution plan in JSON mode
func (f *JSONFormatter) Format(plan *ExecutionPlan, rootPath, cwdPath string, operation config.OperationType) string {
	nodes := plan.graph()
	planJSON := PlanJSON{
		Configuration: plan.ConfigName,
		Operation:     string(operation),
		RootPath:      rootPath,
		CwdPath:       cwdPath,
		Tasks:         make([]TaskJSON, 0, len(nodes)),
		Skipped:       make([]SkippedToolJSON, 0, len(plan.Skipped)),
		MaxWorkers:    env.GetMaxParallelWorkers(),
	}

	for _, s := range plan.Skipped {
		planJSON.Skipped = append(planJSON.Skipped, SkippedToolJSON{
			ToolName:  s.ToolName,
			Operation: string(s.Operation),
			Reason:    s.Reason.String(),
			Detail:    s.Detail,
		})
	}

	for i, node := range nodes {
		task := node.task
		planJSON.Tasks = append(planJSON.Tasks, TaskJSON{
			ID:           i + 1,
			DependsOn:    taskNumbers(node.dependencies),
			ToolName:     task.ToolName,
			App:          task.OpConfig.App,
			Args:         task.OpConfig.Args,
			Scope:        string(task.OpConfig.Scope),
			Granularity:  string(config.InferGranularity(task.OpConfig)),
			Arity:        string(config.EffectiveArity(task.OpConfig)),
			Coverage:     string(task.Coverage),
			WorkingDir:   getWorkingDirForTask(task, rootPath),
			Globs:        task.OpConfig.Globs,
			ExcludeGlobs: task.OpConfig.ExcludeGlobs,
			Files:        task.Files,
			FileCount:    len(task.Files),
			FailOn:       string(config.EffectiveFailOn(task.OpConfig, plan.FailOn)),
		})
	}

	// Handle marshal errors gracefully
	jsonBytes, err := json.MarshalIndent(planJSON, "", "  ")
	if err != nil {
		return fmt.Sprintf(`{"error": "Failed to marshal plan: %s"}`, err.Error())
	}

	return string(jsonBytes)
}

func taskNumbers(indices []int) []int {
	if len(indices) == 0 {
		return nil
	}
	numbers := make([]int, len(indices))
	for i, index := range indices {
		numbers[i] = index + 1
	}
	return numbers
}
