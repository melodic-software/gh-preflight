package peers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/peers"
)

type stubDescriber struct {
	cfg domain.PreflightConfig
}

func (s stubDescriber) Load(_ string) (domain.PreflightConfig, error) {
	return s.cfg, nil
}

type stubLocalInspector struct {
	workspaces []domain.WorkspaceEntry
	freshness  *domain.FreshnessStatus
	err        error
	calls      int
}

func (s *stubLocalInspector) InspectLocalWorktrees(_ context.Context, _ string) ([]domain.WorkspaceEntry, *domain.FreshnessStatus, error) {
	s.calls++
	return s.workspaces, s.freshness, s.err
}

type stubSlugResolver struct {
	slug string
	err  error
}

func (s stubSlugResolver) ResolveSlug(_ context.Context, _ string) (string, error) {
	return s.slug, s.err
}

type stubWorkspaceProbe struct {
	id  string
	res domain.WorkspaceProbeResult
	err error
}

func (s stubWorkspaceProbe) ID() string { return s.id }
func (s stubWorkspaceProbe) ProbeWorkspaces(_ context.Context, _ domain.WorkspaceProbeRequest) (domain.WorkspaceProbeResult, error) {
	return s.res, s.err
}

type stubRemoteReader struct {
	batch      domain.RemotePeerBatch
	err        error
	calls      int
	lastRepos  []string
	lastLabel  string
	lastWindow int
}

func (s *stubRemoteReader) ReadPeerSnapshots(_ context.Context, repos []string, claimLabel string, recentWindowMinutes int) (domain.RemotePeerBatch, error) {
	s.calls++
	s.lastRepos = append([]string(nil), repos...)
	s.lastLabel = claimLabel
	s.lastWindow = recentWindowMinutes
	return s.batch, s.err
}

