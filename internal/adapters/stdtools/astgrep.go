package stdtools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	astGrepCheckID     = "ast-grep"
	astGrepRemediation = "Install ast-grep (`ast-grep` or `sg`) on PATH to run structural code checks."
)

var (
	astGrepGlobs = []string{
		"**/*.{cs,go,py,sh,bash,js,jsx,mjs,cjs,ts,tsx,mts,cts,rb,rs,java,kt,swift,c,cc,cpp,h,hpp}",
	}
	astGrepConfigCandidates = []string{
		"sgconfig.yml",
		"sgconfig.yaml",
	}
)

// AstGrepProvider runs `ast-grep scan` when the repository defines `sgconfig.yml` or `sgconfig.yaml`.
type AstGrepProvider struct {
	Binaries []string
}

// NewAstGrepProvider returns a new AstGrepProvider probing `ast-grep` then `sg`.
func NewAstGrepProvider() *AstGrepProvider {
	return &AstGrepProvider{Binaries: []string{"ast-grep", "sg"}}
}

// Descriptor describes the ast-grep check.
func (p *AstGrepProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        astGrepCheckID,
		Summary:   "Runs ast-grep scan when the repository provides sgconfig.yml",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Surfaces:  []string{"describe", "check"},
		FileGlobs: append([]string(nil), astGrepGlobs...),
		External:  false,
		Trusted:   true,
		Source:    "built-in",
	}
}

// MatchFiles filters supported source code files.
func (p *AstGrepProvider) MatchFiles(files []string) []string {
	return domain.MatchGlobs(files, astGrepGlobs)
}

// Probe verifies repository sgconfig presence and ast-grep/sg binary availability.
func (p *AstGrepProvider) Probe(ctx context.Context, repoCtx domain.RepoContext) domain.CapabilityProbe {
	if repoCtx.RepoRoot != "" && resolveSGConfig(repoCtx.RepoRoot) == "" {
		return domain.CapabilityProbe{
			Available: false,
			Reason:    "not-applicable: repository has no sgconfig.yml or sgconfig.yaml",
		}
	}
	if _, ok := p.findVerifiedBinary(ctx, repoCtx.Env); !ok {
		return capabilityUnavailable("ast-grep (or sg)", astGrepRemediation)
	}
	return domain.CapabilityProbe{Available: true}
}

type astGrepMatch struct {
	RuleID   string `json:"ruleId"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	File     string `json:"file"`
	Range    struct {
		Start struct {
			Line int `json:"line"`
		} `json:"start"`
	} `json:"range"`
}

// Run executes `ast-grep scan --config <sgconfig> --json=compact` on matched files.
func (p *AstGrepProvider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	configPath := resolveSGConfig(repoCtx.RepoRoot)
	if configPath == "" {
		return nil, nil
	}
	bin, ok := p.findVerifiedBinary(ctx, repoCtx.Env)
	if !ok {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": ast-grep (or sg) not found on PATH",
			Remediation: astGrepRemediation,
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
		args := append([]string{"scan", "--config", configPath, "--json=compact"}, existing[start:end]...)
		out, err := runCommand(ctx, repoCtx.RepoRoot, repoCtx.Env, bin, args...)
		if err != nil {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      domain.CapabilityReasonUnavailable + ": ast-grep could not be executed",
				Remediation: astGrepRemediation,
			}
		}
		if strings.TrimSpace(out.Stdout) == "" {
			if out.ExitCode != 0 {
				diags = append(diags, domain.Diagnostic{
					CheckID:     astGrepCheckID,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("ast-grep scan failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
					Remediation: "Verify ast-grep installation and sgconfig.yml configuration.",
				})
				return diags, nil
			}
			continue
		}
		parsed, okParsed := ParseAstGrepJSON(out.Stdout)
		if okParsed {
			if out.ExitCode != 0 && len(parsed) == 0 {
				diags = append(diags, domain.Diagnostic{
					CheckID:     astGrepCheckID,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("ast-grep scan failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
					Remediation: "Verify ast-grep installation and sgconfig.yml configuration.",
				})
				return diags, nil
			}
			diags = append(diags, parsed...)
			continue
		}
		if out.ExitCode != 0 {
			diags = append(diags, domain.Diagnostic{
				CheckID:     astGrepCheckID,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("ast-grep scan failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
				Remediation: "Verify ast-grep installation and sgconfig.yml configuration.",
			})
			return diags, nil
		}
	}
	return diags, nil
}

// findVerifiedBinary resolves an ast-grep binary and verifies `--version` identifies ast-grep,
// avoiding unrelated system utilities such as Linux's shadow `/usr/bin/sg`.
func (p *AstGrepProvider) findVerifiedBinary(ctx context.Context, env []string) (string, bool) {
	for _, candidate := range p.candidateBinaries() {
		bin, ok := lookupBinary(candidate)
		if !ok {
			continue
		}
		out, err := runCommand(ctx, "", env, bin, "--version")
		if err != nil || out.ExitCode != 0 {
			continue
		}
		if strings.Contains(strings.ToLower(out.Stdout+" "+out.Stderr), "ast-grep") {
			return bin, true
		}
	}
	return "", false
}

// ParseAstGrepJSON parses compact JSON array output from `ast-grep scan --json=compact`.
func ParseAstGrepJSON(stdout string) ([]domain.Diagnostic, bool) {
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return nil, true
	}
	if !strings.HasPrefix(trimmed, "[") {
		return nil, false
	}
	var matches []astGrepMatch
	if err := json.Unmarshal([]byte(trimmed), &matches); err != nil {
		return nil, false
	}
	diags := make([]domain.Diagnostic, 0, len(matches))
	for _, m := range matches {
		diags = append(diags, domain.Diagnostic{
			CheckID:     astGrepCheckID,
			Rule:        m.RuleID,
			Severity:    mapAstGrepSeverity(m.Severity),
			File:        filepath.ToSlash(m.File),
			Line:        m.Range.Start.Line + 1,
			Message:     fmt.Sprintf("[%s] %s", m.RuleID, m.Message),
			Remediation: "Address the reported ast-grep rule violation.",
		})
	}
	return diags, true
}

func resolveSGConfig(repoRoot string) string {
	for _, candidate := range astGrepConfigCandidates {
		full := filepath.Join(repoRoot, candidate)
		if _, err := os.Stat(full); err == nil {
			return full
		}
	}
	return ""
}

func mapAstGrepSeverity(raw string) domain.Severity {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "info", "hint":
		return domain.SeverityInfo
	case "warning":
		return domain.SeverityWarning
	default:
		return domain.SeverityError
	}
}

func (p *AstGrepProvider) candidateBinaries() []string {
	if len(p.Binaries) > 0 {
		return p.Binaries
	}
	return []string{"ast-grep", "sg"}
}
