package githubcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const peerRepoFieldsFragment = `fragment PeerRepoFields on Repository {
  nameWithOwner
  defaultBranchRef {
    name
    target {
      oid
    }
  }
  pullRequests(states: OPEN, first: 20, orderBy: {field: UPDATED_AT, direction: DESC}) {
    nodes {
      number
      title
      headRefName
      isDraft
      url
      updatedAt
      author {
        login
      }
    }
  }
  issues(states: OPEN, labels: [$claimLabel], first: 15, orderBy: {field: UPDATED_AT, direction: DESC}) {
    nodes {
      number
      title
      url
      updatedAt
    }
  }
  refs(refPrefix: "refs/heads/", first: 20, orderBy: {field: TAG_COMMIT_DATE, direction: DESC}) {
    nodes {
      name
      target {
        ... on Commit {
          oid
          committedDate
          author {
            name
            user {
              login
            }
          }
        }
      }
    }
  }
}`

// PeerClient implements domain.RemotePeerReader via a single batched `gh api graphql` call.
type PeerClient struct {
	Binary string
	Runner CommandRunner
	Now    func() time.Time
}

// NewPeerClient returns a PeerClient invoking `gh` from PATH.
func NewPeerClient() *PeerClient {
	return &PeerClient{
		Binary: ghBinary,
		Runner: defaultCommandRunner,
		Now:    time.Now,
	}
}

func (c *PeerClient) run(ctx context.Context, args []string, stdin []byte) ([]byte, []byte, error) {
	runner := c.Runner
	if runner == nil {
		runner = defaultCommandRunner
	}
	bin := c.Binary
	if bin == "" {
		bin = ghBinary
	}
	return runner(ctx, bin, args, stdin)
}

func (c *PeerClient) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

type parsedRepoTarget struct {
	index    int
	rawSlug  string
	host     string
	owner    string
	name     string
	aliasKey string
}

// ReadPeerSnapshots fetches open PRs, claimed issues, default-branch OID, and recent non-default
// branches across up to domain.MaxPeerBatchRepos repositories in one aliased GraphQL HTTP call
// per GitHub host (55 connection nodes per repo; zero nested label connections).
func (c *PeerClient) ReadPeerSnapshots(ctx context.Context, repos []string, claimLabel string, recentWindowMinutes int) (domain.RemotePeerBatch, error) {
	if len(repos) == 0 {
		return domain.RemotePeerBatch{}, nil
	}
	if len(repos) > domain.MaxPeerBatchRepos {
		return domain.RemotePeerBatch{}, fmt.Errorf("too many repositories for batched peer query (%d > max %d)", len(repos), domain.MaxPeerBatchRepos)
	}

	label := strings.TrimSpace(claimLabel)
	if label == "" {
		label = domain.DefaultPeerClaimLabel
	}
	if recentWindowMinutes <= 0 {
		recentWindowMinutes = domain.DefaultPeerRecentMinutes
	}

	hostOrder := make([]string, 0, 1)
	byHost := make(map[string][]parsedRepoTarget)
	for i, slug := range repos {
		host, owner, name, ok := domain.SplitHostOwnerRepo(slug)
		if !ok {
			return domain.RemotePeerBatch{}, invalidRepositoryError(slug)
		}
		if _, exists := byHost[host]; !exists {
			hostOrder = append(hostOrder, host)
		}
		byHost[host] = append(byHost[host], parsedRepoTarget{
			index:   i,
			rawSlug: slug,
			host:    host,
			owner:   owner,
			name:    name,
		})
	}

	snapshots := make([]domain.RepoPeerSnapshot, len(repos))
	var combinedLimit *domain.RateLimitInfo
	cutoff := c.now().Add(-time.Duration(recentWindowMinutes) * time.Minute)

	for _, host := range hostOrder {
		group := byHost[host]
		hostSnaps, rl, err := c.readHostSnapshots(ctx, host, group, label, cutoff)
		if err != nil {
			return domain.RemotePeerBatch{}, err
		}
		for idx, snap := range hostSnaps {
			snapshots[idx] = snap
		}
		if rl != nil {
			if combinedLimit == nil {
				combinedLimit = rl
			} else {
				combinedLimit.Cost += rl.Cost
				combinedLimit.Remaining = rl.Remaining
				combinedLimit.ResetAt = rl.ResetAt
			}
		}
	}

	return domain.RemotePeerBatch{
		Repos:     snapshots,
		RateLimit: combinedLimit,
	}, nil
}

