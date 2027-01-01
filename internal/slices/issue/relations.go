package issue

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const defaultHost = "github.com"

func parseRelatesTo(entries []string, repo string) ([]domain.IssueRef, error) {
	var refs []domain.IssueRef
	for _, part := range strings.Split(strings.Join(entries, ","), ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		ref, ok := domain.ParseIssueRef(trimmed, repo)
		if !ok {
			return nil, fmt.Errorf("invalid issue %q in --relates-to (expected an issue number or URL)", trimmed)
		}
		if repo != "" && hostOf(ref.Repo) != hostOf(repo) {
			return nil, fmt.Errorf("issue %q in --relates-to is on another host than %s", trimmed, repo)
		}
		if !slices.ContainsFunc(refs, ref.Matches) {
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

func hostOf(repo string) string {
	host, _, _ := domain.NormalizeRepoSlug(repo)
	return cmp.Or(host, strings.ToLower(os.Getenv("GH_HOST")), defaultHost)
}

type relation struct {
	step    string
	issueID int64
	add     func(ctx context.Context, repo string, issueNumber int, issueID int64) error
}

func resolveRelations(ctx context.Context, report *domain.IssueCreateReport, store domain.WorkItemStore) ([]relation, error) {
	var relations []relation
	for _, number := range report.BlockedBy {
		blocker, err := store.GetIssue(ctx, report.Repo, number)
		if err != nil {
			return nil, fmt.Errorf("resolving blocker #%d: %w", number, err)
		}
		relations = append(relations, relation{fmt.Sprintf("linking blocked-by #%d", number), blocker.ID, store.LinkBlockedBy})
	}
	for _, ref := range report.RelatesTo {
		related, err := store.GetIssue(ctx, ref.Repo, ref.Number)
		if err != nil {
			return nil, fmt.Errorf("resolving related issue %s: %w", ref, err)
		}
		relations = append(relations, relation{fmt.Sprintf("setting relates-to %s", ref), related.ID, store.LinkRelatesTo})
	}
	return relations, nil
}
