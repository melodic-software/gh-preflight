package domain

import (
	"context"
	"io"
)

// RepoContext carries immutable execution context passed to check providers.
type RepoContext struct {
	RepoRoot           string
	BaseRef            string
	Profile            Profile
	ChangedOnly        bool
	TrustRepoProviders bool
	TrustedRepos       []string
	Env                []string
	Checks             *AutomationChecksPolicy
}

// ProviderBuilder constructs all built-in and external CheckProviders for a loaded config.
type ProviderBuilder func(cfg PreflightConfig, repoCtx RepoContext) []CheckProvider

// CheckProvider is the core capability port for built-in and external check providers.
type CheckProvider interface {
	Descriptor() ProviderDescriptor
	MatchFiles(files []string) []string
	Probe(ctx context.Context, repoCtx RepoContext) CapabilityProbe
	Run(ctx context.Context, matchedFiles []string, repoCtx RepoContext) ([]Diagnostic, error)
}

type ExclusionFilter interface {
	WithoutExcluded(matchedFiles []string, repoCtx RepoContext) []string
}

// ContractDescriber loads the effective PreflightConfig and PR contract for a repository.
type ContractDescriber interface {
	Load(repoRoot string) (PreflightConfig, error)
}

type RulesCheckout interface {
	Hold(ctx context.Context, repoRoot string) (version string, release func())
	Refresh(ctx context.Context, repoRoot string) (version string, err error)
	RefreshInBackground(repoRoot string) error
}

// RemoteContractDescriber loads the effective PreflightConfig for a remote owner/repo.
type RemoteContractDescriber interface {
	LoadRemote(ctx context.Context, repo string, ref string, reader RemoteFileReader) (PreflightConfig, error)
}

// ChangeDetector discovers changed or tracked repository-relative file paths.
type ChangeDetector interface {
	ChangedFiles(ctx context.Context, repoRoot string, baseRef string) (files []string, resolvedBase string, err error)
	AllTrackedFiles(ctx context.Context, repoRoot string) ([]string, error)
}

// PullRequestCreateRequest carries the invocation parameters for `gh pr create`.
type PullRequestCreateRequest struct {
	WorkDir string
	Args    []string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

// PullRequestGateway executes pull request creation against the hosting CLI.
type PullRequestGateway interface {
	Create(ctx context.Context, req PullRequestCreateRequest) (int, error)
}

// RepoSlugResolver resolves the canonical owner/repo slug for a local git checkout.
type RepoSlugResolver interface {
	ResolveSlug(ctx context.Context, repoRoot string) (string, error)
}

// RemoteFileReader fetches repository file contents from a remote GitHub repository.
type RemoteFileReader interface {
	ReadRepoFile(ctx context.Context, repo string, filePath string, ref string) (content []byte, found bool, err error)
}

type RemoteDirectoryReader interface {
	ReadRepoDirectory(ctx context.Context, repo string, directory string, ref string) (files map[string]string, err error)
}

// WorkItemStore abstracts issue creation, linking, org issue fields, and artifact attachment.
type WorkItemStore interface {
	CreateIssue(ctx context.Context, req CreateIssueRequest) (CreatedIssue, error)
	GetIssue(ctx context.Context, repo string, number int) (CreatedIssue, error)
	LinkSubIssue(ctx context.Context, repo string, parentNumber int, subIssueID int64) error
	LinkBlockedBy(ctx context.Context, repo string, issueNumber int, blockerIssueID int64) error
	ListOrgIssueFields(ctx context.Context, host string, org string) ([]OrgIssueField, error)
	SetIssueFieldValues(ctx context.Context, repo string, issueNumber int, values []IssueFieldValue) error
	CheckArtifactSupport(ctx context.Context) error
	AttachArtifact(ctx context.Context, repo string, issueNumber int, artifact IssueArtifactSpec) error
}

// RunWatcher observes a workflow run until completion.
type RunWatcher interface {
	WatchRun(ctx context.Context, req WatchRunRequest) (WatchRunResult, error)
}

// RepositoryMetadataReader fetches repository numeric ID and visibility metadata.
type RepositoryMetadataReader interface {
	GetRepositoryMetadata(ctx context.Context, repo string) (RepositoryMetadata, error)
}

// CapabilityDispatcher reads remote repository files, queries repository metadata,
// dispatches workflow runs, and optionally watches runs to completion.
type CapabilityDispatcher interface {
	RemoteFileReader
	RepositoryMetadataReader
	RunWatcher
	DispatchWorkflow(ctx context.Context, req WorkflowDispatchRequest) (WorkflowDispatchResult, error)
}

// DiagnosticRenderer formats preflight outputs for human or machine consumers.
type DiagnosticRenderer interface {
	RenderDescribe(w io.Writer, report DescribeReport, asJSON bool) error
	RenderPRCheck(w io.Writer, report PullRequestCheckReport, asJSON bool) error
	RenderCheckSummary(w io.Writer, summary RunSummary, asJSON bool) error
}

// LocalWorkspaceInspector inspects local Git worktrees and origin/HEAD freshness for a checkout.
type LocalWorkspaceInspector interface {
	InspectLocalWorktrees(ctx context.Context, repoRoot string) ([]WorkspaceEntry, *FreshnessStatus, error)
}

// ExternalWorkspaceProbe queries an optional trusted external provider for cross-host
// or extra-root Git workspaces.
type ExternalWorkspaceProbe interface {
	ID() string
	ProbeWorkspaces(ctx context.Context, req WorkspaceProbeRequest) (WorkspaceProbeResult, error)
}

// WorkspaceProbeBuilder constructs all configured ExternalWorkspaceProbes for a loaded config.
type WorkspaceProbeBuilder func(cfg PreflightConfig, repoCtx RepoContext) []ExternalWorkspaceProbe

// RemotePeerReader fetches open PRs, claimed issues, default-branch OID, and recent branches
// for one or more GitHub repositories in a single batched GraphQL call.
type RemotePeerReader interface {
	ReadPeerSnapshots(ctx context.Context, repos []string, claimLabel string, recentWindowMinutes int) (RemotePeerBatch, error)
}
