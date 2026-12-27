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
	typosCheckID     = "typos"
	typosDefaultBin  = "typos"
	typosRuleTypo    = "spelling"
	typosTypeTypo    = "typo"
	typosRemediation = "Install typos (`cargo install typos-cli` or package manager) to spell-check changed files."
)

var typosGlobs = []string{"**/*"}

// TyposProvider runs spell-checking on changed files via `typos --format json`.
type TyposProvider struct {
	Binary string
}

// NewTyposProvider returns a new TyposProvider.
func NewTyposProvider() *TyposProvider {
	return &TyposProvider{Binary: typosDefaultBin}
}

// Descriptor describes the typos check.
func (p *TyposProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        typosCheckID,
		Summary:   "Spell-checks changed files using typos",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Surfaces:  []string{"describe", "check"},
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

// Run executes `typos --format json` on existing matched files.
func (p *TyposProvider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	bin, ok := lookupBinary(p.binaryName())
	if !ok {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": typos not found on PATH",
			Remediation: typosRemediation,
		}
	}
	existing := filterExistingFiles(repoCtx.RepoRoot, matchedFiles)
	if rc := runChecksPolicy(repoCtx); rc != nil && rc.TyposExclude != "" {
		existing = FilterExcludedGlobs(existing, strings.Fields(rc.TyposExclude))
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
		args := append([]string{"--format", "json", "--"}, existing[start:end]...)
		out, err := runCommand(ctx, repoCtx.RepoRoot, repoCtx.Env, bin, args...)
		if err != nil {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      domain.CapabilityReasonUnavailable + ": typos could not be executed",
				Remediation: typosRemediation,
			}
		}
		if out.ExitCode == 0 {
			continue
		}
		parsed := ParseTyposJSON(out.Stdout)
		if len(parsed) > 0 {
			diags = append(diags, parsed...)
			continue
		}
		diags = append(diags, domain.Diagnostic{
			CheckID:     typosCheckID,
			Severity:    domain.SeverityError,
			Message:     fmt.Sprintf("typos failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
			Remediation: "Verify typos configuration and installation.",
		})
		return diags, nil
	}
	return diags, nil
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
			CheckID:     typosCheckID,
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
	if p.Binary != "" {
		return p.Binary
	}
	return typosDefaultBin
}
