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
		Surfaces:  []string{"describe", "check"},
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

	var diags []domain.Diagnostic
	for start := 0; start < len(existing); start += commandBatchSize {
		end := start + commandBatchSize
		if end > len(existing) {
			end = len(existing)
		}
		args := append([]string{"-format", "{{json .}}", "--"}, existing[start:end]...)
		out, err := runCommand(ctx, repoCtx.RepoRoot, repoCtx.Env, bin, args...)
		if err != nil {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      domain.CapabilityReasonUnavailable + ": actionlint could not be executed",
				Remediation: actionlintRemediation,
			}
		}
		if strings.TrimSpace(out.Stdout) == "" {
			if out.ExitCode != 0 {
				diags = append(diags, domain.Diagnostic{
					CheckID:     actionlintCheckID,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("actionlint failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
					Remediation: "Run `actionlint` directly to inspect workflow syntax errors.",
				})
				return diags, nil
			}
			continue
		}
		parsed, okParsed := ParseActionlintJSON(out.Stdout)
		if okParsed {
			if out.ExitCode != 0 && len(parsed) == 0 {
				diags = append(diags, domain.Diagnostic{
					CheckID:     actionlintCheckID,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("actionlint failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
					Remediation: "Run `actionlint` directly to inspect workflow syntax errors.",
				})
				return diags, nil
			}
			diags = append(diags, parsed...)
			continue
		}
		if out.ExitCode != 0 {
			diags = append(diags, domain.Diagnostic{
				CheckID:     actionlintCheckID,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("actionlint failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
				Remediation: "Run `actionlint` directly to inspect workflow syntax errors.",
			})
			return diags, nil
		}
	}
	return diags, nil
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
