package peers

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

// ExecuteOptions controls one run of the peers preflight capability.
type ExecuteOptions struct {
	RepoRoot            string
	RepoSlug            string
	RelatedRepos        []string
	ClaimLabel          string
	RecentWindowMinutes int
	NoRemote            bool
	NoProviders         bool
	AllRepos            bool
	TrustRepoProviders  bool
	Config              domain.PreflightConfig
}

// ExecuteDeps bundles the inverted capability ports for peer discovery.
type ExecuteDeps struct {
	LocalInspector domain.LocalWorkspaceInspector
	BuildProbes    domain.WorkspaceProbeBuilder
	RemoteReader   domain.RemotePeerReader
	SlugResolver   domain.RepoSlugResolver
}

// Execute gathers deterministic peer facts across local git worktrees, optional external
// workspace probes, and one batched GitHub GraphQL query concurrently.
func Execute(ctx context.Context, opts ExecuteOptions, deps ExecuteDeps) (domain.PeersReport, error) {
	claimLabel, recentMinutes, repoSlug := resolvePeerOptions(ctx, opts, deps.SlugResolver)

	related := resolveRelatedRepos(repoSlug, opts.RelatedRepos, opts.Config.RelatedRepos)
	batchRepos := buildRepoBatch(repoSlug, related)
	if !opts.NoRemote && len(batchRepos) > domain.MaxPeerBatchRepos {
		return domain.PeersReport{}, fmt.Errorf("requested %d repositories (target + related), exceeding max batch limit of %d", len(batchRepos), domain.MaxPeerBatchRepos)
	}

	probes := workspaceProbes(opts, deps)

	var (
		localWorkspaces []domain.WorkspaceEntry
		localFreshness  *domain.FreshnessStatus
		localErr        error

		probeResults = make([]probeOutcome, len(probes))

		remoteBatch domain.RemotePeerBatch
		remoteErr   error
	)

	var wg sync.WaitGroup

	if opts.RepoRoot != "" && deps.LocalInspector != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			localWorkspaces, localFreshness, localErr = deps.LocalInspector.InspectLocalWorktrees(ctx, opts.RepoRoot)
		}()
	}

	for i, probe := range probes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := probe.ProbeWorkspaces(ctx, domain.WorkspaceProbeRequest{
				RepoRoot: opts.RepoRoot,
				RepoSlug: repoSlug,
				AllRepos: opts.AllRepos,
			})
			probeResults[i] = probeOutcome{probe, result, err}
		}()
	}

	if !opts.NoRemote && len(batchRepos) > 0 && deps.RemoteReader != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			remoteBatch, remoteErr = deps.RemoteReader.ReadPeerSnapshots(ctx, batchRepos, claimLabel, recentMinutes)
		}()
	}

	wg.Wait()

	report := domain.PeersReport{
		SchemaVersion:       domain.SchemaVersionOutput,
		Repo:                repoSlug,
		RelatedRepos:        related,
		RepoRoot:            filepath.ToSlash(opts.RepoRoot),
		ClaimLabel:          claimLabel,
		RecentWindowMinutes: recentMinutes,
		Freshness:           localFreshness,
		RateLimit:           remoteBatch.RateLimit,
	}

	if localErr != nil {
		report.Unverified = append(report.Unverified, domain.ProbeFailure{
			Source: "local-git",
			Reason: localErr.Error(),
		})
	}

	report.Workspaces = append(report.Workspaces, localWorkspaces...)
	appendProbeResults(&report, batchRepos, opts.AllRepos, probeResults)

	appendRemotePeers(&report, remoteBatch, remoteErr)

	sortReportSlices(&report)

	otherWorktrees := countOtherWorkspaces(report.Workspaces)
	report.OverlapDetected = otherWorktrees > 0 ||
		len(report.OpenPRs) > 0 ||
		len(report.ClaimedIssues) > 0 ||
		len(report.RecentBranches) > 0

	report.Remediations = buildRemediations(&report)
	report.SummaryLine = formatSummaryLine(&report, otherWorktrees)
	return report, nil
}

