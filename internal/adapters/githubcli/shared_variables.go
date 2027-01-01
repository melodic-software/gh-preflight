package githubcli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const maxSharedVariablesPerPage = 30

type sharedVariablePage struct {
	Variables []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"variables"`
}

func (c *RepositoryClient) ReadSharedVariable(ctx context.Context, repoSlug string, name string) (string, error) {
	host, repoEndpoint, err := repositoryEndpoint(repoSlug)
	if err != nil {
		return "", err
	}
	endpoint := fmt.Sprintf("%s/actions/organization-variables?per_page=%d", repoEndpoint, maxSharedVariablesPerPage)
	args := appendHostnameFlag([]string{"api", "--paginate", "--slurp", endpoint}, host)
	stdout, stderr, err := c.run(ctx, args)
	if err != nil {
		return "", formatGHAPIError("read shared variables", endpoint, stderr, err)
	}
	var pages []sharedVariablePage
	if err := json.Unmarshal(stdout, &pages); err != nil {
		return "", fmt.Errorf("parse shared variables for %s: %w", repoSlug, err)
	}
	for _, page := range pages {
		for _, variable := range page.Variables {
			if strings.EqualFold(variable.Name, name) {
				return variable.Value, nil
			}
		}
	}
	return "", fmt.Errorf("organization variable %q is not shared with %s", name, repoSlug)
}