func (c *PeerClient) readHostSnapshots(ctx context.Context, host string, group []parsedRepoTarget, label string, cutoff time.Time) (map[int]domain.RepoPeerSnapshot, *domain.RateLimitInfo, error) {
	query, vars := buildBatchedPeerGraphQL(group, label)
	payload, err := json.Marshal(map[string]any{
		"query":     query,
		"variables": vars,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("marshal peer GraphQL payload: %w", err)
	}

	args := appendHostnameFlag([]string{"api", "graphql", "--input", "-"}, host)
	stdout, stderr, runErr := c.run(ctx, args, payload)
	if runErr == nil {
		return parseBatchedPeerGraphQLResponse(stdout, group, cutoff)
	}
	if len(bytes.TrimSpace(stdout)) > 0 {
		if snaps, rl, err := parseBatchedPeerGraphQLResponse(stdout, group, cutoff); err == nil {
			return snaps, rl, nil
		}
	}
	return nil, nil, formatGHAPIError("peer GraphQL query", "graphql", stderr, runErr)
}

func buildBatchedPeerGraphQL(targets []parsedRepoTarget, claimLabel string) (string, map[string]any) {
	var varDecls []string
	var repoSelections []string
	vars := map[string]any{
		"claimLabel": claimLabel,
	}
	varDecls = append(varDecls, "$claimLabel: String!")

	for i := range targets {
		alias := "r" + strconv.Itoa(i)
		ownerVar := "o" + strconv.Itoa(i)
		nameVar := "n" + strconv.Itoa(i)
		targets[i].aliasKey = alias
		varDecls = append(varDecls, "$"+ownerVar+": String!", "$"+nameVar+": String!")
		repoSelections = append(repoSelections, fmt.Sprintf("  %s: repository(owner: $%s, name: $%s) { ...PeerRepoFields }", alias, ownerVar, nameVar))
		vars[ownerVar] = targets[i].owner
		vars[nameVar] = targets[i].name
	}

	var b strings.Builder
	fmt.Fprintf(&b, "query(%s) {\n", strings.Join(varDecls, ", "))
	b.WriteString("  rateLimit { cost remaining resetAt }\n")
	for _, sel := range repoSelections {
		b.WriteString(sel)
		b.WriteByte('\n')
	}
	b.WriteString("}\n\n")
	b.WriteString(peerRepoFieldsFragment)
	return b.String(), vars
}

type graphqlPeerResponse struct {
	Data   map[string]json.RawMessage `json:"data"`
	Errors []struct {
		Message string `json:"message"`
		Path    []any  `json:"path"`
	} `json:"errors"`
}

type graphqlRepoNode struct {
	NameWithOwner    string `json:"nameWithOwner"`
	DefaultBranchRef *struct {
		Name   string `json:"name"`
		Target *struct {
			OID string `json:"oid"`
		} `json:"target"`
	} `json:"defaultBranchRef"`
	PullRequests struct {
		Nodes []struct {
			Number      int    `json:"number"`
			Title       string `json:"title"`
			HeadRefName string `json:"headRefName"`
			IsDraft     bool   `json:"isDraft"`
			URL         string `json:"url"`
			UpdatedAt   string `json:"updatedAt"`
			Author      *struct {
				Login string `json:"login"`
			} `json:"author"`
		} `json:"nodes"`
	} `json:"pullRequests"`
	Issues struct {
		Nodes []struct {
			Number    int    `json:"number"`
			Title     string `json:"title"`
			URL       string `json:"url"`
			UpdatedAt string `json:"updatedAt"`
		} `json:"nodes"`
	} `json:"issues"`
	Refs struct {
		Nodes []struct {
			Name   string `json:"name"`
			Target *struct {
				OID           string `json:"oid"`
				CommittedDate string `json:"committedDate"`
				Author        *struct {
					Name string `json:"name"`
					User *struct {
						Login string `json:"login"`
					} `json:"user"`
				} `json:"author"`
			} `json:"target"`
		} `json:"nodes"`
	} `json:"refs"`
}

func parseBatchedPeerGraphQLResponse(stdout []byte, targets []parsedRepoTarget, cutoff time.Time) (map[int]domain.RepoPeerSnapshot, *domain.RateLimitInfo, error) {
	var resp graphqlPeerResponse
	if err := json.Unmarshal(stdout, &resp); err != nil {
		return nil, nil, fmt.Errorf("parse peer GraphQL response: %w", err)
	}

	aliasErrors, topLevelErrors := resp.splitErrors()

	if len(resp.Data) == 0 && len(topLevelErrors) > 0 {
		return nil, nil, fmt.Errorf("peer GraphQL error: %s", strings.Join(topLevelErrors, "; "))
	}

	rateLimit := resp.rateLimit()

	results := make(map[int]domain.RepoPeerSnapshot, len(targets))
	for _, target := range targets {
		snap := domain.RepoPeerSnapshot{
			Repo: target.rawSlug,
		}
		rawRepo, exists := resp.Data[target.aliasKey]
		if !exists || len(rawRepo) == 0 || string(rawRepo) == "null" {
			if msg, hasErr := aliasErrors[target.aliasKey]; hasErr {
				snap.Error = msg
			} else if len(topLevelErrors) > 0 {
				snap.Error = strings.Join(topLevelErrors, "; ")
			} else {
				snap.Error = "repository not found or inaccessible"
			}
			results[target.index] = snap
			continue
		}

		var node graphqlRepoNode
		if err := json.Unmarshal(rawRepo, &node); err != nil {
			snap.Error = fmt.Sprintf("decode repository payload: %v", err)
			results[target.index] = snap
			continue
		}

		snap = node.snapshot(target, cutoff)
		if msg, hasErr := aliasErrors[target.aliasKey]; hasErr {
			snap.Error = msg
		}
		results[target.index] = snap
	}

	return results, rateLimit, nil
}

func (resp graphqlPeerResponse) rateLimit() *domain.RateLimitInfo {
	if rawRL, ok := resp.Data["rateLimit"]; ok && len(rawRL) > 0 && string(rawRL) != "null" {
		var rl domain.RateLimitInfo
		if err := json.Unmarshal(rawRL, &rl); err == nil {
			return &rl
		}
	}
	return nil
}

func (node *graphqlRepoNode) snapshot(target parsedRepoTarget, cutoff time.Time) domain.RepoPeerSnapshot {
	repoName := node.NameWithOwner
	if repoName == "" {
		repoName = target.owner + "/" + target.name
	}
	if target.host != "" && !strings.EqualFold(target.host, "github.com") {
		repoName = target.host + "/" + repoName
	}
	snap := domain.RepoPeerSnapshot{Repo: repoName}
	if node.DefaultBranchRef != nil {
		snap.DefaultBranch = node.DefaultBranchRef.Name
		if node.DefaultBranchRef.Target != nil {
			snap.DefaultHeadOID = node.DefaultBranchRef.Target.OID
		}
	}

	for _, pr := range node.PullRequests.Nodes {
		author := ""
		if pr.Author != nil {
			author = pr.Author.Login
		}
		snap.OpenPRs = append(snap.OpenPRs, domain.PeerPR{
			Repo:        repoName,
			Number:      pr.Number,
			Title:       pr.Title,
			HeadRefName: pr.HeadRefName,
			IsDraft:     pr.IsDraft,
			Author:      author,
			URL:         pr.URL,
			UpdatedAt:   pr.UpdatedAt,
		})
	}

	for _, iss := range node.Issues.Nodes {
		snap.ClaimedIssues = append(snap.ClaimedIssues, domain.PeerIssue{
			Repo:      repoName,
			Number:    iss.Number,
			Title:     iss.Title,
			URL:       iss.URL,
			UpdatedAt: iss.UpdatedAt,
		})
	}

	node.appendRecentBranches(&snap, cutoff)
	return snap
}

func (node *graphqlRepoNode) appendRecentBranches(snap *domain.RepoPeerSnapshot, cutoff time.Time) {
	for _, ref := range node.Refs.Nodes {
		if ref.Name == "" || ref.Name == snap.DefaultBranch || ref.Target == nil {
			continue
		}
		if ref.Target.CommittedDate == "" {
			continue
		}
		ts, err := time.Parse(time.RFC3339, ref.Target.CommittedDate)
		if err != nil {
			continue
		}
		if ts.Before(cutoff) {
			continue
		}
		author := ""
		if ref.Target.Author != nil {
			if ref.Target.Author.User != nil && ref.Target.Author.User.Login != "" {
				author = ref.Target.Author.User.Login
			} else {
				author = ref.Target.Author.Name
			}
		}
		snap.RecentBranches = append(snap.RecentBranches, domain.RecentBranch{
			Repo:          snap.Repo,
			Name:          ref.Name,
			CommitOID:     ref.Target.OID,
			CommittedDate: ref.Target.CommittedDate,
			Author:        author,
		})
	}
}

func (resp graphqlPeerResponse) splitErrors() (map[string]string, []string) {
	aliasErrors := make(map[string]string)
	var topLevelErrors []string
	for _, gqlErr := range resp.Errors {
		msg := strings.TrimSpace(gqlErr.Message)
		if msg == "" {
			continue
		}
		if len(gqlErr.Path) > 0 {
			if alias, ok := gqlErr.Path[0].(string); ok {
				if _, exists := aliasErrors[alias]; !exists {
					aliasErrors[alias] = msg
				}
				continue
			}
		}
		topLevelErrors = append(topLevelErrors, msg)
	}
	return aliasErrors, topLevelErrors
}
