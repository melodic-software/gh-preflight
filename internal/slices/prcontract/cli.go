package prcontract

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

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

// CommandDeps bundles the ports required by the `pr` command.
type CommandDeps struct {
	Describer domain.ContractDescriber
	Renderer  domain.DiagnosticRenderer
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	WorkDir   string
}

// RunCLI executes the `gh preflight pr` vertical slice.
func RunCLI(args []string, deps CommandDeps) int {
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

	titleSet := hasFlag(args, "--title")
	titleFileSet := hasFlag(args, "--title-file")
	bodySet := hasFlag(args, "--body")
	bodyFileSet := hasFlag(args, "--body-file")

	if titleSet && titleFileSet {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight pr: pass at most one of --title or --title-file\n")
		return domain.ExitConfigError
	}
	if !titleSet && !titleFileSet {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight pr: --title or --title-file is required\n")
		return domain.ExitConfigError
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
		_, _ = io.WriteString(deps.Stderr, "gh-preflight pr: pass at most one of --body, --body-file, or --stdin\n")
		return domain.ExitConfigError
	}

	targetRepo, err := workdir.ResolveFlag(deps.WorkDir, chDir, repoDir, "--repo")
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: %v\n", err)
		return domain.ExitConfigError
	}

	if titleFileSet {
		resolvedTitleFile := workdir.ResolvePath(targetRepo, titleFile)
		rawTitle, readErr := os.ReadFile(resolvedTitleFile)
		if readErr != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: unable to read --title-file %q: %v\n", titleFile, readErr)
			return domain.ExitConfigError
		}
		title = strings.TrimSpace(string(rawTitle))
	}

	if bodyFileSet {
		if bodyFile == "-" {
			rawBody, readErr := io.ReadAll(deps.Stdin)
			if readErr != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: unable to read stdin: %v\n", readErr)
				return domain.ExitConfigError
			}
			body = string(rawBody)
		} else {
			resolvedBodyFile := workdir.ResolvePath(targetRepo, bodyFile)
			rawBody, readErr := os.ReadFile(resolvedBodyFile)
			if readErr != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: unable to read --body-file %q: %v\n", bodyFile, readErr)
				return domain.ExitConfigError
			}
			body = string(rawBody)
		}
	} else if useStdin {
		rawBody, readErr := io.ReadAll(deps.Stdin)
		if readErr != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: unable to read stdin: %v\n", readErr)
			return domain.ExitConfigError
		}
		body = string(rawBody)
	}

	cfg, err := deps.Describer.Load(targetRepo)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: %v\n", err)
		return domain.ExitConfigError
	}

	diags, err := Validate(Input{Title: title, Body: body}, cfg.Contract)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr: %v\n", err)
		return domain.ExitConfigError
	}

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

func hasFlag(args []string, name string) bool {
	prefix := name + "="
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == name || strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}
