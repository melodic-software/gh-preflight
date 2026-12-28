package peers

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/cliflags"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/workdir"
)

const usageText = `Usage: gh preflight peers [-C <dir>] [-R owner/repo] [--related owner/repo,...] [--claim-label <label>] [--recent-minutes <n>] [--no-remote] [--no-providers] [--all-repos] [--fail-on-overlap] [--trust-repo-providers] [--json]

Inspect local worktrees, optional configured external workspace probes, and GitHub peer activity
(open PRs, claimed issues, recent non-default branches, and origin/HEAD freshness) in one batched call.

Flags:
  -R, --repo <owner/repo>        Target repository slug (default: inferred from local origin remote)
  -C, --repo-dir <dir>           Local repository checkout directory (default: current directory)
      --related <slug[,slug]>    Related repository slug(s) to batch into the same GraphQL call (repeatable; max 10 total repos)
      --claim-label <label>      Issue label indicating active session ownership (default: session-owned)
      --recent-minutes <n>       Recency window in minutes for remote branch activity (default: 60)
      --no-remote                Skip GitHub GraphQL query (0 GitHub API points; local + workspace probes only)
      --no-providers             Skip external workspaceProbeProviders
      --all-repos                Include all workspaces returned by external probes (skip target-repo filter)
      --fail-on-overlap          Exit 1 when any peer overlap is detected (default: exit 0 informational)
      --trust-repo-providers     Allow executing workspace probes declared in repository .preflight.json
      --json                     Emit machine-readable JSON output
  -h, --help                     Show this help message
`

// Renderer formats peers slice outputs.
type Renderer interface {
	RenderPeers(w io.Writer, report domain.PeersReport, asJSON bool) error
}

// CommandDeps bundles the ports required by the `peers` vertical slice.
type CommandDeps struct {
	Describer          domain.ContractDescriber
	LocalInspector     domain.LocalWorkspaceInspector
	BuildProbes        domain.WorkspaceProbeBuilder
	RemoteReader       domain.RemotePeerReader
	SlugResolver       domain.RepoSlugResolver
	Renderer           Renderer
	Stdout             io.Writer
	Stderr             io.Writer
	WorkDir            string
	TrustRepoProviders bool
}

// RunCLI executes the `gh preflight peers` vertical slice.
func RunCLI(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("peers", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		repoOverride       string
		repoDir            string
		chDir              string
		relatedRepos       cliflags.StringSlice
		claimLabel         string
		recentMinutes      int
		noRemote           bool
		noProviders        bool
		allRepos           bool
		failOnOverlap      bool
		trustRepoProviders bool
		asJSON             bool
		showHelp           bool
	)

	fs.StringVar(&repoOverride, "R", "", "")
	fs.StringVar(&repoOverride, "repo", "", "")
	fs.StringVar(&repoDir, "repo-dir", "", "")
	fs.StringVar(&chDir, "C", "", "")
	fs.Var(&relatedRepos, "related", "")
	fs.StringVar(&claimLabel, "claim-label", "", "")
	fs.IntVar(&recentMinutes, "recent-minutes", domain.DefaultPeerRecentMinutes, "")
	fs.BoolVar(&noRemote, "no-remote", false, "")
	fs.BoolVar(&noProviders, "no-providers", false, "")
	fs.BoolVar(&allRepos, "all-repos", false, "")
	fs.BoolVar(&failOnOverlap, "fail-on-overlap", false, "")
	fs.BoolVar(&trustRepoProviders, "trust-repo-providers", false, "")
	fs.BoolVar(&asJSON, "json", false, "")
	fs.BoolVar(&showHelp, "help", false, "")
	fs.BoolVar(&showHelp, "h", false, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(deps.Stdout, usageText)
			return domain.ExitOK
		}
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight peers: %v\n", err)
		return domain.ExitConfigError
	}
	if showHelp {
		_, _ = io.WriteString(deps.Stdout, usageText)
		return domain.ExitOK
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight peers: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return domain.ExitConfigError
	}
	if recentMinutes <= 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight peers: --recent-minutes must be positive (got %d)\n", recentMinutes)
		return domain.ExitConfigError
	}

	localDir, err := workdir.ResolveFlag(deps.WorkDir, chDir, repoDir, "--repo-dir")
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight peers: %v\n", err)
		return domain.ExitConfigError
	}

	var cfg domain.PreflightConfig
	if deps.Describer != nil {
		loaded, loadErr := deps.Describer.Load(localDir)
		if loadErr != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight peers: %v\n", loadErr)
			return domain.ExitConfigError
		}
		cfg = loaded
	}

	effectiveRepoRoot := matchingRepoRoot(ctx, cfg.RepoRoot, repoOverride, deps.SlugResolver)

	report, execErr := Execute(ctx, ExecuteOptions{
		RepoRoot:            effectiveRepoRoot,
		RepoSlug:            repoOverride,
		RelatedRepos:        relatedRepos,
		ClaimLabel:          claimLabel,
		RecentWindowMinutes: recentMinutes,
		NoRemote:            noRemote,
		NoProviders:         noProviders,
		AllRepos:            allRepos,
		TrustRepoProviders:  trustRepoProviders || deps.TrustRepoProviders,
		Config:              cfg,
	}, ExecuteDeps{
		LocalInspector: deps.LocalInspector,
		BuildProbes:    deps.BuildProbes,
		RemoteReader:   deps.RemoteReader,
		SlugResolver:   deps.SlugResolver,
	})
	if execErr != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight peers: %v\n", execErr)
		return domain.ExitConfigError
	}

	if err := deps.Renderer.RenderPeers(deps.Stdout, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight peers: render output: %v\n", err)
		return domain.ExitConfigError
	}

	if failOnOverlap && report.OverlapDetected {
		return domain.ExitFindings
	}
	return domain.ExitOK
}

func matchingRepoRoot(ctx context.Context, root, repoOverride string, resolver domain.RepoSlugResolver) string {
	if strings.TrimSpace(repoOverride) != "" && root != "" && resolver != nil {
		if localSlug, slugErr := resolver.ResolveSlug(ctx, root); slugErr == nil {
			if !strings.EqualFold(normalizeSlug(localSlug), normalizeSlug(repoOverride)) {
				// Targeting a different repository via -R: do not mix cwd's local worktrees into the remote target.
				return ""
			}
		}
	}
	return root
}
