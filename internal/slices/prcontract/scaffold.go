package prcontract

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/workdir"
)

const scaffoldUsageText = `Usage: gh preflight pr scaffold [-C <dir>] [--repo <dir>] [--json]

Generate a pull request body scaffold matching the effective repository PR contract.

Flags:
  -C, --repo <dir>   Repository root directory (default: current directory)
  --json             Emit machine-readable JSON output
  -h, --help         Show this help message
`

// ScaffoldRenderer formats the output of `gh preflight pr scaffold`.
type ScaffoldRenderer interface {
	RenderPRScaffold(w io.Writer, report domain.PullRequestScaffoldReport, asJSON bool) error
}

// ScaffoldDeps bundles the ports required by the `pr scaffold` subcommand.
type ScaffoldDeps struct {
	Describer domain.ContractDescriber
	Renderer  ScaffoldRenderer
	Stdout    io.Writer
	Stderr    io.Writer
	WorkDir   string
}

// ScaffoldBody builds a contract-compliant Markdown PR body skeleton from BodyContract.
// Guidance comments are rendered as HTML comments so an unfilled scaffold still fails
// empty-section validation until concrete content is added.
func ScaffoldBody(contract domain.BodyContract) string {
	var b strings.Builder

	if contract.LinkageMode != domain.LinkModeOff {
		b.WriteString(formatLinkageHint(contract))
		b.WriteString("\n")
		if len(contract.RequiredSections) > 0 {
			b.WriteByte('\n')
		}
	}

	for i, section := range contract.RequiredSections {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "## %s\n", section)
		if guidance := strings.TrimSpace(contract.SectionGuidance[section]); guidance != "" {
			b.WriteByte('\n')
			writeGuidanceComment(&b, guidance)
		}
		b.WriteByte('\n')
	}

	return b.String()
}

func formatLinkageHint(contract domain.BodyContract) string {
	var parts []string
	if len(contract.ClosingKeywords) > 0 {
		parts = append(parts, fmt.Sprintf("%s #N", contract.ClosingKeywords[0]))
	}
	if len(contract.NonClosingMarkers) > 0 {
		parts = append(parts, fmt.Sprintf("%s: #N", contract.NonClosingMarkers[0]))
	}
	if len(contract.NoIssueMarkers) > 0 {
		parts = append(parts, fmt.Sprintf("%q", contract.NoIssueMarkers[0]))
	}
	if len(parts) == 0 {
		return "<!-- Link an issue on the first line. -->"
	}
	return fmt.Sprintf("<!-- First line: %s -->", strings.Join(parts, ", "))
}

func writeGuidanceComment(b *strings.Builder, guidance string) {
	lines := strings.Split(strings.ReplaceAll(guidance, "\r\n", "\n"), "\n")
	if len(lines) == 1 {
		fmt.Fprintf(b, "<!-- %s -->\n", strings.TrimSpace(lines[0]))
		return
	}
	b.WriteString("<!--\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			b.WriteByte('\n')
			continue
		}
		fmt.Fprintf(b, "%s\n", trimmed)
	}
	b.WriteString("-->\n")
}

// RunScaffoldCLI executes `gh preflight pr scaffold`.
func RunScaffoldCLI(args []string, deps ScaffoldDeps) int {
	fs := flag.NewFlagSet("pr scaffold", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		repoDir  string
		chDir    string
		asJSON   bool
		showHelp bool
	)

	fs.StringVar(&repoDir, "repo", "", "")
	fs.StringVar(&chDir, "C", "", "")
	fs.BoolVar(&asJSON, "json", false, "")
	fs.BoolVar(&showHelp, "help", false, "")
	fs.BoolVar(&showHelp, "h", false, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(deps.Stdout, scaffoldUsageText)
			return domain.ExitOK
		}
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr scaffold: %v\n", err)
		return domain.ExitConfigError
	}
	if showHelp {
		_, _ = io.WriteString(deps.Stdout, scaffoldUsageText)
		return domain.ExitOK
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr scaffold: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return domain.ExitConfigError
	}

	targetRepo, err := workdir.ResolveFlag(deps.WorkDir, chDir, repoDir, "--repo")
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr scaffold: %v\n", err)
		return domain.ExitConfigError
	}

	cfg, err := deps.Describer.Load(targetRepo)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr scaffold: %v\n", err)
		return domain.ExitConfigError
	}

	required := append([]string(nil), cfg.Contract.Body.RequiredSections...)
	if required == nil {
		required = []string{}
	}
	report := domain.PullRequestScaffoldReport{
		SchemaVersion:    domain.SchemaVersionOutput,
		RepoRoot:         cfg.RepoRoot,
		TemplateSource:   cfg.Contract.Body.TemplateSource,
		RequiredSections: required,
		OptionalSections: append([]string(nil), cfg.Contract.Body.OptionalSections...),
		Body:             ScaffoldBody(cfg.Contract.Body),
	}

	if err := deps.Renderer.RenderPRScaffold(deps.Stdout, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr scaffold: failed to render output: %v\n", err)
		return domain.ExitConfigError
	}
	return domain.ExitOK
}
