package githubcli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

type RepositoryClient struct {
	Binary string
	Runner CommandRunner
}

func NewRepositoryClient() *RepositoryClient {
	return &RepositoryClient{
		Binary: ghBinary,
		Runner: defaultCommandRunner,
	}
}

func (c *RepositoryClient) run(ctx context.Context, args []string) ([]byte, []byte, error) {
	runner := c.Runner
	if runner == nil {
		runner = defaultCommandRunner
	}
	bin := c.Binary
	if bin == "" {
		bin = ghBinary
	}
	return runner(ctx, bin, args, nil)
}

func invalidRepositoryError(repoSlug string) error {
	return fmt.Errorf("invalid repository %q (expected [HOST/]OWNER/REPO)", repoSlug)
}

func repositoryEndpoint(repoSlug string) (host string, endpoint string, err error) {
	host, owner, repo, ok := domain.SplitHostOwnerRepo(repoSlug)
	if !ok {
		return "", "", invalidRepositoryError(repoSlug)
	}
	return host, fmt.Sprintf("repos/%s/%s", url.PathEscape(owner), url.PathEscape(repo)), nil
}

func (c *RepositoryClient) ReadRepoFile(ctx context.Context, repoSlug string, filePath string, ref string) ([]byte, bool, error) {
	host, repoEndpoint, err := repositoryEndpoint(repoSlug)
	if err != nil {
		return nil, false, err
	}
	cleanPath := strings.TrimPrefix(strings.TrimSpace(filePath), "/")
	if cleanPath == "" {
		return nil, false, fmt.Errorf("remote file path must not be empty")
	}

	segments := strings.Split(cleanPath, "/")
	for i, seg := range segments {
		segments[i] = url.PathEscape(seg)
	}
	endpoint := fmt.Sprintf("%s/contents/%s", repoEndpoint, strings.Join(segments, "/"))
	if trimmedRef := strings.TrimSpace(ref); trimmedRef != "" {
		endpoint += "?ref=" + url.QueryEscape(trimmedRef)
	}

	args := appendHostnameFlag([]string{
		"api", endpoint,
		"-H", "Accept: application/vnd.github.raw+json",
	}, host)
	stdout, stderr, err := c.run(ctx, args)
	if err != nil {
		if isNotFoundOutput(stderr, stdout) {
			return nil, false, nil
		}
		return nil, false, formatGHAPIError("read remote file", endpoint, stderr, err)
	}
	return stdout, true, nil
}

func (c *RepositoryClient) GetRepositoryMetadata(ctx context.Context, repoSlug string) (domain.RepositoryMetadata, error) {
	host, endpoint, err := repositoryEndpoint(repoSlug)
	if err != nil {
		return domain.RepositoryMetadata{}, err
	}
	args := appendHostnameFlag([]string{"api", endpoint}, host)
	stdout, stderr, err := c.run(ctx, args)
	if err != nil {
		return domain.RepositoryMetadata{}, formatGHAPIError("read repository metadata", endpoint, stderr, err)
	}
	var payload struct {
		ID         int64  `json:"id"`
		Visibility string `json:"visibility"`
		Private    bool   `json:"private"`
	}
	if err := json.Unmarshal(stdout, &payload); err != nil {
		return domain.RepositoryMetadata{}, fmt.Errorf("parse repository metadata for %s: %w", repoSlug, err)
	}
	if payload.ID <= 0 {
		return domain.RepositoryMetadata{}, fmt.Errorf("repository metadata for %s returned invalid numeric id %d", repoSlug, payload.ID)
	}
	vis := strings.ToLower(strings.TrimSpace(payload.Visibility))
	if vis == "" {
		if payload.Private {
			vis = "private"
		} else {
			vis = "public"
		}
	}
	return domain.RepositoryMetadata{
		Visibility: vis,
		Private:    payload.Private,
	}, nil
}

func isNotFoundOutput(stderr []byte, stdout []byte) bool {
	combined := strings.ToLower(string(stderr) + "\n" + string(stdout))
	return strings.Contains(combined, "http 404") ||
		strings.Contains(combined, "\"status\": \"404\"") ||
		strings.Contains(combined, "\"status\":\"404\"") ||
		strings.Contains(combined, "404 not found")
}
