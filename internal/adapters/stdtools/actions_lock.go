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
	actionsLockRefresh     = "Run `gh actions-lock --no-narrow --no-interactive` to refresh `.github/workflows/actions.lock`."
	actionsLockRemediation = "Install the gh-actions-lock extension (`gh extension install github/gh-actions-lock`) and refresh `.github/workflows/actions.lock`."
)

var actionsLockGlobs = []string{
	".github/workflows/*.{yml,yaml}",
	".github/workflows/actions.lock",
	".github/actions/**/action.{yml,yaml}",
}

type ActionsLockProvider struct {
	Binary string
}

func NewActionsLockProvider() *ActionsLockProvider {
	return &ActionsLockProvider{Binary: "gh"}
}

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

func (p *ActionsLockProvider) MatchFiles(files []string) []string {
	return domain.MatchGlobs(files, actionsLockGlobs)
}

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

	if out.Stdout == "" && strings.Contains(out.Stderr, "authentication token not found for host") {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": " + firstLine(out.Stderr) + "; the lock file was not judged",
			Remediation: "Run `gh auth login` or set `GH_TOKEN`, then run the check again.",
		}
	}

	return ParseActionsLockOutput(out.Stdout, out.Stderr, out.ExitCode), nil
}

func ParseActionsLockOutput(stdout string, stderr string, exitCode int) []domain.Diagnostic {
	trimmed := strings.TrimSpace(stdout)
	var report actionsLockJSON
	if strings.HasPrefix(trimmed, "{") && json.Unmarshal([]byte(trimmed), &report) == nil {
		return report.diagnostics(firstLine(stderr, stdout))
	}
	if exitCode == 0 {
		return nil
	}
	return []domain.Diagnostic{actionsLockFailure(fmt.Sprintf("failed (exit %d): %s", exitCode, firstLine(stderr, stdout)))}
}

func (report actionsLockJSON) diagnostics(output string) []domain.Diagnostic {
	if !report.Valid && len(report.Findings) == 0 {
		return []domain.Diagnostic{actionsLockFailure("reported invalid lockfile: " + output)}
	}
	diags := make([]domain.Diagnostic, len(report.Findings))
	for i, finding := range report.Findings {
		diags[i] = finding.diagnostic()
	}
	return diags
}

func (f actionsLockFinding) diagnostic() domain.Diagnostic {
	message := cmp.Or(strings.TrimSpace(f.Detail), strings.TrimSpace(f.Message))
	switch {
	case message == "":
		message = "actions.lock verification finding"
	case f.Dependency != "":
		message = f.Dependency + ": " + message
	}
	return domain.Diagnostic{
		CheckID:     actionsLockCheckID,
		Rule:        cmp.Or(f.Category, f.Rule, f.Kind),
		Severity:    mapActionsLockSeverity(f.Severity),
		File:        filepath.ToSlash(cmp.Or(f.File, f.Workflow)),
		Line:        f.Line,
		Message:     message,
		Remediation: cmp.Or(strings.TrimSpace(f.Remediation), actionsLockRefresh),
	}
}

func actionsLockFailure(problem string) domain.Diagnostic {
	return domain.Diagnostic{
		CheckID:     actionsLockCheckID,
		Severity:    domain.SeverityError,
		File:        actionsLockRelPath,
		Message:     "gh actions-lock " + problem,
		Remediation: actionsLockRefresh,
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