func appendRemotePeers(report *domain.PeersReport, remoteBatch domain.RemotePeerBatch, remoteErr error) {
	if remoteErr != nil {
		report.Unverified = append(report.Unverified, domain.ProbeFailure{
			Source: "github-graphql",
			Reason: remoteErr.Error(),
		})
		return
	}
	for _, snap := range remoteBatch.Repos {
		if snap.Error != "" {
			report.Unverified = append(report.Unverified, domain.ProbeFailure{
				Source: "github-graphql/" + snap.Repo,
				Reason: snap.Error,
			})
		}
		report.OpenPRs = append(report.OpenPRs, snap.OpenPRs...)
		report.ClaimedIssues = append(report.ClaimedIssues, snap.ClaimedIssues...)
		report.RecentBranches = append(report.RecentBranches, snap.RecentBranches...)

		if report.Freshness != nil && strings.EqualFold(snap.Repo, report.Repo) && snap.DefaultHeadOID != "" {
			report.Freshness.RemoteDefaultOID = snap.DefaultHeadOID
			if report.Freshness.DefaultBranch == "" {
				report.Freshness.DefaultBranch = snap.DefaultBranch
			}
			if report.Freshness.OriginHeadOID != "" && report.Freshness.OriginHeadOID != snap.DefaultHeadOID {
				report.Freshness.StaleOriginRef = true
			}
		}
	}
}

type probeOutcome struct {
	probe domain.ExternalWorkspaceProbe
	domain.WorkspaceProbeResult
	err error
}

func appendProbeResults(report *domain.PeersReport, batchRepos []string, allRepos bool, probeResults []probeOutcome) {
	// Collect and deduplicate workspaces.
	allowedSlugs, allowedRepoNames := buildRepoFilterSets(batchRepos)
	seenLocal := make(map[string]struct{}, len(report.Workspaces))
	for _, ws := range report.Workspaces {
		key := workspaceDedupKey(ws.Host, ws.Path)
		seenLocal[key] = struct{}{}
	}

	for _, res := range probeResults {
		if res.err != nil {
			report.Unverified = append(report.Unverified, domain.ProbeFailure{
				Source: res.probe.ID(),
				Reason: res.err.Error(),
			})
			continue
		}
		report.Unverified = append(report.Unverified, res.Failures...)
		for _, ws := range res.Workspaces {
			if !allRepos && len(allowedSlugs) > 0 && !matchesTargetRepos(ws, allowedSlugs, allowedRepoNames) {
				continue
			}
			key := workspaceDedupKey(ws.Host, ws.Path)
			if _, exists := seenLocal[key]; exists {
				continue
			}
			seenLocal[key] = struct{}{}
			report.Workspaces = append(report.Workspaces, ws)
		}
	}
}

func workspaceProbes(opts ExecuteOptions, deps ExecuteDeps) []domain.ExternalWorkspaceProbe {
	if !opts.NoProviders && deps.BuildProbes != nil && len(opts.Config.WorkspaceProbeProviders) > 0 {
		repoCtx := domain.RepoContext{
			RepoRoot:           opts.RepoRoot,
			TrustRepoProviders: opts.TrustRepoProviders,
			TrustedRepos:       opts.Config.TrustedRepos,
		}
		return deps.BuildProbes(opts.Config, repoCtx)
	}
	return nil
}

func resolvePeerOptions(ctx context.Context, opts ExecuteOptions, resolver domain.RepoSlugResolver) (string, int, string) {
	claimLabel := strings.TrimSpace(opts.ClaimLabel)
	if claimLabel == "" {
		claimLabel = strings.TrimSpace(opts.Config.PeerClaimLabel)
	}
	if claimLabel == "" {
		claimLabel = domain.DefaultPeerClaimLabel
	}

	recentMinutes := opts.RecentWindowMinutes
	if recentMinutes <= 0 {
		recentMinutes = domain.DefaultPeerRecentMinutes
	}

	repoSlug := normalizeSlug(opts.RepoSlug)
	if repoSlug == "" && opts.RepoRoot != "" && resolver != nil {
		if resolved, err := resolver.ResolveSlug(ctx, opts.RepoRoot); err == nil {
			repoSlug = normalizeSlug(resolved)
		}
	}
	return claimLabel, recentMinutes, repoSlug
}

func resolveRelatedRepos(primary string, flagValues []string, configMap map[string][]string) []string {
	seen := make(map[string]struct{})
	if primary != "" {
		seen[strings.ToLower(primary)] = struct{}{}
	}

	var out []string
	add := func(raw string) {
		norm := normalizeSlug(raw)
		if norm == "" {
			return
		}
		lower := strings.ToLower(norm)
		if _, exists := seen[lower]; exists {
			return
		}
		seen[lower] = struct{}{}
		out = append(out, norm)
	}

	if primary != "" && len(configMap) > 0 {
		for k, vals := range configMap {
			if strings.EqualFold(normalizeSlug(k), primary) {
				for _, v := range vals {
					add(v)
				}
			}
		}
	}
	for _, entry := range flagValues {
		for _, part := range strings.Split(entry, ",") {
			add(part)
		}
	}
	return out
}

