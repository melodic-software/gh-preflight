package stdtools

import (
	"cmp"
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
	markdownlintDefaultBin  = "markdownlint-cli2"
	markdownlintRemediation = "Install markdownlint-cli2 to lint Markdown files: mise use -g markdownlint-cli2"
)

var (
	markdownlintGlobs            = []string{"**/*.md"}
	markdownlintConfigCandidates = []string{
		domain.MarkdownlintConfigFile,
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
	BaselineConfig string
	Binary         string
}

// NewMarkdownlintProvider applies an optional base configuration beneath repository settings.
func NewMarkdownlintProvider(baselineConfig string) *MarkdownlintProvider {
	return &MarkdownlintProvider{Binary: markdownlintDefaultBin, BaselineConfig: baselineConfig}
}

// Descriptor describes the markdownlint check.
func (p *MarkdownlintProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        domain.MarkdownlintCheckID,
		Summary:   "Lints Markdown files using markdownlint-cli2",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Commands:  []string{"describe", "check"},
		Surfaces:  []string{"docs"},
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
	if p.BaselineConfig == "" && !hasRepoMarkdownlintConfig(repoCtx.RepoRoot) {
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

func (p *MarkdownlintProvider) WithoutExcluded(matchedFiles []string, repoCtx domain.RepoContext) []string {
	existing := filterExistingFiles(repoCtx.RepoRoot, matchedFiles)
	if rc := runChecksPolicy(repoCtx); rc != nil && rc.MarkdownExtraGlobs != "" {
		return FilterExcludedGlobs(existing, parseNegatedGlobs(rc.MarkdownExtraGlobs))
	}
	return existing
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
	existing := p.WithoutExcluded(matchedFiles, repoCtx)
	if len(existing) == 0 {
		return nil, nil
	}

	return runBatchedTool(ctx, repoCtx, bin, existing, batchToolSpec{
		CheckID:         domain.MarkdownlintCheckID,
		ToolLabel:       "markdownlint-cli2",
		ExecRemediation: markdownlintRemediation,
		FailRemediation: "Fix the Markdown lint error or verify .markdownlint-cli2.jsonc.",
		SkipOnExitZero:  true,
		BuildArgs: func(batch []string) []string {
			if p.BaselineConfig == "" {
				return batch
			}
			return append([]string{"--config", p.BaselineConfig, "--no-globs"}, batch...)
		},
		ParseOutput: func(out commandOutput) ([]domain.Diagnostic, bool) {
			parsed := ParseMarkdownlintOutput(out.Stderr + "\n" + out.Stdout)
			return parsed, len(parsed) > 0
		},
	})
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
			CheckID:     domain.MarkdownlintCheckID,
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
	return cmp.Or(p.Binary, markdownlintDefaultBin)
}
