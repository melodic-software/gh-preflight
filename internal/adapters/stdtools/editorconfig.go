package stdtools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	// EditorConfigCheckID identifies the editorconfig check, for example in checkPolicies.
	EditorConfigCheckID     = "editorconfig"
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
	Binary     string
	PolicyPath string
}

// NewEditorConfigProvider returns an EditorConfigProvider. policyPath is the shared checker
// config for a repository without its own, or empty for none.
func NewEditorConfigProvider(policyPath string) *EditorConfigProvider {
	return &EditorConfigProvider{PolicyPath: policyPath}
}

// Descriptor describes the editorconfig check.
func (p *EditorConfigProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        EditorConfigCheckID,
		Summary:   "Verifies changed files conform to repository .editorconfig rules",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Commands:  []string{"describe", "check"},
		Surfaces:  []string{"formatting"},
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

// Probe checks whether the repo defines .editorconfig, a checker config or policy exists, and editorconfig-checker is installed.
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
	if resolveEditorConfigCheckerConfig(repoCtx.RepoRoot) == "" && strings.TrimSpace(p.PolicyPath) == "" {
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
	return findRepoFile(repoRoot, editorconfigConfigCandidates)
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

	options := []string{"-format", "gcc"}
	if policy := resolveFallbackPolicy(repoCtx.RepoRoot, editorconfigConfigCandidates, p.PolicyPath); policy != "" {
		// editorconfig-checker is not relied on to reject a missing or directory config path.
		if info, err := os.Stat(policy); err != nil || info.IsDir() {
			detail := fmt.Sprintf("%v", err)
			if err == nil {
				detail = fmt.Sprintf("%s is a directory", policy)
			}
			return []domain.Diagnostic{{
				CheckID:     EditorConfigCheckID,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("failed to read editorconfig policy: %s", detail),
				Remediation: "Verify the checkPolicies path for editorconfig.",
			}}, nil
		}
		options = append(options, "-config", policy)
	}
	options = append(options, "--")

	return runBatchedTool(ctx, repoCtx, bin, existing, batchToolSpec{
		CheckID:         EditorConfigCheckID,
		ToolLabel:       "editorconfig-checker",
		FailureRule:     editorconfigRule,
		ExecRemediation: editorconfigRemediation,
		FailRemediation: "Fix the reported .editorconfig formatting violation.",
		SkipOnExitZero:  true,
		BuildArgs: func(batch []string) []string {
			return slices.Concat(options, batch)
		},
		ParseOutput: func(out commandOutput) ([]domain.Diagnostic, bool) {
			parsed := ParseEditorConfigGCC(out.Stdout + "\n" + out.Stderr)
			return parsed, len(parsed) > 0
		},
	})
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
				CheckID:     EditorConfigCheckID,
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
				CheckID:     EditorConfigCheckID,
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
