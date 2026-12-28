package stdtools

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	// ShellCheckCheckID identifies the shellcheck check, for example in checkPolicies.
	ShellCheckCheckID     = "shellcheck"
	shellcheckDefaultBin  = "shellcheck"
	shellcheckRemediation = "Install shellcheck on PATH to lint shell scripts."
)

var (
	shellcheckGlobs            = []string{"**/*.{sh,bash}"}
	shellcheckConfigCandidates = []string{".shellcheckrc", "shellcheckrc"}
)

// ShellCheckProvider lints shell scripts via `shellcheck --format=json1`.
type ShellCheckProvider struct {
	Binary     string
	PolicyPath string
}

// NewShellCheckProvider returns a ShellCheckProvider. policyPath is the shared rcfile for
// a repository without its own, or empty for none.
func NewShellCheckProvider(policyPath string) *ShellCheckProvider {
	return &ShellCheckProvider{Binary: shellcheckDefaultBin, PolicyPath: policyPath}
}

// Descriptor describes the shellcheck provider.
func (p *ShellCheckProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        ShellCheckCheckID,
		Summary:   "Lints shell scripts using shellcheck",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Commands:  []string{"describe", "check"},
		Surfaces:  []string{"code"},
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

// Run executes `shellcheck --format=json1` on matched shell files and resolves the files they source.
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

	options := []string{"--format=json1", "--external-sources", "--source-path=SCRIPTDIR"}
	if policy := resolveFallbackPolicy(repoCtx.RepoRoot, shellcheckConfigCandidates, p.PolicyPath); policy != "" {
		options = append(options, "--rcfile="+policy)
	}
	options = append(options, "--")

	return runBatchedTool(ctx, repoCtx, bin, existing, batchToolSpec{
		CheckID:         ShellCheckCheckID,
		ToolLabel:       "shellcheck",
		ExecRemediation: shellcheckRemediation,
		FailRemediation: "Fix the reported shellcheck error or verify .shellcheckrc.",
		SkipOnExitZero:  true,
		BuildArgs: func(batch []string) []string {
			return slices.Concat(options, batch)
		},
		ParseOutput: func(out commandOutput) ([]domain.Diagnostic, bool) {
			return ParseShellCheckJSON1(out.Stdout)
		},
	})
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
			CheckID:     ShellCheckCheckID,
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
