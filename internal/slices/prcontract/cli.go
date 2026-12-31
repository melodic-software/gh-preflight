package prcontract

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/cliflags"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/workdir"
)

const usageText = `Usage: gh preflight pr (--title <title> | --title-file <path>) [--body <body> | --body-file <path> | --stdin] [-C <dir>] [--repo <dir>] [--json]

Validate a pull request title and body against the effective repository PR contract.

Flags:
  --title <text>        Pull request title text
  --title-file <path>   File containing the pull request title
  --body <text>         Pull request body markdown
  --body-file <path>    File containing the pull request body (use '-' for stdin)
  --stdin               Read pull request body from stdin
  -C, --repo <dir>      Repository root directory (default: current directory)
  --json                Emit machine-readable JSON output
  -h, --help            Show this help message
`

const envRepository = "GITHUB_REPOSITORY"

type CommandDeps struct {
	Describer    domain.ContractDescriber
	SlugResolver domain.RepoSlugResolver
	Renderer     domain.DiagnosticRenderer
	Stdin        io.Reader
	Stdout       io.Writer
	Stderr       io.Writer
	WorkDir      string
	EnvLookup    func(string) string
}

func RunCLI(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("pr", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		title     string
		titleFile string
		body      string
		bodyFile  string
		useStdin  bool
		repoDir   string
		chDir     string
		asJSON    bool
		showHelp  bool
	)

	fs.StringVar(&title, "title", "", "")
	fs.StringVar(&titleFile, "title-file", "", "")
	fs.StringVar(&body, "body", "", "")
	fs.StringVar(&bodyFile, "body-file", "", "")
	fs.BoolVar(&useStdin, "stdin", false, "")
	fs.StringVar(&repoDir, "repo", "", "")
	fs.StringVar(&chDir, "C", "", "")
	fs.BoolVar(&asJSON, "json", false, "")
	fs.BoolVar(&showHelp, "help", false, "")
	fs.BoolVar(&showHelp, "h", false, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(deps.Stdout, usageText)
			return domain.ExitOK
		}
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: %v\n", err)
		return domain.ExitConfigError
	}
	if showHelp {
		_, _ = io.WriteString(deps.Stdout, usageText)
		return domain.ExitOK
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return domain.ExitConfigError
	}

	visited := cliflags.NamesSet(fs)

	if err := validateSources(visited, useStdin); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: %v\n", err)
		return domain.ExitConfigError
	}

	targetRepo, err := workdir.ResolveFlag(deps.WorkDir, chDir, repoDir, "--repo")
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: %v\n", err)
		return domain.ExitConfigError
	}

	if visited["title-file"] {
		resolvedTitleFile := workdir.ResolvePath(targetRepo, titleFile)
		rawTitle, readErr := os.ReadFile(resolvedTitleFile)
		if readErr != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: unable to read --title-file %q: %v\n", titleFile, readErr)
			return domain.ExitConfigError
		}
		title = strings.TrimSpace(string(rawTitle))
	}

	if visited["body-file"] || useStdin {
		body, err = readBody(targetRepo, bodyFile, useStdin, deps.Stdin)
		if err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: %v\n", err)
			return domain.ExitConfigError
		}
	}

	return checkPullRequest(ctx, targetRepo, domain.PullRequestInput{Title: title, Body: body}, asJSON, deps)
}

func repositoryOf(ctx context.Context, targetRepo string, deps CommandDeps) string {
	if slug, err := deps.SlugResolver.ResolveSlug(ctx, targetRepo); err == nil && slug != "" {
		return slug
	}
	return deps.EnvLookup(envRepository)
}

func checkPullRequest(ctx context.Context, targetRepo string, input domain.PullRequestInput, asJSON bool, deps CommandDeps) int {
	cfg, err := deps.Describer.Load(targetRepo)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: %v\n", err)
		return domain.ExitConfigError
	}

	diags, err := domain.ValidatePullRequest(input, cfg.Contract)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: %v\n", err)
		return domain.ExitConfigError
	}

	evidenceDiags, err := domain.ValidateEvidence(domain.EvidenceInput{
		CheckID:    domain.PRContractCheckID,
		Guidance:   cfg.Evidence.PullRequestGuidance,
		Body:       input.Body,
		Repository: repositoryOf(ctx, targetRepo, deps),
	}, cfg.Evidence)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: %v\n", err)
		return domain.ExitConfigError
	}
	diags = append(diags, evidenceDiags...)
	domain.SortDiagnostics(diags)

	report := domain.PullRequestCheckReport{
		SchemaVersion: domain.SchemaVersionOutput,
		OK:            !domain.HasBlockingDiagnostics(diags),
		RepoRoot:      cfg.RepoRoot,
		Diagnostics:   diags,
	}
	if report.Diagnostics == nil {
		report.Diagnostics = []domain.Diagnostic{}
	}

	if err := deps.Renderer.RenderPRCheck(deps.Stdout, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: failed to render output: %v\n", err)
		return domain.ExitConfigError
	}
	if !report.OK {
		return domain.ExitFindings
	}
	return domain.ExitOK
}

func readBody(targetRepo, bodyFile string, useStdin bool, stdin io.Reader) (string, error) {
	if useStdin || bodyFile == "-" {
		raw, err := io.ReadAll(stdin)
		if err != nil {
			return "", fmt.Errorf("unable to read stdin: %w", err)
		}
		return string(raw), nil
	}
	raw, err := os.ReadFile(workdir.ResolvePath(targetRepo, bodyFile))
	if err != nil {
		return "", fmt.Errorf("unable to read --body-file %q: %w", bodyFile, err)
	}
	return string(raw), nil
}

func validateSources(visited map[string]bool, useStdin bool) error {
	titleSet := visited["title"]
	titleFileSet := visited["title-file"]
	bodySet := visited["body"]
	bodyFileSet := visited["body-file"]

	if titleSet && titleFileSet {
		return errors.New("pass at most one of --title or --title-file")
	}
	if !titleSet && !titleFileSet {
		return errors.New("--title or --title-file is required")
	}

	bodySources := 0
	if bodySet {
		bodySources++
	}
	if bodyFileSet {
		bodySources++
	}
	if useStdin {
		bodySources++
	}
	if bodySources > 1 {
		return errors.New("pass at most one of --body, --body-file, or --stdin")
	}
	return nil
}
