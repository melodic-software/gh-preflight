package domain

import (
	"regexp"
	"strings"
	"time"
)

var workflowRunURLPattern = regexp.MustCompile(`(?i)^https?://[^/\s]+/[^/\s]+/[^/\s]+/actions/runs/(\d+)(?:[/?#].*)?$`)

type WorkflowInputSpec struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required"`
	Type        string   `json:"type,omitempty"`
	Default     string   `json:"default,omitempty"`
	HasDefault  bool     `json:"hasDefault,omitempty"`
	Options     []string `json:"options,omitempty"`
}

type WorkflowSchema struct {
	Name         string                       `json:"name,omitempty"`
	File         string                       `json:"file"`
	Dispatchable bool                         `json:"dispatchable"`
	Inputs       map[string]WorkflowInputSpec `json:"inputs,omitempty"`
}

type RepositoryMetadata struct {
	ID         int64  `json:"id"`
	Visibility string `json:"visibility"`
	Private    bool   `json:"private"`
}

type WorkflowDispatchRequest struct {
	Repo     string            `json:"repo,omitempty"`
	Workflow string            `json:"workflow"`
	Ref      string            `json:"ref,omitempty"`
	Inputs   map[string]string `json:"inputs,omitempty"`
}

type WorkflowDispatchResult struct {
	Workflow string `json:"workflow"`
	Repo     string `json:"repo,omitempty"`
	Ref      string `json:"ref,omitempty"`
	RunURL   string `json:"runUrl,omitempty"`
	Output   string `json:"output,omitempty"`
}

type WatchRunRequest struct {
	Repo     string        `json:"repo,omitempty"`
	RunID    string        `json:"runId"`
	RunURL   string        `json:"runUrl,omitempty"`
	Interval time.Duration `json:"interval,omitempty"`
}

type WatchRunResult struct {
	RunID      string `json:"runId,omitempty"`
	RunURL     string `json:"runUrl,omitempty"`
	Status     string `json:"status,omitempty"`
	Conclusion string `json:"conclusion,omitempty"`
	ExitCode   int    `json:"exitCode"`
	Output     string `json:"output,omitempty"`
}

type DispatchReport struct {
	SchemaVersion   string            `json:"schemaVersion"`
	OK              bool              `json:"ok"`
	DryRun          bool              `json:"dryRun"`
	Repo            string            `json:"repo,omitempty"`
	Workflow        string            `json:"workflow,omitempty"`
	Ref             string            `json:"ref,omitempty"`
	Capability      string            `json:"capability,omitempty"`
	Mode            string            `json:"mode,omitempty"`
	Hold            bool              `json:"hold,omitempty"`
	Watch           bool              `json:"watch,omitempty"`
	WatchTimeout    string            `json:"watchTimeout,omitempty"`
	WatchInterval   string            `json:"watchInterval,omitempty"`
	WatchStatus     string            `json:"watchStatus,omitempty"`
	WatchConclusion string            `json:"watchConclusion,omitempty"`
	DurationMs      int64             `json:"durationMs,omitempty"`
	Inputs          map[string]string `json:"inputs,omitempty"`
	RunID           string            `json:"runId,omitempty"`
	RunURL          string            `json:"runUrl,omitempty"`
	Diagnostics     []Diagnostic      `json:"diagnostics"`
}

func ExtractWorkflowRunID(runURL string) (string, bool) {
	trimmed := strings.TrimSpace(runURL)
	if trimmed == "" {
		return "", false
	}
	matches := workflowRunURLPattern.FindStringSubmatch(trimmed)
	if len(matches) != 2 || matches[1] == "" {
		return "", false
	}
	return matches[1], true
}
