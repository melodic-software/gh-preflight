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
		Body:             domain.ScaffoldPRBody(cfg.Contract.Body),
	}

	if err := deps.Renderer.RenderPRScaffold(deps.Stdout, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr scaffold: failed to render output: %v\n", err)
		return domain.ExitConfigError
	}
	return domain.ExitOK
}
