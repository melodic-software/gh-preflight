package check

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/workdir"
)

const (
	minParallelChecks = 8
	maxParallelChecks = 16
	maxSlowestToList  = 3
	envBudgetMs       = "GH_PREFLIGHT_BUDGET_MS"
	budgetCheckID     = "preflight-budget"
	usageText         = `Usage: gh preflight check [-C <dir>] [--changed] [--base <ref>] [--repo <dir>] [--profile fast|full] [--only <ids>] [--skip <ids>] [--budget-ms <ms>] [--trust-repo-providers] [--json]

Run change-scoped or full repository preflight checks in parallel.

Flags:
  -C, --repo <dir>         Repository root directory (default: current directory)
  --changed                Scope checks to changed, staged, unstaged, and untracked files
  --base <ref>             Base git ref for --changed diff (default: auto-detected origin/HEAD or main)
  --profile fast|full      Check profile tier (default: fast)
  --only <id1,id2>         Comma-separated allowlist of check IDs to run
  --skip <id1,id2>         Comma-separated denylist of check IDs to skip
  --budget-ms <ms>         Advisory latency budget in milliseconds (or GH_PREFLIGHT_BUDGET_MS)
  --trust-repo-providers   Allow execution of external providers declared in repository .preflight.json
  --json                   Emit machine-readable JSON output
  -h, --help               Show this help message
`
)

// ProviderBuilder constructs all built-in and external CheckProviders for a loaded config.
type ProviderBuilder func(cfg domain.PreflightConfig, repoCtx domain.RepoContext) []domain.CheckProvider

// Options holds normalized parameters for executing preflight checks.
type Options struct {
	RepoDir            string
	ChangedOnly        bool
	BaseRef            string
	Profile            domain.Profile
	Only               []string
	Skip               []string
	BudgetMs           int64
	TrustRepoProviders bool
	Env                []string
}

// CommandDeps bundles the ports required by the `check` vertical slice.
type CommandDeps struct {
	Describer     domain.ContractDescriber
	Detector      domain.ChangeDetector
	BuildProvider ProviderBuilder
	Renderer      domain.DiagnosticRenderer
	Stdout        io.Writer
	Stderr        io.Writer
	WorkDir       string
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

	targetRepo, err := workdir.ResolveFlag(deps.WorkDir, chDir, repoDir, "--repo")
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight check: %v\n", err)
		return domain.ExitConfigError
	}

	summary, err := Execute(ctx, Options{
		RepoDir:            targetRepo,
		ChangedOnly:        changedOnly,
		BaseRef:            baseRef,
		Profile:            profile,
		Only:               splitCSV(onlyRaw),
		Skip:               splitCSV(skipRaw),
		BudgetMs:           budgetMs,
		TrustRepoProviders: trustRepoProviders,
	}, deps)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight check: %v\n", err)
		return domain.ExitConfigError
	}

	if err := deps.Renderer.RenderCheckSummary(deps.Stdout, summary, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight check: failed to render output: %v\n", err)
		return domain.ExitConfigError
	}
	if !summary.OK {
		return domain.ExitFindings
	}
	return domain.ExitOK
}

// Execute runs the change-scoped parallel check dispatcher and returns a deterministic RunSummary.
func Execute(ctx context.Context, opts Options, deps CommandDeps) (domain.RunSummary, error) {
	profile := opts.Profile
	if profile == "" {
		profile = domain.ProfileFast
	}

	cfg, err := deps.Describer.Load(opts.RepoDir)
	if err != nil {
		return domain.RunSummary{}, err
	}

	var files []string
	var resolvedBase string
	if opts.ChangedOnly {
		files, resolvedBase, err = deps.Detector.ChangedFiles(ctx, cfg.RepoRoot, opts.BaseRef)
	} else {
		files, err = deps.Detector.AllTrackedFiles(ctx, cfg.RepoRoot)
	}
	if err != nil {
		return domain.RunSummary{}, err
	}

	repoCtx := domain.RepoContext{
		RepoRoot:           cfg.RepoRoot,
		Profile:            profile,
		TrustRepoProviders: opts.TrustRepoProviders,
		TrustedRepos:       cfg.TrustedRepos,
		Env:                opts.Env,
		Checks:             cfg.Automation.Checks,
	}

	providers := deps.BuildProvider(cfg, repoCtx)
	onlySet := toSet(opts.Only)
	skipSet := toSet(opts.Skip)
	disabledSet := toSet(cfg.DefaultDisabled)

	selected := make([]domain.CheckProvider, 0, len(providers))
	for _, provider := range providers {
		desc := provider.Descriptor()
		if len(onlySet) > 0 {
			if _, ok := onlySet[desc.ID]; !ok {
				continue
			}
		} else {
			if _, disabled := disabledSet[desc.ID]; disabled {
				continue
			}
			if !supportsProfile(desc.Profiles, profile) {
				continue
			}
		}
		if _, skipped := skipSet[desc.ID]; skipped {
			continue
		}
		selected = append(selected, provider)
	}

	runStarted := time.Now()
	results := make([]domain.CheckResult, len(selected))
	sem := make(chan struct{}, resolveParallelism())
	var wg sync.WaitGroup

	for i, provider := range selected {
		wg.Add(1)
		go func(idx int, p domain.CheckProvider) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = executeProvider(ctx, p, files, repoCtx)
		}(i, provider)
	}
	wg.Wait()
	totalDurationMs := time.Since(runStarted).Milliseconds()

	sort.SliceStable(results, func(i, j int) bool {
		return results[i].CheckID < results[j].CheckID
	})

	allDiags := make([]domain.Diagnostic, 0)
	for i := range results {
		if results[i].Diagnostics == nil {
			results[i].Diagnostics = []domain.Diagnostic{}
		}
		domain.SortDiagnostics(results[i].Diagnostics)
		allDiags = append(allDiags, results[i].Diagnostics...)
	}

	budgetExceeded := opts.BudgetMs > 0 && totalDurationMs > opts.BudgetMs
	if budgetExceeded {
		allDiags = append(allDiags, buildBudgetDiagnostic(totalDurationMs, opts.BudgetMs, results))
	}
	domain.SortDiagnostics(allDiags)

	return domain.RunSummary{
		SchemaVersion:  domain.SchemaVersionOutput,
		OK:             !domain.HasBlockingDiagnostics(allDiags),
		RepoRoot:       cfg.RepoRoot,
		Profile:        profile,
		ChangedOnly:    opts.ChangedOnly,
		BaseRef:        resolvedBase,
		FileCount:      len(files),
		DurationMs:     totalDurationMs,
		BudgetMs:       opts.BudgetMs,
		BudgetExceeded: budgetExceeded,
		Results:        results,
		Diagnostics:    allDiags,
	}, nil
}