func TestPeersCleanRepoExitsZeroWithCanonicalLine(t *testing.T) {
	local := &stubLocalInspector{
		workspaces: []domain.WorkspaceEntry{
			{Host: "local", Path: "/srv/repos/demo", RepoSlug: "org/demo", Branch: "main", CurrentTarget: true},
		},
		freshness: &domain.FreshnessStatus{
			DefaultBranch: "main",
			LocalHeadOID:  "abc123",
			OriginHeadOID: "abc123",
		},
	}
	remote := &stubRemoteReader{
		batch: domain.RemotePeerBatch{
			Repos: []domain.RepoPeerSnapshot{
				{Repo: "org/demo", DefaultBranch: "main", DefaultHeadOID: "abc123"},
			},
			RateLimit: &domain.RateLimitInfo{Cost: 1, Remaining: 4999},
		},
	}

	var stdout, stderr bytes.Buffer
	code := peers.RunCLI(context.Background(), nil, peers.CommandDeps{
		Describer:      stubDescriber{cfg: domain.PreflightConfig{RepoRoot: "/srv/repos/demo"}},
		LocalInspector: local,
		RemoteReader:   remote,
		SlugResolver:   stubSlugResolver{slug: "org/demo"},
		Renderer:       renderer.New(),
		Stdout:         &stdout,
		Stderr:         &stderr,
		WorkDir:        "/srv/repos/demo",
	})
	if code != domain.ExitOK {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
	firstLine := strings.SplitN(stdout.String(), "\n", 2)[0]
	want := "Peer overlap: none (repo=org/demo, worktrees=0 other, open_prs=0, claimed_issues=0, recent_branches=0, origin_head=fresh)"
	if firstLine != want {
		t.Fatalf("firstLine =\n  %q\nwant:\n  %q", firstLine, want)
	}
}

func TestPeersOverlapSignalsFailOnOverlapAndUnverifiedDegradation(t *testing.T) {
	local := &stubLocalInspector{
		workspaces: []domain.WorkspaceEntry{
			{Host: "local", Path: "/srv/repos/demo", RepoSlug: "org/demo", Branch: "main", CurrentTarget: true},
			{Host: "local", Path: "/srv/worktrees/demo/feat-a", RepoSlug: "org/demo", Branch: "feat/a", DirtyCount: 3, IsWorktree: true},
		},
		freshness: &domain.FreshnessStatus{
			DefaultBranch: "main",
			LocalHeadOID:  "old-oid",
			OriginHeadOID: "old-oid",
		},
	}
	remote := &stubRemoteReader{
		batch: domain.RemotePeerBatch{
			Repos: []domain.RepoPeerSnapshot{
				{
					Repo:           "org/demo",
					DefaultBranch:  "main",
					DefaultHeadOID: "new-remote-oid",
					OpenPRs: []domain.PeerPR{
						{Repo: "org/demo", Number: 79, Title: "feat: parity", HeadRefName: "feat/parity", URL: "https://example.test/pr/79"},
					},
					ClaimedIssues: []domain.PeerIssue{
						{Repo: "org/demo", Number: 42, Title: "Track work", URL: "https://example.test/issues/42"},
					},
					RecentBranches: []domain.RecentBranch{
						{Repo: "org/demo", Name: "feat/fresh", CommitOID: "999", CommittedDate: "2026-12-27T11:50:00Z"},
					},
				},
			},
			RateLimit: &domain.RateLimitInfo{Cost: 2, Remaining: 4998},
		},
	}

	probe := stubWorkspaceProbe{
		id: "remote-fleet",
		res: domain.WorkspaceProbeResult{
			Workspaces: []domain.WorkspaceEntry{
				{Host: "host-b", Path: "D:/worktrees/demo/feat-b", RepoSlug: "org/demo", Branch: "feat/b", IsWorktree: true},
				{Host: "host-b", Path: "D:/worktrees/unrelated/feat-z", RepoSlug: "org/unrelated", Branch: "feat/z", IsWorktree: true},
			},
			Failures: []domain.ProbeFailure{
				{Source: "remote-fleet/host-c", Reason: "ssh timeout"},
			},
		},
	}

	cfg := domain.PreflightConfig{
		RepoRoot: "/srv/repos/demo",
		WorkspaceProbeProviders: []domain.WorkspaceProbeSpec{
			{ID: "remote-fleet", Command: []string{"stub"}, Source: domain.ExternalSourceUser},
		},
		RelatedRepos: map[string][]string{
			"org/demo": {"org/shared"},
		},
	}

	deps := peers.CommandDeps{
		Describer:      stubDescriber{cfg: cfg},
		LocalInspector: local,
		BuildProbes: func(_ domain.PreflightConfig, _ domain.RepoContext) []domain.ExternalWorkspaceProbe {
			return []domain.ExternalWorkspaceProbe{probe}
		},
		RemoteReader: remote,
		SlugResolver: stubSlugResolver{slug: "org/demo"},
		Renderer:     renderer.New(),
		WorkDir:      "/srv/repos/demo",
	}

	var stdout, stderr bytes.Buffer
	deps.Stdout = &stdout
	deps.Stderr = &stderr
	code := peers.RunCLI(context.Background(), []string{"--related", "org/extra"}, deps)
	if code != domain.ExitOK {
		t.Fatalf("default mode exit = %d, want 0 (stderr=%s)", code, stderr.String())
	}
	if len(remote.lastRepos) != 3 || remote.lastRepos[0] != "org/demo" || remote.lastRepos[1] != "org/shared" || remote.lastRepos[2] != "org/extra" {
		t.Fatalf("expected merged related repos batch, got %v", remote.lastRepos)
	}

	assertOverlapOutput(t, stdout.String())

	stdout.Reset()
	stderr.Reset()
	code = peers.RunCLI(context.Background(), []string{"--fail-on-overlap", "--json"}, deps)
	if code != domain.ExitFindings {
		t.Fatalf("--fail-on-overlap exit = %d, want %d", code, domain.ExitFindings)
	}
	var parsed domain.PeersReport
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, stdout.String())
	}
	if !parsed.OverlapDetected || parsed.Freshness == nil || !parsed.Freshness.StaleOriginRef || len(parsed.Unverified) != 1 {
		t.Fatalf("unexpected parsed JSON report: %+v", parsed)
	}
}

