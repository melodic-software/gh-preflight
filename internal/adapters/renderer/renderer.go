package renderer

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

// Renderer implements domain.DiagnosticRenderer for human-readable and JSON output.
type Renderer struct{}

// New returns a new Renderer.
func New() *Renderer {
	return &Renderer{}
}

// RenderDescribe formats the output of `gh preflight describe`.
func (r *Renderer) RenderDescribe(w io.Writer, report domain.DescribeReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}

	var b strings.Builder
	if report.RepoRoot != "" {
		fmt.Fprintf(&b, "Repository: %s\n", report.RepoRoot)
	}
	if len(report.ConfigSources) > 0 {
		fmt.Fprintf(&b, "Config sources: %s\n", strings.Join(report.ConfigSources, ", "))
	}

	c := report.Contract
	fmt.Fprintf(&b, "Title (%s, source: %s):\n", c.Title.Mode, c.Title.Source)
	if c.Title.CustomPattern != "" {
		fmt.Fprintf(&b, "  pattern: %s\n", c.Title.CustomPattern)
	} else {
		scopeLabel := "optional"
		if c.Title.RequireScope {
			scopeLabel = "required"
		}
		fmt.Fprintf(&b, "  types: %s (scope: %s, Revert \"...\" allowed)\n", strings.Join(c.Title.AllowedTypes, ", "), scopeLabel)
	}

	fmt.Fprintf(&b, "Body (linkage: %s, template: %s):\n", c.Body.LinkageMode, c.Body.TemplateSource)
	if len(c.Body.RequiredSections) > 0 {
		fmt.Fprintf(&b, "  required sections: %s\n", formatHeadings(c.Body.RequiredSections))
	} else {
		b.WriteString("  required sections: (none)\n")
	}
	if len(c.Body.OptionalSections) > 0 {
		fmt.Fprintf(&b, "  optional sections: %s\n", formatHeadings(c.Body.OptionalSections))
	}
	if c.Body.BriefingMaxLines > 0 {
		fmt.Fprintf(&b, "  briefing target: <=%d lines\n", c.Body.BriefingMaxLines)
	}
	fmt.Fprintf(&b, "  closing keywords: %s\n", strings.Join(c.Body.ClosingKeywords, ", "))
	fmt.Fprintf(&b, "  non-closing markers: %s\n", strings.Join(c.Body.NonClosingMarkers, ", "))
	fmt.Fprintf(&b, "  no-issue markers: %s\n", strings.Join(c.Body.NoIssueMarkers, ", "))
	if c.Body.IssueRefPattern != "" {
		fmt.Fprintf(&b, "  issue ref pattern: %s\n", c.Body.IssueRefPattern)
	}

	fmt.Fprintf(&b, "Lifecycle: draft=%s, hold-label=%s (enforce=%t), do-not-merge=%s\n",
		c.Lifecycle.Draft, c.Lifecycle.HoldLabel, c.Lifecycle.EnforceHoldLabel, c.Lifecycle.DoNotMergeLabel)

	if len(report.Providers) > 0 {
		b.WriteString("Providers:\n")
		for _, p := range report.Providers {
			profiles := make([]string, len(p.Profiles))
			for i, prof := range p.Profiles {
				profiles[i] = string(prof)
			}
			trustTag := ""
			if p.External {
				if p.Trusted {
					trustTag = ", external/trusted"
				} else {
					trustTag = ", external/UNTRUSTED"
				}
			}
			fmt.Fprintf(&b, "  - %s [profiles: %s%s]: %s\n", p.ID, strings.Join(profiles, ","), trustTag, p.Summary)
		}
	}

	_, err := io.WriteString(w, b.String())
	return err
}

// RenderPRCheck formats the output of `gh preflight pr`.
func (r *Renderer) RenderPRCheck(w io.Writer, report domain.PullRequestCheckReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}
	if len(report.Diagnostics) == 0 {
		_, err := io.WriteString(w, "gh-preflight pr: ok (0 findings)\n")
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "gh-preflight pr: %d finding(s)\n", len(report.Diagnostics))
	writeDiagnostics(&b, report.Diagnostics)
	_, err := io.WriteString(w, b.String())
	return err
}

// RenderCheckSummary formats the output of `gh preflight check`.
func (r *Renderer) RenderCheckSummary(w io.Writer, summary domain.RunSummary, asJSON bool) error {
	if asJSON {
		return writeJSON(w, summary)
	}

	var b strings.Builder
	scope := "all tracked files"
	if summary.ChangedOnly {
		scope = "changed files"
		if summary.BaseRef != "" {
			scope = fmt.Sprintf("changed files (base: %s)", summary.BaseRef)
		}
	}
	status := "ok"
	if !summary.OK {
		status = "failed"
	}
	fmt.Fprintf(&b, "gh-preflight check: %s (profile=%s, %s, files=%d)\n", status, summary.Profile, scope, summary.FileCount)

	for _, res := range summary.Results {
		switch res.Status {
		case domain.StatusPassed:
			fmt.Fprintf(&b, "  [pass] %s (%d files, %dms)\n", res.CheckID, res.MatchedFiles, res.DurationMs)
		case domain.StatusFailed:
			fmt.Fprintf(&b, "  [fail] %s (%d finding(s), %dms)\n", res.CheckID, len(res.Diagnostics), res.DurationMs)
		case domain.StatusSkipped:
			fmt.Fprintf(&b, "  [skip] %s (%s)\n", res.CheckID, res.Reason)
		}
	}

	if len(summary.Diagnostics) > 0 {
		b.WriteString("\nDiagnostics:\n")
		writeDiagnostics(&b, summary.Diagnostics)
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func writeDiagnostics(b *strings.Builder, diags []domain.Diagnostic) {
	for _, d := range diags {
		location := ""
		if d.File != "" {
			location = d.File
			if d.Line > 0 {
				location = fmt.Sprintf("%s:%d", d.File, d.Line)
			}
			location += " "
		}
		ruleTag := ""
		if d.Rule != "" {
			ruleTag = "/" + d.Rule
		}
		fmt.Fprintf(b, "  [%s] %s%s%s: %s\n", d.Severity, location, d.CheckID, ruleTag, d.Message)
		if d.Remediation != "" {
			fmt.Fprintf(b, "    fix: %s\n", d.Remediation)
		}
	}
}

func formatHeadings(sections []string) string {
	parts := make([]string, len(sections))
	for i, s := range sections {
		parts[i] = "## " + s
	}
	return strings.Join(parts, ", ")
}

func writeJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(value)
}
