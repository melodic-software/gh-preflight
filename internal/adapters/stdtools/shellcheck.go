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
	shellcheckCheckID     = "shellcheck"
	shellcheckDefaultBin  = "shellcheck"
	shellcheckRemediation = "Install shellcheck on PATH to lint shell scripts."
)

var shellcheckGlobs = []string{
	"**/*.{sh,bash}",
}

// ShellCheckProvider lints shell scripts via `shellcheck --format=json1`.
type ShellCheckProvider struct {
	Binary string
}

// NewShellCheckProvider returns a new ShellCheckProvider.
func NewShellCheckProvider() *ShellCheckProvider {
	return &ShellCheckProvider{Binary: shellcheckDefaultBin}
}

// Descriptor describes the shellcheck provider.
func (p *ShellCheckProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        shellcheckCheckID,
		Summary:   "Lints shell scripts using shellcheck",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Surfaces:  []string{"describe", "check"},
		FileGlobs: append([]string(nil), shellcheckGlobs...),
		External:  false,
		Trusted:   true,
		Source:    "built-in",
	}
}

// MatchFiles filters shell script files.
func (p *ShellCheckProvider) MatchFiles(files []string) []string {
	return domain.MatchGlobs(files, shellcheckGlobs)
}

// Probe checks whether `shellcheck` is installed on PATH.
func (p *ShellCheckProvider) Probe(_ context.Context, repoCtx domain.RepoContext) domain.CapabilityProbe {
	if rc := runChecksPolicy(repoCtx); rc != nil && isRunCheckDisabled(rc.Shellcheck) {
		return domain.CapabilityProbe{Available: false, Reason: disabledByAutomationNote}
	}
	if _, ok := lookupBinary(p.binaryName()); !ok {
		return capabilityUnavailable(shellcheckDefaultBin, shellcheckRemediation)
	}
	return domain.CapabilityProbe{Available: true}
}

type shellcheckReport struct {
	Comments []struct {
		File    string `json:"file"`
		Line    int    `json:"line"`
		Level   string `json:"level"`
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"comments"`
}

// Run executes `shellcheck --format=json1` on matched shell files.
func (p *ShellCheckProvider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	bin, ok := lookupBinary(p.binaryName())
	if !ok {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": shellcheck not found on PATH",
			Remediation: shellcheckRemediation,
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
		args := append([]string{"--format=json1", "--"}, existing[start:end]...)
		out, err := runCommand(ctx, repoCtx.RepoRoot, repoCtx.Env, bin, args...)
		if err != nil {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      domain.CapabilityReasonUnavailable + ": shellcheck could not be executed",
				Remediation: shellcheckRemediation,
			}
		}
		if out.ExitCode == 0 {
			continue
		}
		parsed, okParsed := ParseShellCheckJSON1(out.Stdout)
		if okParsed && len(parsed) > 0 {
			diags = append(diags, parsed...)
			continue
		}
		diags = append(diags, domain.Diagnostic{
			CheckID:     shellcheckCheckID,
			Severity:    domain.SeverityError,
			Message:     fmt.Sprintf("shellcheck failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
			Remediation: "Fix the reported shellcheck error or verify .shellcheckrc.",
		})
		return diags, nil
	}
	return diags, nil
}

// ParseShellCheckJSON1 parses JSON output from `shellcheck --format=json1`.
func ParseShellCheckJSON1(stdout string) ([]domain.Diagnostic, bool) {
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return nil, true
	}
	var report shellcheckReport
	if err := json.Unmarshal([]byte(trimmed), &report); err != nil {
		return nil, false
	}
	diags := make([]domain.Diagnostic, 0, len(report.Comments))
	for _, c := range report.Comments {
		code := fmt.Sprintf("SC%d", c.Code)
		diags = append(diags, domain.Diagnostic{
			CheckID:     shellcheckCheckID,
			Rule:        code,
			Severity:    domain.SeverityError,
			File:        filepath.ToSlash(strings.TrimPrefix(c.File, "./")),
			Line:        c.Line,
			Message:     fmt.Sprintf("[%s] %s", code, c.Message),
			Remediation: fmt.Sprintf("See https://www.shellcheck.net/wiki/%s", code),
		})
	}
	return diags, true
}

func (p *ShellCheckProvider) binaryName() string {
	if p.Binary != "" {
		return p.Binary
	}
	return shellcheckDefaultBin
}
