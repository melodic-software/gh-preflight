package domain

import "context"

const SchemaVersionRepositoryFacts = "repository-facts.v1"

type RepositoryFacts struct {
	SchemaVersion       string `json:"schemaVersion"`
	Repository          string `json:"repository"`
	Visibility          string `json:"visibility"`
	ChangeLimit         *int   `json:"changeLimit"`
	CrossRepositoryRead bool   `json:"crossRepositoryRead"`
}

type RemoteAutomationReader interface {
	LoadRemoteAutomation(ctx context.Context, repo string, reader RemoteFileReader) (AutomationConfig, error)
}

func NewRepositoryFacts(repo string, meta RepositoryMetadata, policy AutomationConfig) RepositoryFacts {
	facts := RepositoryFacts{
		SchemaVersion:       SchemaVersionRepositoryFacts,
		Repository:          repo,
		Visibility:          meta.Visibility,
		CrossRepositoryRead: policy.Discovery != nil && policy.Discovery.CrossRepoRead,
	}
	if admission := policy.WorkAdmission; admission != nil && admission.IsEnabled() {
		facts.ChangeLimit = admission.HighWater
	}
	return facts
}
