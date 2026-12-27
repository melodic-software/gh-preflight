package stdtools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	markdownlintCheckID     = "markdownlint"
	markdownlintDefaultBin  = "markdownlint-cli2"
	markdownlintRemediation = "Install markdownlint-cli2 on PATH to lint Markdown files."
)

var (
	markdownlintGlobs            = []string{"**/*.md"}
	markdownlintConfigCandidates = []string{
		".markdownlint-cli2.jsonc",
		".markdownlint-cli2.yaml",
		".markdownlint-cli2.yml",
		".markdownlint-cli2.cjs",
		".markdownlint-cli2.mjs",
		".markdownlint.jsonc",
		".markdownlint.json",
		".markdownlint.yaml",
		".markdownlint.yml",
	}
	markdownlintLineRe = regexp.MustCompile(`^(.+?):(\d+)(?::\d+)?\s+(?:error\s+)?([A-Z]+\d+(?:/[A-Za-z0-9-]+)?)\s+(.+)$`)
)

// MarkdownlintProvider lints Markdown files via `markdownlint-cli2`.
type MarkdownlintProvider struct {
	Binary string
}

// NewMarkdownlintProvider returns a new MarkdownlintProvider.
func NewMarkdownlintProvider() *MarkdownlintProvider {
	return &MarkdownlintProvider{Binary: markdownlintDefaultBin}
}

// Descriptor describes the markdownlint check.
func (p *MarkdownlintProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        markdownlintCheckID,
		Summary:   "Lints Markdown files using markdownlint-cli2",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Surfaces:  []string{"describe", "check"},
		FileGlobs: append([]string(nil), markdownlintGlobs...),
		External:  false,
		Trusted:   true,
		Source:    "built-in",
	}
}

// MatchFiles filters Markdown files.
func (p *MarkdownlintProvider) MatchFiles(files []string) []string {
	return domain.MatchGlobs(files, markdownlintGlobs)
}

// Probe checks whether the repo configures markdownlint and `markdownlint-cli2` is installed.
func (p *MarkdownlintProvider) Probe(_ context.Context, repoCtx domain.RepoContext) domain.CapabilityProbe {
	if rc := runChecksPolicy(repoCtx); rc != nil && isRunCheckDisabled(rc.Markdown) {
		return domain.CapabilityProbe{Available: false, Reason: disabledByAutomationNote}
	}
	if !hasRepoMarkdownlintConfig(repoCtx.RepoRoot) {
		return domain.CapabilityProbe{
			Available: false,
			Reason:    "not-applicable: repository has no markdownlint configuration",
		}
	}
	if _, ok := lookupBinary(p.binaryName()); !ok {
		return capabilityUnavailable(markdownlintDefaultBin, markdownlintRemediation)
	}
	return domain.CapabilityProbe{Available: true}
}

func hasRepoMarkdownlintConfig(repoRoot string) bool {
	for _, candidate := range markdownlintConfigCandidates {
		if _, err := os.Stat(filepath.Join(repoRoot, candidate)); err == nil {
			return true
		}
	}
	return false
}

// Run executes `markdownlint-cli2` on matched Markdown files.
func (p *MarkdownlintProvider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	bin, ok := lookupBinary(p.binaryName())
	if !ok {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": markdownlint-cli2 not found on PATH",
			Remediation: markdownlintRemediation,
		}
	}
	existing := filterExistingFiles(repoCtx.RepoRoot, matchedFiles)
	if rc := runChecksPolicy(repoCtx); rc != nil && rc.MarkdownExtraGlobs != "" {
		existing = FilterExcludedGlobs(existing, parseNegatedGlobs(rc.MarkdownExtraGlobs))
	}
	if len(existing) == 0 {
		return nil, nil
	}

	var diags []domain.Diagnostic
	for start := 0; start < len(existing); start += commandBatchSize {
		end := start + commandBatchSize
		if end > len(existing) {
			end = len(existing)
		}
		out, err := runCommand(ctx, repoCtx.RepoRoot, repoCtx.Env, bin, existing[start:end]...)
		if err != nil {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      domain.CapabilityReasonUnavailable + ": markdownlint-cli2 could not be executed",
				Remediation: markdownlintRemediation,
			}
		}
		if out.ExitCode == 0 {
			continue
		}
		combined := out.Stderr + "\n" + out.Stdout
		parsed := ParseMarkdownlintOutput(combined)
		if len(parsed) > 0 {
			diags = append(diags, parsed...)
			continue
		}
		diags = append(diags, domain.Diagnostic{
			CheckID:     markdownlintCheckID,
			Severity:    domain.SeverityError,
			Message:     fmt.Sprintf("markdownlint-cli2 failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
			Remediation: "Fix the Markdown lint error or verify .markdownlint-cli2.jsonc.",
		})
		return diags, nil
	}
	return diags, nil
}

// ParseMarkdownlintOutput parses finding lines emitted by `markdownlint-cli2`.
func ParseMarkdownlintOutput(output string) []domain.Diagnostic {
	var diags []domain.Diagnostic
	for _, rawLine := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		m := markdownlintLineRe.FindStringSubmatch(trimmed)
		if m == nil {
			continue
		}
		lineNum, _ := strconv.Atoi(m[2])
		rule := m[3]
		diags = append(diags, domain.Diagnostic{
			CheckID:     markdownlintCheckID,
			Rule:        rule,
			Severity:    domain.SeverityError,
			File:        filepath.ToSlash(strings.TrimPrefix(m[1], "./")),
			Line:        lineNum,
			Message:     fmt.Sprintf("[%s] %s", rule, m[4]),
			Remediation: "Fix the reported Markdown formatting rule.",
		})
	}
	return diags
}

func (p *MarkdownlintProvider) binaryName() string {
	if p.Binary != "" {
		return p.Binary
	}
	return markdownlintDefaultBin
}
