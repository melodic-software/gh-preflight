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
	zizmorCheckID     = "zizmor"
	zizmorRemediation = "Install zizmor on PATH to run offline GitHub Actions security audits."
)

var (
	zizmorGlobs = []string{
		".github/workflows/*.{yml,yaml}",
		".github/actions/**/action.{yml,yaml}",
		".github/dependabot.{yml,yaml}",
		"action.{yml,yaml}",
	}
	zizmorConfigCandidates = []string{
		".github/zizmor.yaml",
		".github/zizmor.yml",
	}
)

// ZizmorProvider runs offline GitHub Actions security audits via `zizmor --offline`.
type ZizmorProvider struct {
	Binary string
}

// NewZizmorProvider returns a new ZizmorProvider.
func NewZizmorProvider() *ZizmorProvider {
	return &ZizmorProvider{Binary: "zizmor"}
}

// Descriptor describes the zizmor check (fast and full profiles; zero cost when no workflows changed).
func (p *ZizmorProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        zizmorCheckID,
		Summary:   "Runs zizmor --offline security audits on GitHub Actions files",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Surfaces:  []string{"describe", "check"},
		FileGlobs: append([]string(nil), zizmorGlobs...),
		External:  false,
		Trusted:   true,
		Source:    "built-in",
	}
}

// MatchFiles filters workflow, action, and dependabot YAML files.
func (p *ZizmorProvider) MatchFiles(files []string) []string {
	return MatchGlobs(files, zizmorGlobs)
}

// Probe checks whether `zizmor` is installed on PATH.
func (p *ZizmorProvider) Probe(_ context.Context, _ domain.RepoContext) domain.CapabilityProbe {
	if _, ok := lookupBinary(p.binaryName()); !ok {
		return capabilityUnavailable("zizmor", zizmorRemediation)
	}
	return domain.CapabilityProbe{Available: true}
}

type zizmorFinding struct {
	Ident          string `json:"ident"`
	Desc           string `json:"desc"`
	URL            string `json:"url"`
	Determinations struct {
		Severity string `json:"severity"`
	} `json:"determinations"`
	Locations []struct {
		Symbolic struct {
			Key struct {
				Local struct {
					VerbatimPath string `json:"verbatim_path"`
				} `json:"Local"`
			} `json:"key"`
		} `json:"symbolic"`
		Concrete struct {
			Location struct {
				StartPoint struct {
					Row int `json:"row"`
				} `json:"start_point"`
			} `json:"location"`
		} `json:"concrete"`
	} `json:"locations"`
}

// Run executes `zizmor --offline` on matched workflow/action files.
func (p *ZizmorProvider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	bin, ok := lookupBinary(p.binaryName())
	if !ok {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": zizmor not found on PATH",
			Remediation: zizmorRemediation,
		}
	}
	existing := filterExistingFiles(repoCtx.RepoRoot, matchedFiles)
	if len(existing) == 0 {
		return nil, nil
	}

	configPath := resolveRepoZizmorConfig(repoCtx.RepoRoot)
	var diags []domain.Diagnostic
	for start := 0; start < len(existing); start += commandBatchSize {
		end := start + commandBatchSize
		if end > len(existing) {
			end = len(existing)
		}
		args := []string{"--offline", "--no-progress", "--quiet", "--format", "json"}
		if configPath != "" {
			args = append(args, "--config", configPath)
		}
		args = append(args, "--")
		args = append(args, existing[start:end]...)

		out, err := runCommand(ctx, repoCtx.RepoRoot, repoCtx.Env, bin, args...)
		if err != nil {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      domain.CapabilityReasonUnavailable + ": zizmor could not be executed",
				Remediation: zizmorRemediation,
			}
		}
		if strings.TrimSpace(out.Stdout) == "" {
			if out.ExitCode != 0 {
				diags = append(diags, domain.Diagnostic{
					CheckID:     zizmorCheckID,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("zizmor failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
					Remediation: "Verify zizmor installation and any repository zizmor config.",
				})
				return diags, nil
			}
			continue
		}
		parsed, okParsed := ParseZizmorJSON(out.Stdout)
		if okParsed {
			if out.ExitCode != 0 && len(parsed) == 0 {
				diags = append(diags, domain.Diagnostic{
					CheckID:     zizmorCheckID,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("zizmor failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
					Remediation: "Verify zizmor installation and any repository zizmor config.",
				})
				return diags, nil
			}
			diags = append(diags, parsed...)
			continue
		}
		if out.ExitCode != 0 {
			diags = append(diags, domain.Diagnostic{
				CheckID:     zizmorCheckID,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("zizmor failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
				Remediation: "Verify zizmor installation and any repository zizmor config.",
			})
			return diags, nil
		}
	}
	return diags, nil
}

// ParseZizmorJSON parses JSON output from `zizmor --format json`.
func ParseZizmorJSON(stdout string) ([]domain.Diagnostic, bool) {
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return nil, true
	}
	if !strings.HasPrefix(trimmed, "[") {
		return nil, false
	}
	var findings []zizmorFinding
	if err := json.Unmarshal([]byte(trimmed), &findings); err != nil {
		return nil, false
	}
	diags := make([]domain.Diagnostic, 0, len(findings))
	for _, item := range findings {
		file := ""
		line := 0
		if len(item.Locations) > 0 {
			file = filepath.ToSlash(item.Locations[0].Symbolic.Key.Local.VerbatimPath)
			line = item.Locations[0].Concrete.Location.StartPoint.Row + 1
		}
		remediation := "Address the zizmor workflow security finding."
		if item.URL != "" {
			remediation = "See " + item.URL
		}
		diags = append(diags, domain.Diagnostic{
			CheckID:     zizmorCheckID,
			Rule:        item.Ident,
			Severity:    mapZizmorSeverity(item.Determinations.Severity),
			File:        file,
			Line:        line,
			Message:     fmt.Sprintf("[%s] %s", item.Ident, item.Desc),
			Remediation: remediation,
		})
	}
	return diags, true
}

func resolveRepoZizmorConfig(repoRoot string) string {
	for _, candidate := range zizmorConfigCandidates {
		full := filepath.Join(repoRoot, filepath.FromSlash(candidate))
		if _, err := os.Stat(full); err == nil {
			return full
		}
	}
	return ""
}

func mapZizmorSeverity(raw string) domain.Severity {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "informational":
		return domain.SeverityInfo
	case "low":
		return domain.SeverityWarning
	default:
		return domain.SeverityError
	}
}

func (p *ZizmorProvider) binaryName() string {
	if p.Binary != "" {
		return p.Binary
	}
	return "zizmor"
}
