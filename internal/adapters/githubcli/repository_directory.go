package githubcli

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const directoryFilesQuery = `query($owner: String!, $name: String!, $expression: String!) {
  repository(owner: $owner, name: $name) {
    object(expression: $expression) {
      ... on Tree { entries { name object { ... on Blob { text } } } }
    }
  }
}`

type directoryFilesResponse struct {
	Data struct {
		Repository struct {
			Object struct {
				Entries []struct {
					Name   string `json:"name"`
					Object struct {
						Text *string `json:"text"`
					} `json:"object"`
				} `json:"entries"`
			} `json:"object"`
		} `json:"repository"`
	} `json:"data"`
}

func (c *RepositoryClient) ReadRepoDirectory(ctx context.Context, repoSlug string, directory string, ref string) (map[string]string, error) {
	host, owner, name, ok := domain.SplitHostOwnerRepo(repoSlug)
	if !ok {
		return nil, invalidRepositoryError(repoSlug)
	}
	expression := ref + ":" + strings.TrimPrefix(path.Join("/", directory), "/")
	args := appendHostnameFlag([]string{
		"api", "graphql",
		"-f", "query=" + directoryFilesQuery,
		"-f", "owner=" + owner,
		"-f", "name=" + name,
		"-f", "expression=" + expression,
	}, host)
	stdout, stderr, err := c.run(ctx, args)
	if err != nil {
		return nil, formatGHAPIError("read remote directory", expression, stderr, err)
	}
	var response directoryFilesResponse
	if err := json.Unmarshal(stdout, &response); err != nil {
		return nil, fmt.Errorf("parse remote directory %s of %s: %w", expression, repoSlug, err)
	}
	files := make(map[string]string)
	for _, entry := range response.Data.Repository.Object.Entries {
		if entry.Object.Text != nil {
			files[entry.Name] = *entry.Object.Text
		}
	}
	return files, nil
}
