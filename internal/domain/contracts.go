package domain

import (
	"context"
	"errors"
	"io"
)

var ErrNoBase = errors.New("no base to compare with")

type RepoContext struct {
	RepoRoot           string
	BaseRef            string
	Profile            Profile
	ChangedOnly        bool
	TrustRepoProviders bool
	TrustedRepos       []string
	Env                []string
	ProcessLimit       int
	Checks             *AutomationChecksPolicy
}

type ProviderBuilder func(cfg PreflightConfig, repoCtx RepoContext) []CheckProvider

type CheckProvider interface {
	Descriptor() ProviderDescriptor
	MatchFiles(files []string) []string
	Probe(ctx context.Context, repoCtx RepoContext) CapabilityProbe
	Run(ctx context.Context, matchedFiles []string, repoCtx RepoContext) ([]Diagnostic, error)
}

type ExclusionFilter interface {
	WithoutExcluded(matchedFiles []string, repoCtx RepoContext) []string
}

type ContractDescriber interface {
	Load(repoRoot string) (PreflightConfig, error)
}

type RulesCheckout interface {
	Hold(ctx context.Context, repoRoot string) (version string, release func())
	Refresh(ctx context.Context, repoRoot string) (version string, err error)
	RefreshInBackground(repoRoot string) error
}

type RemoteContractDescriber interface {
	LoadRemote(ctx context.Context, repo string, ref string, reader RemoteFileReader) (PreflightConfig, error)
}

type ChangeDetector interface {
	ChangedFiles(ctx context.Context, repoRoot string, baseRef string) (files []string, resolvedBase string, err error)
	AllTrackedFiles(ctx context.Context, repoRoot string) ([]string, error)
}

type PullRequestCreateRequest struct {
	WorkDir string
	Args    []string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

type PullRequestGateway interface {
	Create(ctx context.Context, req PullRequestCreateRequest) (int, error)
}

type RepoSlugResolver interface {
	ResolveSlug(ctx context.Context, repoRoot string) (string, error)
}

type RemoteFileReader interface {
	ReadRepoFile(ctx context.Context, repo string, filePath string, ref string) (content []byte, found bool, err error)
}

type RemoteDirectoryReader interface {
	ReadRepoDirectory(ctx context.Context, repo string, directory string, ref string) (files map[string]string, err error)
}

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

type RunWatcher interface {
	WatchRun(ctx context.Context, req WatchRunRequest) (WatchRunResult, error)
}

type RepositoryMetadataReader interface {
	GetRepositoryMetadata(ctx context.Context, repo string) (RepositoryMetadata, error)
}

type CapabilityDispatcher interface {
	RemoteFileReader
	RepositoryMetadataReader
	RunWatcher
	DispatchWorkflow(ctx context.Context, req WorkflowDispatchRequest) (WorkflowDispatchResult, error)
}

type DiagnosticRenderer interface {
	RenderDescribe(w io.Writer, report DescribeReport, asJSON bool) error
	RenderPRCheck(w io.Writer, report PullRequestCheckReport, asJSON bool) error
	RenderCheckSummary(w io.Writer, summary RunSummary, asJSON bool) error
}

type LocalWorkspaceInspector interface {
	InspectLocalWorktrees(ctx context.Context, repoRoot string) ([]WorkspaceEntry, *FreshnessStatus, error)
}

type ExternalWorkspaceProbe interface {
	ID() string
	ProbeWorkspaces(ctx context.Context, req WorkspaceProbeRequest) (WorkspaceProbeResult, error)
}

type WorkspaceProbeBuilder func(cfg PreflightConfig, repoCtx RepoContext) []ExternalWorkspaceProbe

type RemotePeerReader interface {
	ReadPeerSnapshots(ctx context.Context, repos []string, claimLabel string, recentWindowMinutes int) (RemotePeerBatch, error)
}
