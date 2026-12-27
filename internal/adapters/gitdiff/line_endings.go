package gitdiff

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	lineEndingsCheckID = "line-endings"
	gitBatchSize       = 200
)

var (
	eolRecordPattern = regexp.MustCompile(`^i/(\S*)\s+w/(\S+)\s+attr/([^\t]*)\t(.+)$`)
	allowsCRLFRegex  = regexp.MustCompile(`(?:^|\s)(?:eol=crlf|-text|binary)(?:\s|$)`)
)

// LineEndingsProvider checks git index and worktree line endings using `git ls-files --eol`.
type LineEndingsProvider struct{}

// NewLineEndingsProvider constructs the built-in line-endings check provider.
func NewLineEndingsProvider() *LineEndingsProvider {
	return &LineEndingsProvider{}
}

// Descriptor describes the line-endings check.
func (p *LineEndingsProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        lineEndingsCheckID,
		Summary:   "Checks git index and worktree line endings via git ls-files --eol",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Commands:  []string{"describe", "check"},
		Surfaces:  []string{"formatting"},
		FileGlobs: []string{"**/*"},
		External:  false,
		Trusted:   true,
		Source:    "built-in",
	}
}

// MatchFiles matches all candidate files.
func (p *LineEndingsProvider) MatchFiles(files []string) []string {
	out := make([]string, len(files))
	copy(out, files)
	return out
}

// Probe verifies that git is on PATH and repoRoot is a git checkout or worktree.
func (p *LineEndingsProvider) Probe(_ context.Context, repoCtx domain.RepoContext) domain.CapabilityProbe {
	if _, err := exec.LookPath(gitBinary); err != nil {
		return domain.CapabilityProbe{
			Available:   false,
			Reason:      domain.CapabilityReasonUnavailable + ": git binary not found on PATH",
			Remediation: "Install git on PATH to inspect tracked line endings.",
		}
	}
	if repoCtx.RepoRoot != "" {
		if _, err := os.Stat(filepath.Join(repoCtx.RepoRoot, ".git")); err != nil {
			return domain.CapabilityProbe{
				Available:   false,
				Reason:      domain.CapabilityReasonUnavailable + ": directory is not a git repository",
				Remediation: "Run inside a git working tree to check tracked line endings.",
			}
		}
	}
	return domain.CapabilityProbe{Available: true}
}

// Run checks line endings for existing matched files.
func (p *LineEndingsProvider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	existing := make([]string, 0, len(matchedFiles))
	for _, f := range matchedFiles {
		if _, err := os.Stat(filepath.Join(repoCtx.RepoRoot, filepath.FromSlash(f))); err == nil {
			existing = append(existing, f)
		}
	}
	if len(existing) == 0 {
		return nil, nil
	}

	var diags []domain.Diagnostic
	for start := 0; start < len(existing); start += gitBatchSize {
		end := start + gitBatchSize
		if end > len(existing) {
			end = len(existing)
		}
		batch := existing[start:end]
		args := append([]string{"-C", repoCtx.RepoRoot, "ls-files", "--eol", "-z", "--cached", "--others", "--exclude-standard", "--"}, batch...)
		cmd := exec.CommandContext(ctx, gitBinary, args...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			detail := firstNonEmptyLine(stderr.String(), stdout.String(), "no output")
			diags = append(diags, domain.Diagnostic{
				CheckID:     lineEndingsCheckID,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("git ls-files --eol failed: %s", detail),
				Remediation: "Verify git working tree health and run `git ls-files --eol` directly.",
			})
			return diags, nil
		}
		diags = append(diags, ParseGitEOLOutput(stdout.String())...)
	}
	return diags, nil
}

// ParseGitEOLOutput parses `git ls-files --eol -z` output into normalized diagnostics.
func ParseGitEOLOutput(stdout string) []domain.Diagnostic {
	var diags []domain.Diagnostic
	for _, record := range strings.Split(stdout, "\x00") {
		if record == "" {
			continue
		}
		match := eolRecordPattern.FindStringSubmatch(record)
		if match == nil {
			continue
		}
		indexEOL, worktreeEOL, attrs, file := match[1], match[2], match[3], match[4]
		if indexEOL == "-text" || worktreeEOL == "-text" || allowsCRLFRegex.MatchString(attrs) {
			continue
		}
		if indexEOL == "crlf" || indexEOL == "mixed" || worktreeEOL == "crlf" || worktreeEOL == "mixed" {
			displayIndex := indexEOL
			if displayIndex == "" {
				displayIndex = "none"
			}
			diags = append(diags, domain.Diagnostic{
				CheckID:     lineEndingsCheckID,
				Rule:        "crlf-or-mixed-eol",
				Severity:    domain.SeverityError,
				File:        filepath.ToSlash(file),
				Message:     fmt.Sprintf("CRLF or mixed line endings detected (index=%s, worktree=%s).", displayIndex, worktreeEOL),
				Remediation: fmt.Sprintf("Normalize line endings to LF (e.g. git add --renormalize -- %s).", file),
			})
		}
	}
	return diags
}

func firstNonEmptyLine(sources ...string) string {
	for _, src := range sources {
		trimmed := strings.TrimSpace(src)
		if trimmed == "" {
			continue
		}
		if idx := strings.IndexAny(trimmed, "\r\n"); idx != -1 {
			return trimmed[:idx]
		}
		return trimmed
	}
	return ""
}
