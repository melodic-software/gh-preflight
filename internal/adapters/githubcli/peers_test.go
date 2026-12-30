package githubcli

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestPeerClientSingleBatchedGraphQLCallWithoutNestedLabels(t *testing.T) {
	fixedNow := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	calls := 0
	var capturedQuery string
	var capturedVars map[string]any

	client := &PeerClient{
		Now: func() time.Time { return fixedNow },
		Runner: func(_ context.Context, _ string, args []string, stdin []byte) ([]byte, []byte, error) {
			calls++
			if len(args) < 3 || args[0] != "api" || args[1] != "graphql" {
				t.Fatalf("unexpected gh args: %v", args)
			}
			var body struct {
				Query     string         `json:"query"`
				Variables map[string]any `json:"variables"`
			}
			if err := json.Unmarshal(stdin, &body); err != nil {
				t.Fatalf("invalid stdin graphql payload: %v", err)
			}
			capturedQuery = body.Query
			capturedVars = body.Variables

			resp := `{
  "data": {
    "rateLimit": { "cost": 2, "remaining": 4998, "resetAt": "2026-12-27T13:00:00Z" },
    "r0": {
      "nameWithOwner": "org-a/repo-one",
      "defaultBranchRef": { "name": "main", "target": { "oid": "aaaa1111" } },
      "pullRequests": {
        "nodes": [
          {
            "number": 12,
            "title": "feat: open change",
            "headRefName": "feat/open-change",
            "isDraft": false,
            "url": "https://github.com/org-a/repo-one/pull/12",
            "updatedAt": "2026-12-27T11:50:00Z",
            "author": { "login": "alice" }
          }
        ]
      },
      "issues": {
        "nodes": [
          {
            "number": 44,
            "title": "In-progress work item",
            "url": "https://github.com/org-a/repo-one/issues/44",
            "updatedAt": "2026-12-27T11:45:00Z"
          }
        ]
      },
      "refs": {
        "nodes": [
          {
            "name": "main",
            "target": { "oid": "aaaa1111", "committedDate": "2026-12-27T11:55:00Z", "author": { "user": { "login": "alice" } } }
          },
          {
            "name": "feat/recent",
            "target": { "oid": "bbbb2222", "committedDate": "2026-12-27T11:30:00Z", "author": { "user": { "login": "bob" } } }
          },
          {
            "name": "feat/old",
            "target": { "oid": "cccc3333", "committedDate": "2026-12-27T09:00:00Z", "author": { "user": { "login": "carol" } } }
          }
        ]
      }
    },
    "r1": {
      "nameWithOwner": "org-a/repo-two",
      "defaultBranchRef": { "name": "main", "target": { "oid": "dddd4444" } },
      "pullRequests": { "nodes": [] },
      "issues": { "nodes": [] },
      "refs": { "nodes": [] }
    }
  }
}`
			return []byte(resp), nil, nil
		},
	}

	batch, err := client.ReadPeerSnapshots(context.Background(), []string{"org-a/repo-one", "org-a/repo-two"}, "session-owned", 60)
	if err != nil {
		t.Fatalf("ReadPeerSnapshots error: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected exactly 1 batched GraphQL call, got %d", calls)
	}

	if !strings.Contains(capturedQuery, "r0: repository(") || !strings.Contains(capturedQuery, "r1: repository(") {
		t.Errorf("expected aliased repositories in GraphQL query:\n%s", capturedQuery)
	}
	if strings.Contains(capturedQuery, "labels(first:") {
		t.Errorf("GraphQL query must not include nested labels(first:) connection:\n%s", capturedQuery)
	}
	if capturedVars["claimLabel"] != "session-owned" || capturedVars["o0"] != "org-a" || capturedVars["n1"] != "repo-two" {
		t.Errorf("unexpected GraphQL variables: %+v", capturedVars)
	}

	assertPeerSnapshots(t, batch)
}

func assertPeerSnapshots(t *testing.T, batch domain.RemotePeerBatch) {
	t.Helper()
	if batch.RateLimit == nil || batch.RateLimit.Cost != 2 || batch.RateLimit.Remaining != 4998 {
		t.Fatalf("unexpected rateLimit: %+v", batch.RateLimit)
	}
	if len(batch.Repos) != 2 {
		t.Fatalf("expected 2 repo snapshots, got %d", len(batch.Repos))
	}

	r0 := batch.Repos[0]
	if r0.DefaultHeadOID != "aaaa1111" || len(r0.OpenPRs) != 1 || len(r0.ClaimedIssues) != 1 {
		t.Fatalf("unexpected r0 snapshot: %+v", r0)
	}
	if len(r0.RecentBranches) != 1 || r0.RecentBranches[0].Name != "feat/recent" || r0.RecentBranches[0].Author != "bob" {
		t.Fatalf("unexpected recentBranches: %+v", r0.RecentBranches)
	}
}

