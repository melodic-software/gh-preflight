package stdtools

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	shfmtCheckID     = "shfmt"
	shfmtDefaultBin  = "shfmt"
	shfmtFormatRule  = "shfmt-format"
	shfmtSyntaxRule  = "shfmt-syntax"
	shfmtRemediation = "Install shfmt on PATH to check shell script formatting."
)

var (
	shfmtGlobs    = []string{"**/*.{sh,bash}"}
	shfmtHunkRe   = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)
	shfmtSyntaxRe = regexp.MustCompile(`^(.+?):(\d+):(\d+):\s*(.+)$`)
)

// ShfmtProvider checks shell script formatting in read-only diff mode via `shfmt -d`,
// omitting printer flags so repository `.editorconfig` formatting rules apply.
type ShfmtProvider struct {
	Binary string
}

// NewShfmtProvider returns a new ShfmtProvider.
func NewShfmtProvider() *ShfmtProvider {
	return &ShfmtProvider{Binary: shfmtDefaultBin}
}

// Descriptor describes the shfmt provider.
func (p *ShfmtProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        shfmtCheckID,
		Summary:   "Checks shell script formatting using shfmt (respecting .editorconfig)",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Surfaces:  []string{"describe", "check"},
		FileGlobs: append([]string(nil), shfmtGlobs...),
		External:  false,
		Trusted:   true,
		Source:    "built-in",
	}
}

// MatchFiles filters shell script files.
func (p *ShfmtProvider) MatchFiles(files []string) []string {
	return domain.MatchGlobs(files, shfmtGlobs)
}

// Probe checks whether `shfmt` is enabled and installed on PATH.
func (p *ShfmtProvider) Probe(_ context.Context, repoCtx domain.RepoContext) domain.CapabilityProbe {
	if rc := runChecksPolicy(repoCtx); rc != nil && isRunCheckDisabled(rc.Shfmt) {
		return domain.CapabilityProbe{Available: false, Reason: disabledByAutomationNote}
	}
	if _, ok := lookupBinary(p.binaryName()); !ok {
		return capabilityUnavailable(shfmtDefaultBin, shfmtRemediation)
	}
	return domain.CapabilityProbe{Available: true}
}

// Run executes `shfmt -d -- <files...>` in read-only diff mode on matched shell files.
func (p *ShfmtProvider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	bin, ok := lookupBinary(p.binaryName())
	if !ok {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": shfmt not found on PATH",
			Remediation: shfmtRemediation,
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
		// No -i/-ci/-bn flags: any printer flag makes shfmt ignore the repo's .editorconfig.
		args := append([]string{"-d", "--"}, existing[start:end]...)
		out, err := runCommand(ctx, repoCtx.RepoRoot, repoCtx.Env, bin, args...)
		if err != nil {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      domain.CapabilityReasonUnavailable + ": shfmt could not be executed",
				Remediation: shfmtRemediation,
			}
		}
		if out.ExitCode == 0 {
			continue
		}
		parsed := ParseShfmtOutput(out.Stdout, out.Stderr)
		if len(parsed) > 0 {
			diags = append(diags, parsed...)
			continue
		}
		diags = append(diags, domain.Diagnostic{
			CheckID:     shfmtCheckID,
			Rule:        shfmtFormatRule,
			Severity:    domain.SeverityError,
			Message:     fmt.Sprintf("shfmt failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
			Remediation: "Run 'shfmt -w' to format shell scripts according to .editorconfig.",
		})
		return diags, nil
	}
	return diags, nil
}

// ParseShfmtOutput parses unified diffs from stdout and syntax errors from stderr
// emitted by `shfmt -d`.
func ParseShfmtOutput(stdout string, stderr string) []domain.Diagnostic {
	var diags []domain.Diagnostic
	diags = append(diags, parseShfmtDiff(stdout)...)
	diags = append(diags, parseShfmtSyntaxErrors(stderr)...)
	return diags
}

func parseShfmtDiff(stdout string) []domain.Diagnostic {
	var diags []domain.Diagnostic
	var currentFile string
	var currentLine int
	var hasFile bool

	flush := func() {
		if !hasFile || currentFile == "" {
			return
		}
		diags = append(diags, domain.Diagnostic{
			CheckID:     shfmtCheckID,
			Rule:        shfmtFormatRule,
			Severity:    domain.SeverityError,
			File:        currentFile,
			Line:        currentLine,
			Message:     "shell script formatting does not match shfmt (.editorconfig)",
			Remediation: fmt.Sprintf("Run 'shfmt -w -- %s' to format according to .editorconfig.", currentFile),
		})
		currentFile = ""
		currentLine = 0
		hasFile = false
	}

	for _, rawLine := range strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(rawLine, "diff "):
			flush()
			hasFile = true
		case hasFile && strings.HasPrefix(rawLine, "+++ "):
			path := strings.TrimPrefix(rawLine, "+++ ")
			if tab := strings.IndexByte(path, '\t'); tab != -1 {
				path = path[:tab]
			}
			currentFile = normalizeShfmtPath(path)
		case hasFile && currentLine == 0 && strings.HasPrefix(rawLine, "@@ "):
			if m := shfmtHunkRe.FindStringSubmatch(rawLine); m != nil {
				if lineNum, err := strconv.Atoi(m[1]); err == nil && lineNum > 0 {
					currentLine = lineNum
				}
			}
		}
	}
	flush()
	return diags
}

func parseShfmtSyntaxErrors(stderr string) []domain.Diagnostic {
	var diags []domain.Diagnostic
	for _, rawLine := range strings.Split(strings.ReplaceAll(stderr, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		m := shfmtSyntaxRe.FindStringSubmatch(trimmed)
		if m == nil {
			continue
		}
		lineNum, _ := strconv.Atoi(m[2])
		diags = append(diags, domain.Diagnostic{
			CheckID:     shfmtCheckID,
			Rule:        shfmtSyntaxRule,
			Severity:    domain.SeverityError,
			File:        normalizeShfmtPath(m[1]),
			Line:        lineNum,
			Message:     m[4],
			Remediation: "Fix the shell syntax error reported by shfmt.",
		})
	}
	return diags
}

func normalizeShfmtPath(raw string) string {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = strings.TrimPrefix(cleaned, `.\`)
	return filepath.ToSlash(cleaned)
}

func (p *ShfmtProvider) binaryName() string {
	if p.Binary != "" {
		return p.Binary
	}
	return shfmtDefaultBin
}
