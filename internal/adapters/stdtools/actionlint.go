package stdtools

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	actionlintCheckID     = "actionlint"
	actionlintRemediation = "Install actionlint on PATH to lint GitHub Actions workflows."
)

var actionlintGlobs = []string{
	".github/workflows/*.{yml,yaml}",
}

// ActionlintProvider lints GitHub Actions workflow YAML files via `actionlint`.
type ActionlintProvider struct {
	Binary string
}

// NewActionlintProvider returns a new ActionlintProvider.
func NewActionlintProvider() *ActionlintProvider {
	return &ActionlintProvider{Binary: "actionlint"}
}

// Descriptor describes the actionlint check.
func (p *ActionlintProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        actionlintCheckID,
		Summary:   "Lints GitHub Actions workflow files with actionlint",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Commands:  []string{"describe", "check"},
		Surfaces:  []string{"workflows"},
		FileGlobs: append([]string(nil), actionlintGlobs...),
		External:  false,
		Trusted:   true,
		Source:    "built-in",
	}
}

// MatchFiles filters `.github/workflows/*.{yml,yaml}` paths.
func (p *ActionlintProvider) MatchFiles(files []string) []string {
	return domain.MatchGlobs(files, actionlintGlobs)
}

// Probe checks whether `actionlint` is available on PATH.
func (p *ActionlintProvider) Probe(_ context.Context, _ domain.RepoContext) domain.CapabilityProbe {
	if _, ok := lookupBinary(p.binaryName()); !ok {
		return capabilityUnavailable("actionlint", actionlintRemediation)
	}
	return domain.CapabilityProbe{Available: true}
}

type actionlintEntry struct {
	Message  string `json:"message"`
	Filepath string `json:"filepath"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Kind     string `json:"kind"`
}

// Run executes `actionlint -format '{{json .}}'` on existing matched workflow files.
func (p *ActionlintProvider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	bin, ok := lookupBinary(p.binaryName())
	if !ok {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": actionlint not found on PATH",
			Remediation: actionlintRemediation,
		}
	}
	existing := filterExistingFiles(repoCtx.RepoRoot, matchedFiles)
	if len(existing) == 0 {
		return nil, nil
	}

	return runBatchedTool(ctx, repoCtx, bin, existing, batchToolSpec{
		CheckID:         actionlintCheckID,
		ToolLabel:       "actionlint",
		ExecRemediation: actionlintRemediation,
		FailRemediation: "Run `actionlint` directly to inspect workflow syntax errors.",
		BuildArgs: func(batch []string) []string {
			return append([]string{"-format", "{{json .}}", "--"}, batch...)
		},
		ParseOutput: func(out commandOutput) ([]domain.Diagnostic, bool) {
			return ParseActionlintJSON(out.Stdout)
		},
	})
}

// ParseActionlintJSON parses `actionlint -format '{{json .}}'` JSON output.
func ParseActionlintJSON(stdout string) ([]domain.Diagnostic, bool) {
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return nil, true
	}
	if !strings.HasPrefix(trimmed, "[") {
		return nil, false
	}
	var entries []actionlintEntry
	if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
		return nil, false
	}
	diags := make([]domain.Diagnostic, 0, len(entries))
	for _, entry := range entries {
		msg := entry.Message
		if entry.Kind != "" {
			msg = fmt.Sprintf("[%s] %s", entry.Kind, entry.Message)
		}
		diags = append(diags, domain.Diagnostic{
			CheckID:     actionlintCheckID,
			Rule:        entry.Kind,
			Severity:    domain.SeverityError,
			File:        filepath.ToSlash(entry.Filepath),
			Line:        entry.Line,
			Message:     msg,
			Remediation: "Fix the reported GitHub Actions workflow issue.",
		})
	}
	return diags, true
}

func (p *ActionlintProvider) binaryName() string {
	if p.Binary != "" {
		return p.Binary
	}
	return "actionlint"
}