func answeringPeerClient(responses ...string) *PeerClient {
	next := 0
	return &PeerClient{
		Now: func() time.Time { return time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC) },
		Runner: func(context.Context, string, []string, []byte) ([]byte, []byte, error) {
			next++
			return []byte(responses[next-1]), nil, nil
		},
	}
}

func TestPeerClientAddsUpTheRateLimitOfAllHosts(t *testing.T) {
	client := answeringPeerClient(
		`{"data":{"rateLimit":{"cost":2,"remaining":90,"resetAt":"first"},"r0":{"nameWithOwner":"o/one"},"r1":{"nameWithOwner":"o/three"}}}`,
		`{"data":{"rateLimit":{"cost":3,"remaining":40,"resetAt":"second"},"r0":{"nameWithOwner":"o/two"}}}`,
	)
	batch, err := client.ReadPeerSnapshots(context.Background(), []string{"o/one", "ghe.example/o/two", "o/three"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.RateLimitInfo{Cost: 5, Remaining: 40, ResetAt: "second"}
	if batch.RateLimit == nil || *batch.RateLimit != want {
		t.Errorf("rate limit = %+v, want %+v", batch.RateLimit, want)
	}
	for i, want := range []string{"o/one", "ghe.example/o/two", "o/three"} {
		if got := batch.Repos[i].Repo; got != want {
			t.Errorf("repository %d = %q, want %q", i, got, want)
		}
	}
}

func TestPeerClientReportsWhyARepositoryIsMissing(t *testing.T) {
	for name, tc := range map[string]struct {
		response string
		want     string
	}{
		"error of the repository":     {`{"data":{"r0":null},"errors":[{"message":"no access","path":["r0"]},{"message":"partial"}]}`, "no access"},
		"error of the whole response": {`{"data":{"r0":null},"errors":[{"message":"partial"},{"message":"slow"}]}`, "partial; slow"},
		"no error":                    {`{"data":{"r0":null}}`, "repository not found or inaccessible"},
		"unreadable repository":       {`{"data":{"r0":[]},"errors":[{"message":"no access","path":["r0"]}]}`, "decode repository payload"},
		"repository with an error":    {`{"data":{"r0":{"nameWithOwner":"o/one"}},"errors":[{"message":"no issues","path":["r0"]}]}`, "no issues"},
	} {
		t.Run(name, func(t *testing.T) {
			batch, err := answeringPeerClient(tc.response).ReadPeerSnapshots(context.Background(), []string{"o/one"}, "", 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := batch.Repos[0]; got.Repo != "o/one" || !strings.HasPrefix(got.Error, tc.want) {
				t.Errorf("snapshot = %+v, want o/one with error %q", got, tc.want)
			}
		})
	}
}

func TestPeerClientFailsWithoutAnyData(t *testing.T) {
	_, err := answeringPeerClient(`{"errors":[{"message":"bad credentials"}]}`).ReadPeerSnapshots(context.Background(), []string{"o/one"}, "", 0)
	if err == nil || !strings.Contains(err.Error(), "peer GraphQL error: bad credentials") {
		t.Errorf("err = %v, want bad credentials", err)
	}
	_, err = answeringPeerClient().ReadPeerSnapshots(context.Background(), []string{"one"}, "", 0)
	if err == nil || !strings.Contains(err.Error(), "invalid repository") {
		t.Errorf("err = %v, want invalid repository", err)
	}
}

func TestPeerClientKeepsOnlyRecentBranchesWithADate(t *testing.T) {
	batch, err := answeringPeerClient(`{"data":{"r0":{"nameWithOwner":"o/one","refs":{"nodes":[
		{"name":"no-commit"},
		{"name":"no-date","target":{"oid":"1"}},
		{"name":"no-author","target":{"committedDate":"2026-12-27T11:59:00Z"}},
		{"name":"no-account","target":{"committedDate":"2026-12-27T11:59:00Z","author":{"name":"Ada","user":null}}},
		{"name":"account","target":{"committedDate":"2026-12-27T11:59:00Z","author":{"name":"Ada","user":{"login":"ada"}}}}
	]}}}}`).ReadPeerSnapshots(context.Background(), []string{"o/one"}, "", 60)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, branch := range batch.Repos[0].RecentBranches {
		got = append(got, branch.Name+" by "+branch.Author)
	}
	if want := []string{"no-author by ", "no-account by Ada", "account by ada"}; !slices.Equal(got, want) {
		t.Errorf("branches = %q, want %q", got, want)
	}
}

func TestPeerClientEnforcesMaxBatchCap(t *testing.T) {
	client := &PeerClient{}
	repos := []string{
		"o/r1", "o/r2", "o/r3", "o/r4", "o/r5",
		"o/r6", "o/r7", "o/r8", "o/r9", "o/r10", "o/r11",
	}
	_, err := client.ReadPeerSnapshots(context.Background(), repos, "session-owned", 60)
	if err == nil || !strings.Contains(err.Error(), "max 10") {
		t.Fatalf("expected max 10 batch error, got: %v", err)
	}
}

func stubPartialGraphQLNonZeroRunner(_ context.Context, _ string, _ []string, _ []byte) ([]byte, []byte, error) {
	resp := `{
  "data": {
    "rateLimit": { "cost": 1, "remaining": 4999 },
    "r0": {
      "nameWithOwner": "org-a/ok-repo",
      "defaultBranchRef": { "name": "main", "target": { "oid": "1111" } },
      "pullRequests": {
        "nodes": [
          {
            "number": 7,
            "title": "feat: still visible",
            "headRefName": "feat/visible",
            "isDraft": false,
            "url": "https://github.com/org-a/ok-repo/pull/7",
            "updatedAt": "2026-12-27T11:50:00Z"
          }
        ]
      },
      "issues": { "nodes": [] },
      "refs": { "nodes": [] }
    },
    "r1": null
  },
  "errors": [
    { "message": "Could not resolve to a Repository with the name 'org-a/missing'.", "path": ["r1"] }
  ]
}`
	return []byte(resp), []byte("gh: Could not resolve to a Repository"), errors.New("exit status 1")
}

func stubEnterpriseHostRunner(_ context.Context, _ string, _ []string, _ []byte) ([]byte, []byte, error) {
	resp := `{
  "data": {
    "rateLimit": { "cost": 1, "remaining": 4999 },
    "r0": {
      "nameWithOwner": "org-a/repo-one",
      "defaultBranchRef": { "name": "main", "target": { "oid": "remote-ent-oid" } },
      "pullRequests": {
        "nodes": [
          {
            "number": 9,
            "title": "feat: enterprise pr",
            "headRefName": "feat/ent",
            "isDraft": false,
            "url": "https://git.example.com/org-a/repo-one/pull/9",
            "updatedAt": "2026-12-27T11:50:00Z"
          }
        ]
      },
      "issues": { "nodes": [] },
      "refs": { "nodes": [] }
    }
  }
}`
	return []byte(resp), nil, nil
}

func TestPeerClientPartialGraphQLErrorPerRepo(t *testing.T) {
	client := &PeerClient{
		Runner: stubPartialGraphQLNonZeroRunner,
	}

	batch, err := client.ReadPeerSnapshots(context.Background(), []string{"org-a/ok-repo", "org-a/missing"}, "session-owned", 60)
	if err != nil {
		t.Fatalf("expected partial GraphQL data on exit 1 to be preserved, got error: %v", err)
	}
	if len(batch.Repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(batch.Repos))
	}
	if batch.Repos[0].Error != "" || len(batch.Repos[0].OpenPRs) != 1 || batch.Repos[0].OpenPRs[0].Number != 7 {
		t.Errorf("expected ok-repo PR #7 preserved alongside partial error, got %+v", batch.Repos[0])
	}
	if !strings.Contains(batch.Repos[1].Error, "Could not resolve") {
		t.Errorf("expected missing-repo error, got %q", batch.Repos[1].Error)
	}
}

func TestPeerClientPreservesEnterpriseHostname(t *testing.T) {
	client := &PeerClient{
		Runner: stubEnterpriseHostRunner,
	}
	batch, err := client.ReadPeerSnapshots(context.Background(), []string{"git.example.com/org-a/repo-one"}, "session-owned", 60)
	if err != nil {
		t.Fatalf("ReadPeerSnapshots error: %v", err)
	}
	if len(batch.Repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(batch.Repos))
	}
	snap := batch.Repos[0]
	if snap.Repo != "git.example.com/org-a/repo-one" {
		t.Errorf("snap.Repo = %q, want git.example.com/org-a/repo-one", snap.Repo)
	}
	if snap.DefaultHeadOID != "remote-ent-oid" {
		t.Errorf("snap.DefaultHeadOID = %q, want remote-ent-oid", snap.DefaultHeadOID)
	}
	if len(snap.OpenPRs) != 1 || snap.OpenPRs[0].Repo != "git.example.com/org-a/repo-one" {
		t.Errorf("expected PR Repo to preserve enterprise host, got %+v", snap.OpenPRs)
	}
}
