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

const usageText = `Usage: gh preflight facts -R [HOST/]OWNER/REPO [--capability <name>]

Print what automated work a repository allows as repository-facts.v1 JSON:
visibility, the open-change limit, whether runs may read other repositories,
whether the usage allowance is available, and whether a capability may open
pull requests. Reads the default branch.

Flags:
  -R, --repo <repo>     Repository to read (required)
  --capability <name>   Capability to report changesAllowed for
  -h, --help            Show this help message
`

type CommandDeps struct {
	Metadata   domain.RepositoryMetadataReader
	Automation domain.RemoteAutomationReader
	Files      domain.RemoteFileReader
	Signal     domain.UsageAllowanceSignalReader
	Variables  domain.SharedVariableReader
	Stdout     io.Writer
	Stderr     io.Writer
}

func RunCLI(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("facts", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var repoFlag string
	fs.StringVar(&repoFlag, "R", "", "")
	fs.StringVar(&repoFlag, "repo", "", "")
	capability := fs.String("capability", "", "")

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

	allowance, err := usageAllowance(ctx, repo, meta, deps)
	if err != nil {
		warn(deps, fmt.Errorf("usage allowance is %s: %w", allowance, err))
	}

	enc := json.NewEncoder(deps.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(domain.NewRepositoryFacts(repo, meta, allowance, policy, *capability)); err != nil {
		return fail(deps, fmt.Errorf("write output: %w", err))
	}
	return domain.ExitOK
}

func usageAllowance(ctx context.Context, repo string, meta domain.RepositoryMetadata, deps CommandDeps) (domain.UsageAllowance, error) {
	if !meta.Private {
		return domain.UsageAllowanceAvailable, nil
	}
	signal, err := deps.Signal.UsageAllowanceSignal()
	if err != nil {
		return domain.UsageAllowanceUnknown, err
	}
	value, err := deps.Variables.ReadSharedVariable(ctx, repo, signal.Variable)
	if err != nil {
		return domain.UsageAllowanceUnknown, err
	}
	if value != signal.AvailableValue {
		return domain.UsageAllowanceExhausted, nil
	}
	return domain.UsageAllowanceAvailable, nil
}

func warn(deps CommandDeps, err error) {
	_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight facts: %v\n", err)
}

func fail(deps CommandDeps, err error) int {
	warn(deps, err)
	return domain.ExitConfigError
}
