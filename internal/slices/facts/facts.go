package facts

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const usageText = `Usage: gh preflight facts -R [HOST/]OWNER/REPO

Print what a repository declares about automated work as repository-facts.v1 JSON:
visibility, the open-change limit, and whether runs may read other repositories.
Reads the default branch.

Flags:
  -R, --repo <repo>   Repository to read (required)
  -h, --help          Show this help message
`

type CommandDeps struct {
	Metadata   domain.RepositoryMetadataReader
	Automation domain.RemoteAutomationReader
	Files      domain.RemoteFileReader
	Stdout     io.Writer
	Stderr     io.Writer
}

func RunCLI(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("facts", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var repoFlag string
	fs.StringVar(&repoFlag, "R", "", "")
	fs.StringVar(&repoFlag, "repo", "", "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(deps.Stdout, usageText)
			return domain.ExitOK
		}
		return fail(deps, err)
	}
	if fs.NArg() > 0 {
		return fail(deps, fmt.Errorf("unexpected positional arguments: %s", strings.Join(fs.Args(), " ")))
	}
	repo, ok := domain.FormatRepoRef(repoFlag)
	if !ok {
		return fail(deps, fmt.Errorf("-R/--repo requires [HOST/]OWNER/REPO, got %q", repoFlag))
	}

	meta, err := deps.Metadata.GetRepositoryMetadata(ctx, repo)
	if err != nil {
		return fail(deps, err)
	}
	policy, err := deps.Automation.LoadRemoteAutomation(ctx, repo, deps.Files)
	if err != nil {
		return fail(deps, err)
	}

	enc := json.NewEncoder(deps.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(domain.NewRepositoryFacts(repo, meta, policy)); err != nil {
		return fail(deps, fmt.Errorf("write output: %w", err))
	}
	return domain.ExitOK
}

func fail(deps CommandDeps, err error) int {
	_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight facts: %v\n", err)
	return domain.ExitConfigError
}