func resolveParallelism() int {
	cpus := runtime.NumCPU()
	if cpus < minParallelChecks {
		return minParallelChecks
	}
	if cpus > maxParallelChecks {
		return maxParallelChecks
	}
	return cpus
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

func buildBudgetDiagnostic(totalMs int64, budgetMs int64, results []domain.CheckResult) domain.Diagnostic {
	ranked := make([]domain.CheckResult, 0, len(results))
	for _, r := range results {
		if r.Status != domain.StatusSkipped && r.DurationMs > 0 {
			ranked = append(ranked, r)
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		return ranked[i].DurationMs > ranked[j].DurationMs
	})
	limit := len(ranked)
	if limit > maxSlowestToList {
		limit = maxSlowestToList
	}
	slowest := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		slowest = append(slowest, fmt.Sprintf("%s (%dms)", ranked[i].CheckID, ranked[i].DurationMs))
	}
	detail := ""
	if len(slowest) > 0 {
		detail = fmt.Sprintf(" Slowest: %s.", strings.Join(slowest, ", "))
	}
	return domain.Diagnostic{
		CheckID:     budgetCheckID,
		Rule:        domain.RuleLatencyBudgetExceeded,
		Severity:    domain.SeverityWarning,
		Message:     fmt.Sprintf("Preflight checks took %dms, exceeding the %dms latency budget.%s", totalMs, budgetMs, detail),
		Remediation: "Move slow checks to the 'full' profile or narrow their matchGlobs to keep local hooks within budget.",
	}
}

func executeProvider(ctx context.Context, provider domain.CheckProvider, files []string, repoCtx domain.RepoContext) domain.CheckResult {
	desc := provider.Descriptor()
	matched := provider.MatchFiles(files)
	if len(matched) == 0 {
		return domain.CheckResult{
			CheckID:      desc.ID,
			Status:       domain.StatusSkipped,
			Reason:       "no matching files",
			MatchedFiles: 0,
			Diagnostics:  []domain.Diagnostic{},
		}
	}

	probe := provider.Probe(ctx, repoCtx)
	if !probe.Available {
		return domain.CheckResult{
			CheckID:      desc.ID,
			Status:       domain.StatusSkipped,
			Reason:       probe.Reason,
			Remediation:  probe.Remediation,
			MatchedFiles: len(matched),
			Diagnostics:  []domain.Diagnostic{},
		}
	}

	started := time.Now()
	diags, err := provider.Run(ctx, matched, repoCtx)
	elapsedMs := time.Since(started).Milliseconds()

	if err != nil {
		var capErr *domain.CapabilityUnavailableError
		if errors.As(err, &capErr) {
			return domain.CheckResult{
				CheckID:      desc.ID,
				Status:       domain.StatusSkipped,
				Reason:       capErr.Reason,
				Remediation:  capErr.Remediation,
				MatchedFiles: len(matched),
				DurationMs:   elapsedMs,
				Diagnostics:  []domain.Diagnostic{},
			}
		}
		errDiag := domain.Diagnostic{
			CheckID:  desc.ID,
			Severity: domain.SeverityError,
			Message:  fmt.Sprintf("check execution error: %v", err),
		}
		return domain.CheckResult{
			CheckID:      desc.ID,
			Status:       domain.StatusFailed,
			MatchedFiles: len(matched),
			DurationMs:   elapsedMs,
			Diagnostics:  []domain.Diagnostic{errDiag},
		}
	}

	status := domain.StatusPassed
	if domain.HasBlockingDiagnostics(diags) {
		status = domain.StatusFailed
	}
	if diags == nil {
		diags = []domain.Diagnostic{}
	}
	return domain.CheckResult{
		CheckID:      desc.ID,
		Status:       status,
		MatchedFiles: len(matched),
		DurationMs:   elapsedMs,
		Diagnostics:  diags,
	}
}

func supportsProfile(profiles []domain.Profile, target domain.Profile) bool {
	for _, p := range profiles {
		if p == target {
			return true
		}
	}
	return false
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

func toSet(items []string) map[string]struct{} {
	if len(items) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(items))
	for _, item := range items {
		set[item] = struct{}{}
	}
	return set
}