func buildRepoBatch(primary string, related []string) []string {
	var out []string
	if primary != "" {
		out = append(out, primary)
	}
	out = append(out, related...)
	return out
}

func buildRepoFilterSets(batch []string) (map[string]struct{}, map[string]struct{}) {
	slugs := make(map[string]struct{}, len(batch))
	names := make(map[string]struct{}, len(batch))
	for _, slug := range batch {
		lower := strings.ToLower(slug)
		slugs[lower] = struct{}{}
		if _, _, name, ok := domain.SplitHostOwnerRepo(slug); ok {
			names[strings.ToLower(name)] = struct{}{}
		}
	}
	return slugs, names
}

func matchesTargetRepos(ws domain.WorkspaceEntry, allowedSlugs map[string]struct{}, allowedNames map[string]struct{}) bool {
	if ws.RepoSlug != "" {
		_, ok := allowedSlugs[strings.ToLower(normalizeSlug(ws.RepoSlug))]
		return ok
	}
	cleanPath := strings.TrimSuffix(filepath.ToSlash(ws.Path), "/")
	if cleanPath == "" {
		return false
	}
	segments := strings.Split(cleanPath, "/")
	for i := len(segments) - 1; i >= 0 && i >= len(segments)-2; i-- {
		seg := strings.ToLower(segments[i])
		if _, ok := allowedNames[seg]; ok {
			return true
		}
	}
	return false
}

func workspaceDedupKey(host string, path string) string {
	return strings.ToLower(strings.TrimSpace(host)) + "|" + strings.ToLower(filepath.ToSlash(filepath.Clean(strings.TrimSpace(path))))
}

func normalizeSlug(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if host, slug, ok := domain.NormalizeRepoSlug(trimmed); ok {
		if host != "" && !strings.EqualFold(host, "github.com") {
			return host + "/" + slug
		}
		return slug
	}
	return trimmed
}

func countOtherWorkspaces(workspaces []domain.WorkspaceEntry) int {
	count := 0
	for _, ws := range workspaces {
		if ws.CurrentTarget {
			continue
		}
		if ws.IsWorktree || ws.DirtyCount > 0 || ws.Ahead > 0 || ws.IsDetached || (!isDefaultBranchName(ws.Branch) && ws.Branch != "" && ws.Branch != "(unknown)") {
			count++
		}
	}
	return count
}

func isDefaultBranchName(branch string) bool {
	return branch == "main" || branch == "master"
}

func sortReportSlices(report *domain.PeersReport) {
	sort.Slice(report.Workspaces, func(i, j int) bool {
		if report.Workspaces[i].CurrentTarget != report.Workspaces[j].CurrentTarget {
			return report.Workspaces[i].CurrentTarget
		}
		if report.Workspaces[i].Host != report.Workspaces[j].Host {
			return report.Workspaces[i].Host < report.Workspaces[j].Host
		}
		return report.Workspaces[i].Path < report.Workspaces[j].Path
	})
	sort.Slice(report.OpenPRs, func(i, j int) bool {
		if report.OpenPRs[i].Repo != report.OpenPRs[j].Repo {
			return report.OpenPRs[i].Repo < report.OpenPRs[j].Repo
		}
		return report.OpenPRs[i].Number < report.OpenPRs[j].Number
	})
	sort.Slice(report.ClaimedIssues, func(i, j int) bool {
		if report.ClaimedIssues[i].Repo != report.ClaimedIssues[j].Repo {
			return report.ClaimedIssues[i].Repo < report.ClaimedIssues[j].Repo
		}
		return report.ClaimedIssues[i].Number < report.ClaimedIssues[j].Number
	})
	sort.Slice(report.RecentBranches, func(i, j int) bool {
		if report.RecentBranches[i].Repo != report.RecentBranches[j].Repo {
			return report.RecentBranches[i].Repo < report.RecentBranches[j].Repo
		}
		return report.RecentBranches[i].Name < report.RecentBranches[j].Name
	})
	sort.Slice(report.Unverified, func(i, j int) bool {
		if report.Unverified[i].Source != report.Unverified[j].Source {
			return report.Unverified[i].Source < report.Unverified[j].Source
		}
		return report.Unverified[i].Reason < report.Unverified[j].Reason
	})
}

