package domain

import (
	"strconv"
	"strings"
)

const issuesPath = "/issues/"

type IssueRef struct {
	Repo   string `json:"repo,omitempty"`
	Number int    `json:"number"`
}

func (r IssueRef) String() string {
	return r.Repo + "#" + strconv.Itoa(r.Number)
}

func (r IssueRef) Matches(other IssueRef) bool {
	return r.Number == other.Number && (r.Repo == other.Repo || RepoSlugsMatch(r.Repo, other.Repo))
}

func ParseIssueRef(raw, currentRepo string) (IssueRef, bool) {
	if number, ok := parseIssueNumber(strings.TrimPrefix(raw, "#")); ok {
		return IssueRef{Repo: currentRepo, Number: number}, true
	}
	address, _, _ := strings.Cut(raw, "#")
	address, _, _ = strings.Cut(address, "?")
	at := strings.LastIndex(address, issuesPath)
	if at == -1 || !strings.Contains(address[:at], "://") {
		return IssueRef{}, false
	}
	repo, repoOK := FormatRepoRef(address[:at])
	number, numberOK := parseIssueNumber(strings.TrimSuffix(address[at+len(issuesPath):], "/"))
	return IssueRef{Repo: repo, Number: number}, repoOK && numberOK
}

func parseIssueNumber(raw string) (int, bool) {
	number, err := strconv.Atoi(raw)
	return number, err == nil && number > 0
}