func TestPeersMergesRelatedReposWithoutDuplicates(t *testing.T) {
	config := domain.PreflightConfig{RelatedRepos: map[string][]string{"Org/Demo": {"org/shared", "org/demo"}}}
	for name, tc := range map[string]struct {
		repo string
		want []string
	}{
		"known repository": {repo: "org/demo", want: []string{"org/demo", "org/shared", "org/extra"}},
		"no repository":    {want: []string{"Org/Shared", "org/extra"}},
	} {
		t.Run(name, func(t *testing.T) {
			remote := &stubRemoteReader{}
			_, err := peers.Execute(context.Background(), peers.ExecuteOptions{
				RepoSlug:     tc.repo,
				RelatedRepos: []string{"Org/Shared, org/extra,", "ORG/EXTRA"},
				Config:       config,
			}, peers.ExecuteDeps{RemoteReader: remote})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(remote.lastRepos, tc.want) {
				t.Errorf("repositories = %q, want %q", remote.lastRepos, tc.want)
			}
		})
	}
}

func assertOverlapOutput(t *testing.T, out string) {
	t.Helper()
	firstLine := strings.SplitN(out, "\n", 2)[0]
	for _, wantSub := range []string{
		"Peer overlap: FOUND",
		"worktrees=2 other",
		"open_prs=1 [#79]",
		"claimed_issues=1 [#42]",
		"recent_branches=1",
		"origin_head=stale",
		"UNVERIFIED: remote-fleet/host-c: ssh timeout",
	} {
		if !strings.Contains(firstLine, wantSub) {
			t.Errorf("summary line missing %q:\n  %s", wantSub, firstLine)
		}
	}
	if strings.Contains(out, "unrelated") {
		t.Errorf("expected unrelated repo workspace to be filtered out without --all-repos:\n%s", out)
	}
	if !strings.Contains(out, "git -C /srv/repos/demo fetch origin") {
		t.Errorf("expected A2 fetch remediation in output:\n%s", out)
	}
}

func TestPeersNoRemoteSpendsZeroGraphQLCallsAndRemoteFailureStaysFailSoft(t *testing.T) {
	local := &stubLocalInspector{
		workspaces: []domain.WorkspaceEntry{
			{Host: "local", Path: "/srv/repos/demo", RepoSlug: "org/demo", Branch: "main", CurrentTarget: true},
		},
	}
	remote := &stubRemoteReader{err: errors.New("api rate limited")}

	var stdout, stderr bytes.Buffer
	code := peers.RunCLI(context.Background(), []string{"--no-remote"}, peers.CommandDeps{
		Describer:      stubDescriber{cfg: domain.PreflightConfig{RepoRoot: "/srv/repos/demo"}},
		LocalInspector: local,
		RemoteReader:   remote,
		SlugResolver:   stubSlugResolver{slug: "org/demo"},
		Renderer:       renderer.New(),
		Stdout:         &stdout,
		Stderr:         &stderr,
		WorkDir:        "/srv/repos/demo",
	})
	if code != domain.ExitOK {
		t.Fatalf("--no-remote exit = %d stderr=%s", code, stderr.String())
	}
	if remote.calls != 0 {
		t.Fatalf("expected 0 remote calls with --no-remote, got %d", remote.calls)
	}

	stdout.Reset()
	stderr.Reset()
	code = peers.RunCLI(context.Background(), nil, peers.CommandDeps{
		Describer:      stubDescriber{cfg: domain.PreflightConfig{RepoRoot: "/srv/repos/demo"}},
		LocalInspector: local,
		RemoteReader:   remote,
		SlugResolver:   stubSlugResolver{slug: "org/demo"},
		Renderer:       renderer.New(),
		Stdout:         &stdout,
		Stderr:         &stderr,
		WorkDir:        "/srv/repos/demo",
	})
	if code != domain.ExitOK {
		t.Fatalf("remote failure exit = %d, want 0 (fail-soft with UNVERIFIED)", code)
	}
	if !strings.Contains(stdout.String(), "UNVERIFIED: github-graphql: api rate limited") {
		t.Fatalf("expected UNVERIFIED github-graphql notice:\n%s", stdout.String())
	}
}

