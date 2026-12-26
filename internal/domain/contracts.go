package domain

import (
	"context"
	"io"
)

// RepoContext carries immutable execution context passed to check providers.
type RepoContext struct {
	RepoRoot           string
	Profile            Profile
	TrustRepoProviders bool
	TrustedRepos       []string
	Env                []string
}

// CheckProvider is the core capability port for built-in and external check providers.
type CheckProvider interface {
	Descriptor() ProviderDescriptor
	MatchFiles(files []string) []string
	Probe(ctx context.Context, repoCtx RepoContext) CapabilityProbe
	Run(ctx context.Context, matchedFiles []string, repoCtx RepoContext) ([]Diagnostic, error)
}

// ContractDescriber loads the effective PreflightConfig and PR contract for a repository.
type ContractDescriber interface {
	Load(repoRoot string) (PreflightConfig, error)
}

// ChangeDetector discovers changed or tracked repository-relative file paths.
type ChangeDetector interface {
	ChangedFiles(ctx context.Context, repoRoot string, baseRef string) (files []string, resolvedBase string, err error)
	AllTrackedFiles(ctx context.Context, repoRoot string) ([]string, error)
}

// PullRequestGateway executes pull request creation against the hosting CLI.
type PullRequestGateway interface {
	Create(ctx context.Context, workDir string, args []string, stdin io.Reader, stdout io.Writer, stderr io.Writer) (int, error)
}

// DiagnosticRenderer formats preflight outputs for human or machine consumers.
type DiagnosticRenderer interface {
	RenderDescribe(w io.Writer, report DescribeReport, asJSON bool) error
	RenderPRCheck(w io.Writer, report PullRequestCheckReport, asJSON bool) error
	RenderCheckSummary(w io.Writer, summary RunSummary, asJSON bool) error
}
