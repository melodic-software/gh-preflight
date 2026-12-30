package stdtools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	actionsLockCheckID     = "actions-lock"
	actionsLockRelPath     = ".github/workflows/actions.lock"
	actionsLockRemediation = "Install the gh-actions-lock extension (`gh extension install github/gh-actions-lock`) and refresh `.github/workflows/actions.lock`."
)

var actionsLockGlobs = []string{
	".github/workflows/*.{yml,yaml}",
	".github/workflows/actions.lock",
	".github/actions/**/action.{yml,yaml}",
}

// ActionsLockProvider verifies GitHub Actions lockfiles with the gh-actions-lock extension.
type ActionsLockProvider struct {
	Binary string
}

// NewActionsLockProvider returns a new ActionsLockProvider.
func NewActionsLockProvider() *ActionsLockProvider {
	return &ActionsLockProvider{Binary: "gh"}
}

// Descriptor describes the actions-lock check.
func (p *ActionsLockProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        actionsLockCheckID,
		Summary:   "Verifies .github/workflows/actions.lock via gh actions-lock, and asks GitHub about its commits when the file changed",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Commands:  []string{"describe", "check"},
		Surfaces:  []string{"workflows", "security"},
		FileGlobs: append([]string(nil), actionsLockGlobs...),
		External:  false,
		Trusted:   true,
		Source:    "built-in",
	}
}

// MatchFiles filters workflow, composite action, and actions.lock paths.
func (p *ActionsLockProvider) MatchFiles(files []string) []string {
	return domain.MatchGlobs(files, actionsLockGlobs)
}

// Probe checks whether the repo uses actions.lock and `gh actions-lock` is installed.
func (p *ActionsLockProvider) Probe(ctx context.Context, repoCtx domain.RepoContext) domain.CapabilityProbe {
	if repoCtx.RepoRoot != "" {
		if _, err := os.Stat(filepath.Join(repoCtx.RepoRoot, filepath.FromSlash(actionsLockRelPath))); err != nil {
			return domain.CapabilityProbe{
				Available: false,
				Reason:    "not-applicable: repository has no .github/workflows/actions.lock",
			}
		}
	}
	bin, ok := lookupBinary(p.binaryName())
	if !ok {
		return capabilityUnavailable("gh", actionsLockRemediation)
	}
	out, err := runCommand(ctx, repoCtx.RepoRoot, repoCtx.Env, bin, "actions-lock", "--version")
	if err != nil || out.ExitCode != 0 {
		return domain.CapabilityProbe{
			Available:   false,
			Reason:      domain.CapabilityReasonUnavailable + ": gh actions-lock extension is not installed",
			Remediation: actionsLockRemediation,
		}
	}
	return domain.CapabilityProbe{Available: true}
}

type actionsLockJSON struct {
	Valid    bool                 `json:"valid"`
	Findings []actionsLockFinding `json:"findings"`
}

type actionsLockFinding struct {
	File        string `json:"file"`
	Workflow    string `json:"workflow"`
	Line        int    `json:"line"`
	Rule        string `json:"rule"`
	Kind        string `json:"kind"`
	Category    string `json:"category"`
	Severity    string `json:"severity"`
	Dependency  string `json:"dependency"`
	Detail      string `json:"detail"`
	Message     string `json:"message"`
	Remediation string `json:"remediation"`
}

// Why: the offline mode cannot tell whether a commit in the lockfile is genuine.
func actionsLockVerification(files []string) []string {
	if slices.Contains(files, actionsLockRelPath) {
		return []string{"--verify", "--no-onboard"}
	}
	return []string{"--verify-local"}
}

func (p *ActionsLockProvider) Run(ctx context.Context, files []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	bin, ok := lookupBinary(p.binaryName())
	if !ok {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": gh not found on PATH",
			Remediation: actionsLockRemediation,
		}
	}

	args := append([]string{"actions-lock", "--json=valid,findings"}, actionsLockVerification(files)...)
	out, err := runCommand(ctx, repoCtx.RepoRoot, repoCtx.Env, bin, args...)
	if err != nil {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": gh actions-lock could not be executed",
			Remediation: actionsLockRemediation,
		}
	}

	if strings.Contains(out.Stderr, "unknown flag") {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": gh actions-lock is too old",
			Remediation: "Run `gh extension upgrade actions-lock`.",
		}
	}

	return ParseActionsLockOutput(out.Stdout, out.Stderr, out.ExitCode), nil
}

// ParseActionsLockOutput parses JSON or text output from `gh actions-lock`.
func ParseActionsLockOutput(stdout string, stderr string, exitCode int) []domain.Diagnostic {
	trimmed := strings.TrimSpace(stdout)
	if strings.HasPrefix(trimmed, "{") {
		var parsed actionsLockJSON
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			diags := make([]domain.Diagnostic, 0, len(parsed.Findings))
			for _, f := range parsed.Findings {
				file := f.File
				if file == "" {
					file = f.Workflow
				}
				rule := f.Category
				if rule == "" {
					rule = f.Rule
				}
				if rule == "" {
					rule = f.Kind
				}
				sev := mapActionsLockSeverity(f.Severity)
				msg := strings.TrimSpace(f.Detail)
				if msg == "" {
					msg = strings.TrimSpace(f.Message)
				}
				if f.Dependency != "" && msg != "" {
					msg = fmt.Sprintf("%s: %s", f.Dependency, msg)
				} else if msg == "" {
					msg = "actions.lock verification finding"
				}
				remediation := strings.TrimSpace(f.Remediation)
				if remediation == "" {
					remediation = "Run `gh actions-lock --no-narrow --no-interactive` to refresh `.github/workflows/actions.lock`."
				}
				diags = append(diags, domain.Diagnostic{
					CheckID:     actionsLockCheckID,
					Rule:        rule,
					Severity:    sev,
					File:        filepath.ToSlash(file),
					Line:        f.Line,
					Message:     msg,
					Remediation: remediation,
				})
			}
			if !parsed.Valid && len(diags) == 0 {
				diags = append(diags, domain.Diagnostic{
					CheckID:     actionsLockCheckID,
					Severity:    domain.SeverityError,
					File:        actionsLockRelPath,
					Message:     fmt.Sprintf("gh actions-lock reported invalid lockfile: %s", firstLine(stderr, stdout)),
					Remediation: "Run `gh actions-lock --no-narrow --no-interactive` to refresh `.github/workflows/actions.lock`.",
				})
			}
			return diags
		}
	}

	if exitCode == 0 {
		return nil
	}
	return []domain.Diagnostic{
		{
			CheckID:     actionsLockCheckID,
			Severity:    domain.SeverityError,
			File:        actionsLockRelPath,
			Message:     fmt.Sprintf("gh actions-lock failed (exit %d): %s", exitCode, firstLine(stderr, stdout)),
			Remediation: "Run `gh actions-lock --no-narrow --no-interactive` to refresh `.github/workflows/actions.lock`.",
		},
	}
}

func (p *ActionsLockProvider) binaryName() string {
	return cmp.Or(p.Binary, "gh")
}

func mapActionsLockSeverity(raw string) domain.Severity {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "warning", "warn":
		return domain.SeverityWarning
	case "info", "informational":
		return domain.SeverityInfo
	default:
		return domain.SeverityError
	}
}
