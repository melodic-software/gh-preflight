package check

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/app/checkrunner"
	"github.com/melodic-software/gh-preflight/internal/app/currentrules"
	"github.com/melodic-software/gh-preflight/internal/cliflags"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/workdir"
)

const (
	envBudgetMs = "GH_PREFLIGHT_BUDGET_MS"
	usageText   = `Usage: gh preflight check [-C <dir>] [--changed] [--base <ref>] [--repo <dir>] [--profile fast|full] [--only <ids>] [--skip <ids>] [--jobs <n>] [--budget-ms <ms>] [--trust-repo-providers] [--json]

Run change-scoped or full repository preflight checks in parallel.

Flags:
  -C, --repo <dir>         Repository root directory (default: current directory)
  --changed                Scope checks to changed, staged, unstaged, and untracked files
  --base <ref>             Base git ref for --changed diff (default: auto-detected origin/HEAD or main)
  --profile fast|full      Check profile tier (default: fast)
  --only <id1,id2>         Comma-separated allowlist of check IDs to run (an unknown ID is an error)
  --skip <id1,id2>         Comma-separated denylist of check IDs to skip
  --jobs <n>               Maximum concurrent checks (or GH_PREFLIGHT_JOBS; default: min(CPU, 6))
  --budget-ms <ms>         Advisory latency budget in milliseconds (or GH_PREFLIGHT_BUDGET_MS)
  --trust-repo-providers   Allow execution of external providers declared in repository .preflight.json (or GH_PREFLIGHT_TRUST_REPO_PROVIDERS)
  --json                   Emit machine-readable JSON output
  -h, --help               Show this help message

Exit codes:
  0  Nothing blocks
  1  At least one blocking finding
  2  Usage or configuration error
  3  No blocking finding, but a check did not run
`
)

// Options holds normalized parameters for executing preflight checks.
type Options struct {
	RepoDir            string
	ChangedOnly        bool
	BaseRef            string
	Profile            domain.Profile
	Only               []string
	Skip               []string
	Jobs               int
	BudgetMs           int64
	TrustRepoProviders bool
	Env                []string
}

// CommandDeps bundles the ports required by the `check` vertical slice.
type CommandDeps struct {
	Describer          domain.ContractDescriber
	Rules              domain.RulesCheckout
	Detector           domain.ChangeDetector
	BuildProvider      domain.ProviderBuilder
	Renderer           domain.DiagnosticRenderer
	Stdout             io.Writer
	Stderr             io.Writer
	WorkDir            string
	TrustRepoProviders bool
	EnvLookup          func(string) string
}

// RunCLI executes the `gh preflight check` CLI command.
func RunCLI(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		changedOnly        bool
		baseRef            string
		repoDir            string
		chDir              string
		profileRaw         string
		onlyRaw            string
		skipRaw            string
		jobsRaw            string
		budgetMs           int64
		trustRepoProviders bool
		asJSON             bool
		showHelp           bool
	)

	fs.BoolVar(&changedOnly, "changed", false, "")
	fs.StringVar(&baseRef, "base", "", "")
	fs.StringVar(&repoDir, "repo", "", "")
	fs.StringVar(&chDir, "C", "", "")
	fs.StringVar(&profileRaw, "profile", string(domain.ProfileFast), "")
	fs.StringVar(&onlyRaw, "only", "", "")
	fs.StringVar(&skipRaw, "skip", "", "")
	fs.StringVar(&jobsRaw, "jobs", "", "")
	fs.Int64Var(&budgetMs, "budget-ms", 0, "")
	fs.BoolVar(&trustRepoProviders, "trust-repo-providers", false, "")
	fs.BoolVar(&asJSON, "json", false, "")
	fs.BoolVar(&showHelp, "help", false, "")
	fs.BoolVar(&showHelp, "h", false, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(deps.Stdout, usageText)
			return domain.ExitOK
		}
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight check: %v\n", err)
		return domain.ExitConfigError
	}
	if showHelp {
		_, _ = io.WriteString(deps.Stdout, usageText)
		return domain.ExitOK
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight check: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return domain.ExitConfigError
	}

	profile, ok := domain.ParseProfile(strings.TrimSpace(profileRaw))
	if !ok {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight check: invalid --profile %q (expected %q or %q)\n", profileRaw, domain.ProfileFast, domain.ProfileFull)
		return domain.ExitConfigError
	}

	if budgetMs < 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight check: invalid --budget-ms %d (must be >= 0)\n", budgetMs)
		return domain.ExitConfigError
	}
	if budgetMs == 0 {
		budgetMs = resolveEnvBudgetMs()
	}

	jobs, err := resolveJobs(fs, jobsRaw, deps.EnvLookup)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight check: %v\n", err)
		return domain.ExitConfigError
	}

	targetRepo, err := workdir.ResolveFlag(deps.WorkDir, chDir, repoDir, "--repo")
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight check: %v\n", err)
		return domain.ExitConfigError
	}

	opts := Options{
		RepoDir:            targetRepo,
		ChangedOnly:        changedOnly,
		BaseRef:            baseRef,
		Profile:            profile,
		Only:               splitCSV(onlyRaw),
		Skip:               splitCSV(skipRaw),
		Jobs:               jobs,
		BudgetMs:           budgetMs,
		TrustRepoProviders: trustRepoProviders || deps.TrustRepoProviders,
	}
	var summary domain.RunSummary
	currentrules.Check(ctx, targetRepo, currentrules.Deps{Checkout: deps.Rules, Notes: deps.Stderr}, func() bool {
		summary, err = Execute(ctx, opts, deps)
		return err == nil && summary.OK
	})
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight check: %v\n", err)
		return domain.ExitConfigError
	}

	if err := deps.Renderer.RenderCheckSummary(deps.Stdout, summary, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight check: failed to render output: %v\n", err)
		return domain.ExitConfigError
	}
	return domain.CheckExitCode(summary.Diagnostics, summary.Results)
}

func resolveJobs(fs *flag.FlagSet, jobsRaw string, lookup func(string) string) (int, error) {
	if cliflags.NamesSet(fs)["jobs"] {
		return checkrunner.ParsePositiveJobs(jobsRaw, "--jobs")
	}
	return checkrunner.ResolveParallelism(0, lookup, runtime.NumCPU())
}

// Execute loads repository configuration and runs the parallel check dispatcher.
func Execute(ctx context.Context, opts Options, deps CommandDeps) (domain.RunSummary, error) {
	cfg, err := deps.Describer.Load(opts.RepoDir)
	if err != nil {
		return domain.RunSummary{}, err
	}

	return checkrunner.Execute(ctx, cfg, checkrunner.Options{
		ChangedOnly:        opts.ChangedOnly,
		BaseRef:            opts.BaseRef,
		Profile:            opts.Profile,
		Only:               opts.Only,
		Skip:               opts.Skip,
		Jobs:               opts.Jobs,
		BudgetMs:           opts.BudgetMs,
		TrustRepoProviders: opts.TrustRepoProviders || deps.TrustRepoProviders,
		Env:                opts.Env,
		EnvLookup:          deps.EnvLookup,
	}, checkrunner.Deps{
		Detector:      deps.Detector,
		BuildProvider: deps.BuildProvider,
	})
}

func resolveEnvBudgetMs() int64 {
	raw := strings.TrimSpace(os.Getenv(envBudgetMs))
	if raw == "" {
		return 0
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || parsed <= 0 {
		return 0
	}
	return parsed
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
