package stdtools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	// TyposCheckID identifies the typos check, for example in checkPolicies.
	TyposCheckID     = "typos"
	typosDefaultBin  = "typos"
	typosRuleTypo    = "spelling"
	typosTypeTypo    = "typo"
	typosRemediation = "Install typos to spell-check changed files: mise use -g typos"
)

var typosGlobs = []string{"**/*"}

// TyposProvider runs spell-checking on changed files via `typos --format json`.
type TyposProvider struct {
	Binary         string
	BaselineConfig string
}

// NewTyposProvider returns a TyposProvider. baselineConfig is the policy file that applies
// to every repository, or empty for the repository's own config alone.
func NewTyposProvider(baselineConfig string) *TyposProvider {
	return &TyposProvider{Binary: typosDefaultBin, BaselineConfig: baselineConfig}
}

// Descriptor describes the typos check.
func (p *TyposProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        TyposCheckID,
		Summary:   "Spell-checks changed files using typos",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Commands:  []string{"describe", "check"},
		Surfaces:  []string{"docs", "code"},
		FileGlobs: append([]string(nil), typosGlobs...),
		External:  false,
		Trusted:   true,
		Source:    "built-in",
	}
}

// MatchFiles filters all files for typos (typos applies repository _typos.toml ignores natively).
func (p *TyposProvider) MatchFiles(files []string) []string {
	return domain.MatchGlobs(files, typosGlobs)
}

// Probe checks whether `typos` is available on PATH.
func (p *TyposProvider) Probe(_ context.Context, repoCtx domain.RepoContext) domain.CapabilityProbe {
	if rc := runChecksPolicy(repoCtx); rc != nil && isRunCheckDisabled(rc.Typos) {
		return domain.CapabilityProbe{Available: false, Reason: disabledByAutomationNote}
	}
	if _, ok := lookupBinary(p.binaryName()); !ok {
		return capabilityUnavailable(typosDefaultBin, typosRemediation)
	}
	return domain.CapabilityProbe{Available: true}
}

type typosJSONRecord struct {
	Type        string   `json:"type"`
	Path        string   `json:"path"`
	LineNum     int      `json:"line_num"`
	Typo        string   `json:"typo"`
	Corrections []string `json:"corrections"`
}

func (p *TyposProvider) WithoutExcluded(matchedFiles []string, repoCtx domain.RepoContext) []string {
	existing := filterExistingFiles(repoCtx.RepoRoot, matchedFiles)
	if rc := runChecksPolicy(repoCtx); rc != nil && rc.TyposExclude != "" {
		return FilterExcludedGlobs(existing, strings.Fields(rc.TyposExclude))
	}
	return existing
}

// Run executes `typos --format json` on existing matched files.
func (p *TyposProvider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	bin, ok := lookupBinary(p.binaryName())
	if !ok {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": typos not found on PATH",
			Remediation: typosRemediation,
		}
	}
	existing := p.WithoutExcluded(matchedFiles, repoCtx)
	if len(existing) == 0 {
		return nil, nil
	}

	// typos checks a file named on the command line even if it is excluded or binary, unless --force-exclude is set:
	// https://github.com/crate-ci/typos/blob/master/docs/reference.md#filesextend-exclude
	options := []string{"--format", "json", "--force-exclude"}
	if p.BaselineConfig != "" {
		options = append(options, "--config", p.BaselineConfig)
	}
	options = append(options, "--")

	return runBatchedTool(ctx, repoCtx, bin, existing, batchToolSpec{
		CheckID:         TyposCheckID,
		ToolLabel:       "typos",
		ExecRemediation: typosRemediation,
		FailRemediation: "Verify typos configuration and installation.",
		SkipOnExitZero:  true,
		BuildArgs: func(batch []string) []string {
			return slices.Concat(options, batch)
		},
		ParseOutput: func(out commandOutput) ([]domain.Diagnostic, bool) {
			parsed := ParseTyposJSON(out.Stdout)
			return parsed, len(parsed) > 0
		},
	})
}

// ParseTyposJSON parses newline-delimited JSON records from `typos --format json`.
func ParseTyposJSON(stdout string) []domain.Diagnostic {
	var diags []domain.Diagnostic
	for _, rawLine := range strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
			continue
		}
		var rec typosJSONRecord
		if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
			continue
		}
		if rec.Type != typosTypeTypo || rec.Typo == "" {
			continue
		}
		suggestions := strings.Join(rec.Corrections, ", ")
		msg := fmt.Sprintf("`%s` looks like a typo", rec.Typo)
		remediation := "Correct the spelling or register legitimate domain identifiers in _typos.toml."
		if suggestions != "" {
			msg = fmt.Sprintf("`%s` should be %s", rec.Typo, suggestions)
			remediation = fmt.Sprintf("Replace `%s` with %s (or add a legitimate identifier to _typos.toml).", rec.Typo, suggestions)
		}
		diags = append(diags, domain.Diagnostic{
			CheckID:     TyposCheckID,
			Rule:        typosRuleTypo,
			Severity:    domain.SeverityError,
			File:        filepath.ToSlash(strings.TrimPrefix(rec.Path, "./")),
			Line:        rec.LineNum,
			Message:     msg,
			Remediation: remediation,
		})
	}
	return diags
}

func (p *TyposProvider) binaryName() string {
	return cmp.Or(p.Binary, typosDefaultBin)
}