func buildRemediations(report *domain.PeersReport) []string {
	var fixes []string
	if report.Freshness != nil && report.Freshness.StaleOriginRef && report.RepoRoot != "" {
		fixes = append(fixes, fmt.Sprintf("Local origin/HEAD is behind remote default branch; run: git -C %s fetch origin", report.RepoRoot))
	} else if report.Freshness != nil && report.Freshness.Behind > 0 && report.RepoRoot != "" {
		fixes = append(fixes, fmt.Sprintf("Local HEAD is behind origin/%s by %d commit(s); rebase or branch from origin/%s.", report.Freshness.DefaultBranch, report.Freshness.Behind, report.Freshness.DefaultBranch))
	}
	if len(report.Unverified) > 0 {
		fixes = append(fixes, "Some peer sources returned UNVERIFIED; check SSH/provider reachability or re-run once reachable before editing shared files.")
	}
	return fixes
}

func formatSummaryLine(report *domain.PeersReport, otherWorktrees int) string {
	status := "none"
	if report.OverlapDetected {
		status = "FOUND"
	}

	var parts []string
	if report.Repo != "" {
		parts = append(parts, "repo="+report.Repo)
	}
	if len(report.RelatedRepos) > 0 {
		parts = append(parts, fmt.Sprintf("related=%d", len(report.RelatedRepos)))
	}
	parts = append(parts, fmt.Sprintf("worktrees=%d other", otherWorktrees))

	prPart := fmt.Sprintf("open_prs=%d", len(report.OpenPRs))
	if len(report.OpenPRs) > 0 {
		prPart += " " + formatPeerRefList(prNumbers(report.OpenPRs), 5)
	}
	parts = append(parts, prPart)

	issPart := fmt.Sprintf("claimed_issues=%d", len(report.ClaimedIssues))
	if len(report.ClaimedIssues) > 0 {
		issPart += " " + formatPeerRefList(issueNumbers(report.ClaimedIssues), 5)
	}
	parts = append(parts, issPart)

	parts = append(parts, fmt.Sprintf("recent_branches=%d", len(report.RecentBranches)))

	if report.Freshness != nil {
		parts = append(parts, "origin_head="+formatFreshnessToken(report.Freshness))
	}

	summary := fmt.Sprintf("Peer overlap: %s (%s", status, strings.Join(parts, ", "))
	if len(report.Unverified) > 0 {
		var uv []string
		for _, fail := range report.Unverified {
			uv = append(uv, fmt.Sprintf("%s: %s", fail.Source, fail.Reason))
		}
		summary += "; UNVERIFIED: " + strings.Join(uv, "; ")
	}
	summary += ")"
	return summary
}

func formatFreshnessToken(f *domain.FreshnessStatus) string {
	if f.StaleOriginRef {
		return "stale"
	}
	if f.Behind > 0 && f.Ahead > 0 {
		return fmt.Sprintf("ahead %d/behind %d", f.Ahead, f.Behind)
	}
	if f.Behind > 0 {
		return fmt.Sprintf("behind %d", f.Behind)
	}
	if f.Ahead > 0 {
		return fmt.Sprintf("ahead %d", f.Ahead)
	}
	if f.OriginHeadOID == "" {
		return "unknown"
	}
	return "fresh"
}

func prNumbers(prs []domain.PeerPR) []int {
	out := make([]int, len(prs))
	for i, pr := range prs {
		out[i] = pr.Number
	}
	return out
}

func issueNumbers(issues []domain.PeerIssue) []int {
	out := make([]int, len(issues))
	for i, iss := range issues {
		out[i] = iss.Number
	}
	return out
}

func formatPeerRefList(nums []int, limit int) string {
	shown := nums
	more := 0
	if len(nums) > limit {
		shown = nums[:limit]
		more = len(nums) - limit
	}
	parts := make([]string, len(shown))
	for i, n := range shown {
		parts[i] = "#" + strconv.Itoa(n)
	}
	if more > 0 {
		return "[" + strings.Join(parts, ",") + fmt.Sprintf(",+%d]", more)
	}
	return "[" + strings.Join(parts, ",") + "]"
}
