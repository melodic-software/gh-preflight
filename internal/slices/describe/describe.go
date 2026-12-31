package describe

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/workdir"
)

const usageText = `Usage: gh preflight describe [-C <dir>] [--repo <dir>] [--trust-repo-providers] [--check <id>] [--json]

Project the effective pull-request contract and registered check providers
for a repository without spawning external commands.

Flags:
  -C, --repo <dir>         Repository root directory (default: current directory)
  --trust-repo-providers   Mark repository-local external providers as trusted (or GH_PREFLIGHT_TRUST_REPO_PROVIDERS)
  --check <id>             Show only the check with this ID
  --json                   Emit machine-readable JSON output
  -h, --help               Show this help message
`

type CommandDeps struct {
	Describer          domain.ContractDescriber
	BuildProvider      domain.ProviderBuilder
	Renderer           domain.DiagnosticRenderer
	Stdout             io.Writer
	Stderr             io.Writer
	WorkDir            string
	TrustRepoProviders bool
}

func RunCLI(args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("describe", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		repoDir            string
		chDir              string
		trustRepoProviders bool
		checkID            string
		asJSON             bool
		showHelp           bool
	)

	fs.StringVar(&repoDir, "repo", "", "")
	fs.StringVar(&chDir, "C", "", "")
	fs.BoolVar(&trustRepoProviders, "trust-repo-providers", false, "")
	fs.StringVar(&checkID, "check", "", "")
	fs.BoolVar(&asJSON, "json", false, "")
	fs.BoolVar(&showHelp, "help", false, "")
	fs.BoolVar(&showHelp, "h", false, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(deps.Stdout, usageText)
			return domain.ExitOK
		}
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight describe: %v\n", err)
		return domain.ExitConfigError
	}
	if showHelp {
		_, _ = io.WriteString(deps.Stdout, usageText)
		return domain.ExitOK
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight describe: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return domain.ExitConfigError
	}

	targetRepo, err := workdir.ResolveFlag(deps.WorkDir, chDir, repoDir, "--repo")
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight describe: %v\n", err)
		return domain.ExitConfigError
	}

	cfg, err := deps.Describer.Load(targetRepo)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight describe: %v\n", err)
		return domain.ExitConfigError
	}

	repoCtx := domain.RepoContext{
		RepoRoot:           cfg.RepoRoot,
		Profile:            domain.ProfileFast,
		TrustRepoProviders: trustRepoProviders || deps.TrustRepoProviders,
		TrustedRepos:       cfg.TrustedRepos,
	}

	descriptors := describeProviders(cfg, repoCtx, deps.BuildProvider)

	descriptors = selectCheck(descriptors, checkID)
	if checkID != "" && len(descriptors) == 0 && !asJSON {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight describe: no check has the ID %q; run it without --check to see all IDs\n", checkID)
		return domain.ExitConfigError
	}

	report := domain.DescribeReport{
		SchemaVersion:       domain.SchemaVersionOutput,
		RepoRoot:            cfg.RepoRoot,
		ConfigSources:       cfg.ConfigSources,
		Contract:            cfg.Contract,
		PRContractPolicy:    cfg.PRContractPolicy,
		CheckPolicies:       cfg.CheckPolicies,
		IssueBodyContract:   cfg.IssueBodyContract,
		IssueFieldsContract: cfg.IssueFieldsContract,
		DispatchBindings:    cfg.DispatchBindings,
		WatchInterval:       cfg.WatchInterval,
		Providers:           descriptors,
	}
	if cfg.Automation.Present {
		autoCopy := cfg.Automation
		report.Automation = &autoCopy
	}

	if err := deps.Renderer.RenderDescribe(deps.Stdout, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight describe: failed to render output: %v\n", err)
		return domain.ExitConfigError
	}
	return domain.ExitOK
}

func describeProviders(cfg domain.PreflightConfig, repo domain.RepoContext, build domain.ProviderBuilder) []domain.ProviderDescriptor {
	if build == nil {
		return nil
	}
	providers := build(cfg, repo)
	descriptors := make([]domain.ProviderDescriptor, 0, len(providers))
	for _, p := range providers {
		descriptors = append(descriptors, p.Descriptor())
	}
	sort.SliceStable(descriptors, func(i, j int) bool {
		return descriptors[i].ID < descriptors[j].ID
	})
	return descriptors
}

func selectCheck(descriptors []domain.ProviderDescriptor, id string) []domain.ProviderDescriptor {
	if id == "" {
		return descriptors
	}
	return slices.DeleteFunc(descriptors, func(d domain.ProviderDescriptor) bool {
		return d.ID != id
	})
}
