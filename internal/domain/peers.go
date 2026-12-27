package domain

// SchemaVersionWorkspaceProbe is the wire protocol version for external workspace-probe providers.
const SchemaVersionWorkspaceProbe = "preflight.workspace-probe.v1"

// Default peer preflight configuration constants.
const (
	DefaultPeerClaimLabel         = "session-owned"
	DefaultPeerRecentMinutes      = 60
	DefaultWorkspaceProbeTimeoutS = 10
	MaxPeerBatchRepos             = 10
)

// WorkspaceEntry represents a discovered local or remote Git checkout or linked worktree.
type WorkspaceEntry struct {
	Host          string `json:"host"`
	Path          string `json:"path"`
	RepoSlug      string `json:"repoSlug,omitempty"`
	Branch        string `json:"branch"`
	Upstream      string `json:"upstream,omitempty"`
	Ahead         int    `json:"ahead"`
	Behind        int    `json:"behind"`
	DirtyCount    int    `json:"dirtyCount"`
	IsWorktree    bool   `json:"isWorktree"`
	IsDetached    bool   `json:"isDetached,omitempty"`
	CurrentTarget bool   `json:"currentTarget,omitempty"`
	Error         string `json:"error,omitempty"`
}

// ProbeFailure records a degraded or unreachable probe or target for UNVERIFIED reporting.
type ProbeFailure struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

// WorkspaceProbeSpec declares an external preflight.workspace-probe.v1 executable.
type WorkspaceProbeSpec struct {
	ID             string                 `json:"id"`
	Summary        string                 `json:"summary,omitempty"`
	Command        []string               `json:"command"`
	Args           []string               `json:"args,omitempty"`
	TimeoutSeconds int                    `json:"timeoutSeconds,omitempty"`
	Source         ExternalProviderSource `json:"source,omitempty"`
	ProviderDir    string                 `json:"providerDir,omitempty"`
	ManifestPath   string                 `json:"manifestPath,omitempty"`
}

// EffectiveTimeoutSeconds returns the configured timeout or the default workspace-probe timeout.
func (s WorkspaceProbeSpec) EffectiveTimeoutSeconds() int {
	if s.TimeoutSeconds > 0 {
		return s.TimeoutSeconds
	}
	return DefaultWorkspaceProbeTimeoutS
}

// WorkspaceProbeRequest carries target metadata into an ExternalWorkspaceProbe.
type WorkspaceProbeRequest struct {
	RepoRoot       string
	RepoSlug       string
	AllRepos       bool
	TimeoutSeconds int
}

// WorkspaceProbeResult holds workspaces and partial failure notices from one probe.
type WorkspaceProbeResult struct {
	Workspaces []WorkspaceEntry `json:"workspaces"`
	Failures   []ProbeFailure   `json:"failures,omitempty"`
}

// PeerPR summarizes an open pull request on a target or related repository.
type PeerPR struct {
	Repo        string `json:"repo"`
	Number      int    `json:"number"`
	Title       string `json:"title"`
	HeadRefName string `json:"headRefName"`
	IsDraft     bool   `json:"isDraft"`
	Author      string `json:"author,omitempty"`
	URL         string `json:"url"`
	UpdatedAt   string `json:"updatedAt"`
}

// PeerIssue summarizes an open claimed issue on a target or related repository.
type PeerIssue struct {
	Repo      string `json:"repo"`
	Number    int    `json:"number"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	UpdatedAt string `json:"updatedAt"`
}

// RecentBranch summarizes a non-default remote branch pushed within the recency window.
type RecentBranch struct {
	Repo          string `json:"repo"`
	Name          string `json:"name"`
	CommitOID     string `json:"commitOid"`
	CommittedDate string `json:"committedDate"`
	Author        string `json:"author,omitempty"`
}

// RateLimitInfo captures GitHub GraphQL cost telemetry returned alongside peer queries.
type RateLimitInfo struct {
	Cost      int    `json:"cost"`
	Remaining int    `json:"remaining"`
	ResetAt   string `json:"resetAt,omitempty"`
}

// RepoPeerSnapshot captures GitHub-side peer signals for one repository.
type RepoPeerSnapshot struct {
	Repo           string         `json:"repo"`
	DefaultBranch  string         `json:"defaultBranch,omitempty"`
	DefaultHeadOID string         `json:"defaultHeadOid,omitempty"`
	OpenPRs        []PeerPR       `json:"openPrs,omitempty"`
	ClaimedIssues  []PeerIssue    `json:"claimedIssues,omitempty"`
	RecentBranches []RecentBranch `json:"recentBranches,omitempty"`
	Error          string         `json:"error,omitempty"`
}

// RemotePeerBatch holds the batched GraphQL results for one or more repositories.
type RemotePeerBatch struct {
	Repos     []RepoPeerSnapshot `json:"repos"`
	RateLimit *RateLimitInfo     `json:"rateLimit,omitempty"`
}

// FreshnessStatus compares local HEAD, local origin/HEAD, and remote default-branch head.
type FreshnessStatus struct {
	DefaultBranch    string `json:"defaultBranch,omitempty"`
	LocalHeadOID     string `json:"localHeadOid,omitempty"`
	OriginHeadOID    string `json:"originHeadOid,omitempty"`
	RemoteDefaultOID string `json:"remoteDefaultOid,omitempty"`
	Ahead            int    `json:"ahead"`
	Behind           int    `json:"behind"`
	StaleOriginRef   bool   `json:"staleOriginRef,omitempty"`
}

// PeersReport is the canonical output model for `gh preflight peers`.
type PeersReport struct {
	SchemaVersion       string           `json:"schemaVersion"`
	Repo                string           `json:"repo,omitempty"`
	RelatedRepos        []string         `json:"relatedRepos,omitempty"`
	RepoRoot            string           `json:"repoRoot,omitempty"`
	ClaimLabel          string           `json:"claimLabel,omitempty"`
	RecentWindowMinutes int              `json:"recentWindowMinutes,omitempty"`
	Freshness           *FreshnessStatus `json:"freshness,omitempty"`
	Workspaces          []WorkspaceEntry `json:"workspaces,omitempty"`
	OpenPRs             []PeerPR         `json:"openPrs,omitempty"`
	ClaimedIssues       []PeerIssue      `json:"claimedIssues,omitempty"`
	RecentBranches      []RecentBranch   `json:"recentBranches,omitempty"`
	RateLimit           *RateLimitInfo   `json:"rateLimit,omitempty"`
	Unverified          []ProbeFailure   `json:"unverified,omitempty"`
	OverlapDetected     bool             `json:"overlapDetected"`
	SummaryLine         string           `json:"summaryLine"`
	Remediations        []string         `json:"remediations,omitempty"`
}
