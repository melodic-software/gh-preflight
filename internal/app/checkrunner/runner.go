package checkrunner

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/workdir"
)

const (
	maxSlowestToList = 3
	budgetCheckID    = "preflight-budget"
)

// Options holds normalized parameters for executing preflight checks against a loaded config.
type Options struct {
	ChangedOnly        bool
	BaseRef            string
	Profile            domain.Profile
	Only               []string
	Skip               []string
	Jobs               int
	BudgetMs           int64
	TrustRepoProviders bool
	Env                []string
	EnvLookup          func(string) string
}

// Deps bundles the ports required to execute checks on an already-loaded PreflightConfig.
type Deps struct {
	Detector      domain.ChangeDetector
	BuildProvider domain.ProviderBuilder
}

// Execute runs the change-scoped or full parallel check dispatcher using an already-loaded
// PreflightConfig (never re-loading repository configuration) and returns a deterministic RunSummary.
func Execute(ctx context.Context, cfg domain.PreflightConfig, opts Options, deps Deps) (domain.RunSummary, error) {
	parallelism, err := ResolveParallelism(opts.Jobs, opts.EnvLookup, runtime.NumCPU())
	if err != nil {
		return domain.RunSummary{}, err
	}

	profile := opts.Profile
	if profile == "" {
		profile = domain.ProfileFast
	}

	var (
		files        []string
		resolvedBase string
	)
	if opts.ChangedOnly {
		files, resolvedBase, err = deps.Detector.ChangedFiles(ctx, cfg.RepoRoot, opts.BaseRef)
	} else {
		files, err = deps.Detector.AllTrackedFiles(ctx, cfg.RepoRoot)
		resolvedBase = strings.TrimSpace(opts.BaseRef)
	}
	if err != nil {
		return domain.RunSummary{}, err
	}

	repoCtx := domain.RepoContext{
		RepoRoot:           cfg.RepoRoot,
		BaseRef:            resolvedBase,
		Profile:            profile,
		ChangedOnly:        opts.ChangedOnly,
		TrustRepoProviders: opts.TrustRepoProviders,
		TrustedRepos:       cfg.TrustedRepos,
		Env:                opts.Env,
		Checks:             cfg.Automation.Checks,
	}

	var providers []domain.CheckProvider
	if deps.BuildProvider != nil {
		providers = deps.BuildProvider(cfg, repoCtx)
	}

	if err := requireKnownChecks(opts.Only, providers); err != nil {
		return domain.RunSummary{}, err
	}

	selected, trustDiags := selectProviders(providers, cfg, repoCtx, opts)

	runStarted := time.Now()
	results := make([]domain.CheckResult, len(selected))
	sem := make(chan struct{}, parallelism)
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

	allDiags := make([]domain.Diagnostic, 0, len(trustDiags))
	allDiags = append(allDiags, trustDiags...)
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
		OK:             domain.CheckExitCode(allDiags, results) == domain.ExitOK,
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

func requireKnownChecks(only []string, providers []domain.CheckProvider) error {
	known := make([]string, 0, len(providers))
	for _, provider := range providers {
		known = append(known, provider.Descriptor().ID)
	}
	for _, id := range only {
		if !slices.Contains(known, id) {
			sort.Strings(known)
			return fmt.Errorf("--only names the unknown check %q; known checks: %s", id, strings.Join(known, ", "))
		}
	}
	return nil
}

func selectProviders(providers []domain.CheckProvider, cfg domain.PreflightConfig, repoCtx domain.RepoContext, opts Options) ([]domain.CheckProvider, []domain.Diagnostic) {
	onlySet := toSet(opts.Only)
	skipSet := toSet(opts.Skip)
	disabledSet := toSet(cfg.DefaultDisabled)
	repoTrusted := workdir.IsRepoTrusted(repoCtx.RepoRoot, repoCtx.TrustRepoProviders, repoCtx.TrustedRepos)

	var trustDiags []domain.Diagnostic
	selected := make([]domain.CheckProvider, 0, len(providers))
	for _, provider := range providers {
		desc := provider.Descriptor()
		if _, skipped := skipSet[desc.ID]; skipped {
			continue
		}
		if len(onlySet) > 0 {
			if _, ok := onlySet[desc.ID]; !ok {
				continue
			}
		} else {
			if !supportsProfile(desc.Profiles, repoCtx.Profile) {
				continue
			}
			if _, disabled := disabledSet[desc.ID]; disabled {
				if isSetUpByOperator(desc) && !repoTrusted {
					// Fail closed: an untrusted repo-local .preflight.json cannot silently
					// disable user-config or env-registered providers. Keep the provider active
					// and record a blocking diagnostic.
					trustDiags = append(trustDiags, domain.Diagnostic{
						CheckID:     desc.ID,
						Rule:        domain.RuleUntrustedDisabledCheck,
						Severity:    domain.SeverityError,
						Message:     fmt.Sprintf("Refused to allow untrusted repo-local .preflight.json to disable %s provider %q (not in trustedRepos and --trust-repo-providers not set).", desc.Source, desc.ID),
						Remediation: fmt.Sprintf("Add %q to `trustedRepos` in user config, pass `--trust-repo-providers` (or set `GH_PREFLIGHT_TRUST_REPO_PROVIDERS=1`), or pass `--skip %s` explicitly.", cfg.RepoRoot, desc.ID),
					})
				} else {
					continue
				}
			}
		}
		selected = append(selected, provider)
	}
	return selected, trustDiags
}

func isSetUpByOperator(desc domain.ProviderDescriptor) bool {
	src := domain.ExternalProviderSource(desc.Source)
	return src == domain.ExternalSourceUser || src == domain.ExternalSourceEnv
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
		if filter, ok := provider.(domain.ExclusionFilter); ok && len(filter.WithoutExcluded(matched, repoCtx)) == 0 {
			return domain.CheckResult{
				CheckID:      desc.ID,
				Status:       domain.StatusSkipped,
				Reason:       "every matching file is excluded",
				MatchedFiles: len(matched),
				Diagnostics:  []domain.Diagnostic{},
			}
		}
		return domain.CheckResult{
			CheckID:      desc.ID,
			Status:       unavailableStatus(probe.Reason),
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
				Status:       unavailableStatus(capErr.Reason),
				Reason:       capErr.Reason,
				Remediation:  capErr.Remediation,
				MatchedFiles: len(matched),
				DurationMs:   elapsedMs,
				Diagnostics:  []domain.Diagnostic{},
			}
		}
		var unverifiedErr *domain.UnverifiedError
		if errors.As(err, &unverifiedErr) {
			return domain.CheckResult{
				CheckID:      desc.ID,
				Status:       domain.StatusUnverified,
				Reason:       unverifiedErr.Reason,
				Remediation:  unverifiedErr.Remediation,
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

func unavailableStatus(reason string) domain.CheckStatus {
	if strings.HasPrefix(reason, domain.CapabilityReasonUnavailable) {
		return domain.StatusUnverified
	}
	return domain.StatusSkipped
}

func supportsProfile(profiles []domain.Profile, target domain.Profile) bool {
	for _, p := range profiles {
		if p == target {
			return true
		}
	}
	return false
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
