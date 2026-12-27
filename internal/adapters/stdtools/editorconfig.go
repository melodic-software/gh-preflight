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
	editorconfigCheckID     = "editorconfig"
	editorconfigPrimaryBin  = "editorconfig-checker"
	editorconfigAliasBin    = "ec"
	editorconfigFileName    = ".editorconfig"
	editorconfigRule        = "editorconfig-violation"
	editorconfigRemediation = "Install editorconfig-checker on PATH to verify .editorconfig compliance."
)

var (
	editorconfigGlobs            = []string{"**/*"}
	editorconfigConfigCandidates = []string{".editorconfig-checker.json", ".ecrc"}
	editorconfigGCCRe            = regexp.MustCompile(`^(.+?):(\d+):\d+:\s*(?:error|warning):\s*(.+)$`)
	editorconfigPlainRe          = regexp.MustCompile(`^(.+?):\s*(.+)$`)
)

// EditorConfigProvider checks changed files against repository .editorconfig rules.
type EditorConfigProvider struct {
	Binary string
}

// NewEditorConfigProvider returns a new EditorConfigProvider.
func NewEditorConfigProvider() *EditorConfigProvider {
	return &EditorConfigProvider{}
}

// Descriptor describes the editorconfig check.
func (p *EditorConfigProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        editorconfigCheckID,
		Summary:   "Verifies changed files conform to repository .editorconfig rules",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Surfaces:  []string{"describe", "check"},
		FileGlobs: append([]string(nil), editorconfigGlobs...),
		External:  false,
		Trusted:   true,
		Source:    "built-in",
	}
}

// MatchFiles matches all changed files when .editorconfig is present.
func (p *EditorConfigProvider) MatchFiles(files []string) []string {
	return domain.MatchGlobs(files, editorconfigGlobs)
}

// Probe checks whether the repo defines .editorconfig + checker config and editorconfig-checker is installed.
func (p *EditorConfigProvider) Probe(_ context.Context, repoCtx domain.RepoContext) domain.CapabilityProbe {
	if rc := runChecksPolicy(repoCtx); rc != nil && isRunCheckDisabled(rc.Editorconfig) {
		return domain.CapabilityProbe{Available: false, Reason: disabledByAutomationNote}
	}
	if _, err := os.Stat(filepath.Join(repoCtx.RepoRoot, editorconfigFileName)); err != nil {
		return domain.CapabilityProbe{
			Available: false,
			Reason:    "not-applicable: repository has no .editorconfig",
		}
	}
	if resolveEditorConfigCheckerConfig(repoCtx.RepoRoot) == "" {
		return domain.CapabilityProbe{
			Available: false,
			Reason:    "not-applicable: repository has no .editorconfig-checker.json or .ecrc",
		}
	}
	if _, ok := p.resolveBinary(); !ok {
		return capabilityUnavailable(editorconfigPrimaryBin, editorconfigRemediation)
	}
	return domain.CapabilityProbe{Available: true}
}

func resolveEditorConfigCheckerConfig(repoRoot string) string {
	for _, candidate := range editorconfigConfigCandidates {
		full := filepath.Join(repoRoot, candidate)
		if _, err := os.Stat(full); err == nil {
			return full
		}
	}
	return ""
}

// Run executes `editorconfig-checker -format gcc` on matched files.
func (p *EditorConfigProvider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	bin, ok := p.resolveBinary()
	if !ok {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": editorconfig-checker not found on PATH",
			Remediation: editorconfigRemediation,
		}
	}
	existing := filterExistingFiles(repoCtx.RepoRoot, matchedFiles)
	if rc := runChecksPolicy(repoCtx); rc != nil && rc.EditorconfigExclude != "" {
		existing = filterExcludedRegex(existing, rc.EditorconfigExclude)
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
		args := append([]string{"-format", "gcc", "--"}, existing[start:end]...)
		out, err := runCommand(ctx, repoCtx.RepoRoot, repoCtx.Env, bin, args...)
		if err != nil {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      domain.CapabilityReasonUnavailable + ": editorconfig-checker could not be executed",
				Remediation: editorconfigRemediation,
			}
		}
		if out.ExitCode == 0 {
			continue
		}
		combined := out.Stdout + "\n" + out.Stderr
		parsed := ParseEditorConfigGCC(combined)
		if len(parsed) > 0 {
			diags = append(diags, parsed...)
			continue
		}
		diags = append(diags, domain.Diagnostic{
			CheckID:     editorconfigCheckID,
			Rule:        editorconfigRule,
			Severity:    domain.SeverityError,
			Message:     fmt.Sprintf("editorconfig-checker failed (exit %d): %s", out.ExitCode, firstLine(out.Stdout, out.Stderr)),
			Remediation: "Fix the reported .editorconfig formatting violation.",
		})
		return diags, nil
	}
	return diags, nil
}

// ParseEditorConfigGCC parses GCC-format output from `editorconfig-checker -format gcc`.
func ParseEditorConfigGCC(output string) []domain.Diagnostic {
	var diags []domain.Diagnostic
	for _, rawLine := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		if m := editorconfigGCCRe.FindStringSubmatch(trimmed); m != nil {
			lineNum, _ := strconv.Atoi(m[2])
			diags = append(diags, domain.Diagnostic{
				CheckID:     editorconfigCheckID,
				Rule:        editorconfigRule,
				Severity:    domain.SeverityError,
				File:        filepath.ToSlash(strings.TrimPrefix(m[1], "./")),
				Line:        lineNum,
				Message:     m[3],
				Remediation: "Format the file to match .editorconfig.",
			})
			continue
		}
		if m := editorconfigPlainRe.FindStringSubmatch(trimmed); m != nil && !strings.Contains(m[1], " ") {
			diags = append(diags, domain.Diagnostic{
				CheckID:     editorconfigCheckID,
				Rule:        editorconfigRule,
				Severity:    domain.SeverityError,
				File:        filepath.ToSlash(strings.TrimPrefix(m[1], "./")),
				Message:     m[2],
				Remediation: "Format the file to match .editorconfig.",
			})
		}
	}
	return diags
}

func (p *EditorConfigProvider) resolveBinary() (string, bool) {
	if p.Binary != "" {
		return lookupBinary(p.Binary)
	}
	return lookupBinary(editorconfigPrimaryBin, editorconfigAliasBin)
}
