package domain

import "context"

const SchemaVersionRepositoryFacts = "repository-facts.v1"

type RepositoryFacts struct {
	SchemaVersion       string         `json:"schemaVersion"`
	Repository          string         `json:"repository"`
	Visibility          string         `json:"visibility"`
	CrossRepositoryRead bool           `json:"crossRepositoryRead"`
	UsageAllowance      UsageAllowance `json:"usageAllowance"`
	ChangesAllowed      *bool          `json:"changesAllowed"`
}

type RepositoryMetadata struct {
	Visibility string
	Private    bool
}

type RemoteAutomationReader interface {
	LoadRemoteAutomation(ctx context.Context, repo string, reader RemoteFileReader) (AutomationConfig, error)
}

func NewRepositoryFacts(repo string, meta RepositoryMetadata, allowance UsageAllowance, policy AutomationConfig, capability string) RepositoryFacts {
	return RepositoryFacts{
		SchemaVersion:       SchemaVersionRepositoryFacts,
		Repository:          repo,
		Visibility:          meta.Visibility,
		CrossRepositoryRead: policy.Discovery != nil && policy.Discovery.CrossRepoRead,
		UsageAllowance:      allowance,
		ChangesAllowed:      policy.Capabilities[capability].AllowsChanges(),
	}
}