func TestPeersRemoteRepoOverrideDoesNotMixLocalCwdWorktrees(t *testing.T) {
	local := &stubLocalInspector{
		workspaces: []domain.WorkspaceEntry{
			{Host: "local", Path: "/srv/repos/hub", RepoSlug: "org/hub", Branch: "main", CurrentTarget: true},
			{Host: "local", Path: "/srv/worktrees/hub/wt1", RepoSlug: "org/hub", Branch: "feat/hub", IsWorktree: true},
		},
	}
	remote := &stubRemoteReader{
		batch: domain.RemotePeerBatch{
			Repos: []domain.RepoPeerSnapshot{
				{Repo: "org/other-target", DefaultBranch: "main", DefaultHeadOID: "fff"},
			},
		},
	}

	var stdout, stderr bytes.Buffer
	code := peers.RunCLI(context.Background(), []string{"-R", "org/other-target"}, peers.CommandDeps{
		Describer:      stubDescriber{cfg: domain.PreflightConfig{RepoRoot: "/srv/repos/hub"}},
		LocalInspector: local,
		RemoteReader:   remote,
		SlugResolver:   stubSlugResolver{slug: "org/hub"},
		Renderer:       renderer.New(),
		Stdout:         &stdout,
		Stderr:         &stderr,
		WorkDir:        "/srv/repos/hub",
	})
	if code != domain.ExitOK {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
	if local.calls != 0 {
		t.Fatalf("expected local worktrees of cwd repo org/hub to be skipped when -R targets org/other-target, got %d calls", local.calls)
	}
	if !strings.Contains(stdout.String(), "Peer overlap: none (repo=org/other-target") {
		t.Fatalf("unexpected output:\n%s", stdout.String())
	}
}

func TestPeersEnterpriseHostDetectsStaleOriginRef(t *testing.T) {
	local := &stubLocalInspector{
		workspaces: []domain.WorkspaceEntry{
			{Host: "local", Path: "/srv/repos/ent", RepoSlug: "git.example.com/org/ent", Branch: "main", CurrentTarget: true},
		},
		freshness: &domain.FreshnessStatus{
			DefaultBranch: "main",
			LocalHeadOID:  "old-ent-oid",
			OriginHeadOID: "old-ent-oid",
		},
	}
	remote := &stubRemoteReader{
		batch: domain.RemotePeerBatch{
			Repos: []domain.RepoPeerSnapshot{
				{Repo: "git.example.com/org/ent", DefaultBranch: "main", DefaultHeadOID: "new-ent-oid"},
			},
		},
	}

	var stdout, stderr bytes.Buffer
	code := peers.RunCLI(context.Background(), []string{"--json"}, peers.CommandDeps{
		Describer:      stubDescriber{cfg: domain.PreflightConfig{RepoRoot: "/srv/repos/ent"}},
		LocalInspector: local,
		RemoteReader:   remote,
		SlugResolver:   stubSlugResolver{slug: "git.example.com/org/ent"},
		Renderer:       renderer.New(),
		Stdout:         &stdout,
		Stderr:         &stderr,
		WorkDir:        "/srv/repos/ent",
	})
	if code != domain.ExitOK {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
	var parsed domain.PeersReport
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if parsed.Freshness == nil || !parsed.Freshness.StaleOriginRef || parsed.Freshness.RemoteDefaultOID != "new-ent-oid" {
		t.Fatalf("expected enterprise host stale origin detection, got %+v", parsed.Freshness)
	}
}
