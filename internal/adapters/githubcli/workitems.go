package githubcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const issueFieldsAPIVersion = "2026-03-10"

// CommandRunner executes a CLI invocation and returns stdout, stderr, and error.
// Overridable in tests so adapter logic is verified with zero subprocess/network calls.
type CommandRunner func(ctx context.Context, bin string, args []string, stdin []byte) (stdout []byte, stderr []byte, err error)

func defaultCommandRunner(ctx context.Context, bin string, args []string, stdin []byte) ([]byte, []byte, error) {
	if bin == "" {
		bin = ghBinary
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return nil, nil, fmt.Errorf("gh executable not found on PATH: %w", err)
	}
	cmd := exec.CommandContext(ctx, resolved, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	runErr := cmd.Run()
	return outBuf.Bytes(), errBuf.Bytes(), runErr
}

// WorkItemClient implements domain.WorkItemStore via the `gh` CLI.
type WorkItemClient struct {
	Binary string
	Runner CommandRunner
}

// NewWorkItemClient returns a WorkItemClient invoking `gh` from PATH.
func NewWorkItemClient() *WorkItemClient {
	return &WorkItemClient{
		Binary: ghBinary,
		Runner: defaultCommandRunner,
	}
}

func (c *WorkItemClient) run(ctx context.Context, args []string, stdin []byte) ([]byte, []byte, error) {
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

// CreateIssue creates an issue via POST /repos/{owner}/{repo}/issues with optional native type and labels.
func (c *WorkItemClient) CreateIssue(ctx context.Context, req domain.CreateIssueRequest) (domain.CreatedIssue, error) {
	host, owner, repo, ok := domain.SplitHostOwnerRepo(req.Repo)
	if !ok {
		return domain.CreatedIssue{}, fmt.Errorf("invalid repository %q (expected [HOST/]OWNER/REPO)", req.Repo)
	}

	payload := map[string]any{
		"title": req.Title,
		"body":  req.Body,
	}
	if strings.TrimSpace(req.NativeType) != "" {
		payload["type"] = strings.TrimSpace(req.NativeType)
	}
	if len(req.Labels) > 0 {
		payload["labels"] = req.Labels
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return domain.CreatedIssue{}, fmt.Errorf("marshal create issue payload: %w", err)
	}

	endpoint := fmt.Sprintf("repos/%s/%s/issues", url.PathEscape(owner), url.PathEscape(repo))
	args := appendHostnameFlag([]string{"api", "-X", "POST", endpoint, "--input", "-"}, host)
	stdout, stderr, err := c.run(ctx, args, bodyBytes)
	if err != nil {
		return domain.CreatedIssue{}, formatGHAPIError("create issue", endpoint, stderr, err)
	}

	return parseIssueResponse(stdout)
}

// GetIssue fetches an issue by number via GET /repos/{owner}/{repo}/issues/{number}.
func (c *WorkItemClient) GetIssue(ctx context.Context, repoSlug string, number int) (domain.CreatedIssue, error) {
	host, owner, repo, ok := domain.SplitHostOwnerRepo(repoSlug)
	if !ok {
		return domain.CreatedIssue{}, fmt.Errorf("invalid repository %q (expected [HOST/]OWNER/REPO)", repoSlug)
	}
	endpoint := fmt.Sprintf("repos/%s/%s/issues/%d", url.PathEscape(owner), url.PathEscape(repo), number)
	args := appendHostnameFlag([]string{"api", endpoint}, host)
	stdout, stderr, err := c.run(ctx, args, nil)
	if err != nil {
		return domain.CreatedIssue{}, formatGHAPIError("get issue", endpoint, stderr, err)
	}
	return parseIssueResponse(stdout)
}

// LinkSubIssue links a child issue (by database ID) under parentNumber via POST /repos/{o}/{r}/issues/{parent}/sub_issues.
func (c *WorkItemClient) LinkSubIssue(ctx context.Context, repoSlug string, parentNumber int, subIssueID int64) error {
	host, owner, repo, ok := domain.SplitHostOwnerRepo(repoSlug)
	if !ok {
		return fmt.Errorf("invalid repository %q (expected [HOST/]OWNER/REPO)", repoSlug)
	}
	payload, err := json.Marshal(map[string]any{
		"sub_issue_id": subIssueID,
	})
	if err != nil {
		return fmt.Errorf("marshal sub_issue payload: %w", err)
	}
	endpoint := fmt.Sprintf("repos/%s/%s/issues/%d/sub_issues", url.PathEscape(owner), url.PathEscape(repo), parentNumber)
	args := appendHostnameFlag([]string{"api", "-X", "POST", endpoint, "--input", "-"}, host)
	_, stderr, err := c.run(ctx, args, payload)
	if err != nil {
		return formatGHAPIError("link sub-issue", endpoint, stderr, err)
	}
	return nil
}

// LinkBlockedBy links a blocking dependency via POST /repos/{o}/{r}/issues/{n}/dependencies/blocked_by.
func (c *WorkItemClient) LinkBlockedBy(ctx context.Context, repoSlug string, issueNumber int, blockerIssueID int64) error {
	host, owner, repo, ok := domain.SplitHostOwnerRepo(repoSlug)
	if !ok {
		return fmt.Errorf("invalid repository %q (expected [HOST/]OWNER/REPO)", repoSlug)
	}
	payload, err := json.Marshal(map[string]any{
		"issue_id": blockerIssueID,
	})
	if err != nil {
		return fmt.Errorf("marshal blocked_by payload: %w", err)
	}
	endpoint := fmt.Sprintf("repos/%s/%s/issues/%d/dependencies/blocked_by", url.PathEscape(owner), url.PathEscape(repo), issueNumber)
	args := appendHostnameFlag([]string{"api", "-X", "POST", endpoint, "--input", "-"}, host)
	_, stderr, err := c.run(ctx, args, payload)
	if err != nil {
		return formatGHAPIError("link blocked-by dependency", endpoint, stderr, err)
	}
	return nil
}

// ListOrgIssueFields reads org-level issue field definitions via GET /orgs/{org}/issue-fields.
func (c *WorkItemClient) ListOrgIssueFields(ctx context.Context, host string, org string) ([]domain.OrgIssueField, error) {
	trimmedOrg := strings.TrimSpace(org)
	if trimmedOrg == "" {
		return nil, errors.New("organization name must not be empty")
	}
	endpoint := fmt.Sprintf("orgs/%s/issue-fields", url.PathEscape(trimmedOrg))
	args := appendHostnameFlag([]string{"api", endpoint, "-H", "X-GitHub-Api-Version: " + issueFieldsAPIVersion}, host)
	stdout, stderr, err := c.run(ctx, args, nil)
	if err != nil {
		return nil, formatGHAPIError("list org issue fields", endpoint, stderr, err)
	}

	var rawFields []struct {
		ID       int64  `json:"id"`
		Name     string `json:"name"`
		DataType string `json:"data_type"`
		Options  []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"options"`
	}
	if err := json.Unmarshal(stdout, &rawFields); err != nil {
		return nil, fmt.Errorf("parse org issue fields response: %w", err)
	}

	fields := make([]domain.OrgIssueField, 0, len(rawFields))
	for _, rf := range rawFields {
		opts := make([]domain.OrgIssueFieldOption, 0, len(rf.Options))
		for _, opt := range rf.Options {
			opts = append(opts, domain.OrgIssueFieldOption{
				ID:   opt.ID,
				Name: opt.Name,
			})
		}
		fields = append(fields, domain.OrgIssueField{
			ID:       rf.ID,
			Name:     rf.Name,
			DataType: rf.DataType,
			Options:  opts,
		})
	}
	return fields, nil
}

// SetIssueFieldValues assigns org issue field values via POST /repos/{o}/{r}/issues/{n}/issue-field-values.
func (c *WorkItemClient) SetIssueFieldValues(ctx context.Context, repoSlug string, issueNumber int, values []domain.IssueFieldValue) error {
	if len(values) == 0 {
		return nil
	}
	host, owner, repo, ok := domain.SplitHostOwnerRepo(repoSlug)
	if !ok {
		return fmt.Errorf("invalid repository %q (expected [HOST/]OWNER/REPO)", repoSlug)
	}

	entries := make([]map[string]any, 0, len(values))
	for _, v := range values {
		if v.FieldID <= 0 {
			return fmt.Errorf("issue field %q is missing a numeric field_id", v.FieldName)
		}
		entries = append(entries, map[string]any{
			"field_id": v.FieldID,
			"value":    v.Value,
		})
	}
	payload, err := json.Marshal(map[string]any{
		"issue_field_values": entries,
	})
	if err != nil {
		return fmt.Errorf("marshal issue-field-values payload: %w", err)
	}

	endpoint := fmt.Sprintf("repos/%s/%s/issues/%d/issue-field-values", url.PathEscape(owner), url.PathEscape(repo), issueNumber)
	args := appendHostnameFlag([]string{
		"api", "-X", "POST", endpoint,
		"-H", "X-GitHub-Api-Version: " + issueFieldsAPIVersion,
		"--input", "-",
	}, host)
	_, stderr, err := c.run(ctx, args, payload)
	if err != nil {
		return formatGHAPIError("set issue field values", endpoint, stderr, err)
	}
	return nil
}

// CheckArtifactSupport verifies locally that the installed `gh` CLI supports `gh issue artifact create`.
func (c *WorkItemClient) CheckArtifactSupport(ctx context.Context) error {
	_, stderr, err := c.run(ctx, []string{"issue", "artifact", "create", "--help"}, nil)
	if err != nil {
		detail := strings.TrimSpace(string(stderr))
		if detail != "" {
			return fmt.Errorf("installed gh CLI does not support `gh issue artifact create`: %w: %s", err, detail)
		}
		return fmt.Errorf("installed gh CLI does not support `gh issue artifact create`: %w", err)
	}
	return nil
}

// AttachArtifact attaches a native GitHub Issue Artifact via `gh issue artifact create`.
func (c *WorkItemClient) AttachArtifact(ctx context.Context, repoSlug string, issueNumber int, artifact domain.IssueArtifactSpec) error {
	args := []string{
		"issue", "artifact", "create",
		strconv.Itoa(issueNumber),
		"--body-file", artifact.Path,
	}
	if strings.TrimSpace(artifact.Name) != "" {
		args = append(args, "--name", strings.TrimSpace(artifact.Name))
	}
	if canonical, ok := domain.FormatRepoRef(repoSlug); ok {
		args = append(args, "-R", canonical)
	} else if strings.TrimSpace(repoSlug) != "" {
		args = append(args, "-R", strings.TrimSpace(repoSlug))
	}
	_, stderr, err := c.run(ctx, args, nil)
	if err != nil {
		detail := strings.TrimSpace(string(stderr))
		if detail != "" {
			return fmt.Errorf("gh issue artifact create (%s): %w: %s", artifact.Name, err, detail)
		}
		return fmt.Errorf("gh issue artifact create (%s): %w", artifact.Name, err)
	}
	return nil
}

func appendHostnameFlag(args []string, host string) []string {
	if trimmed := strings.TrimSpace(host); trimmed != "" {
		return append(args, "--hostname", trimmed)
	}
	return args
}

func parseIssueResponse(stdout []byte) (domain.CreatedIssue, error) {
	var resp struct {
		ID      int64  `json:"id"`
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
		URL     string `json:"url"`
	}
	if err := json.Unmarshal(stdout, &resp); err != nil {
		return domain.CreatedIssue{}, fmt.Errorf("parse issue API response: %w", err)
	}
	if resp.Number <= 0 {
		return domain.CreatedIssue{}, errors.New("GitHub API returned an issue response without a valid issue number")
	}
	issueURL := resp.HTMLURL
	if issueURL == "" {
		issueURL = resp.URL
	}
	return domain.CreatedIssue{
		ID:     resp.ID,
		Number: resp.Number,
		URL:    issueURL,
	}, nil
}

func formatGHAPIError(action string, endpoint string, stderr []byte, err error) error {
	detail := strings.TrimSpace(string(stderr))
	if detail != "" {
		return fmt.Errorf("%s (%s): %w: %s", action, endpoint, err, detail)
	}
	return fmt.Errorf("%s (%s): %w", action, endpoint, err)
}
