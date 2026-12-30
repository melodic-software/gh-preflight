package domain

const SchemaVersionWorkspaceProbe = "preflight.workspace-probe.v1"

const (
	DefaultPeerClaimLabel         = "session-owned"
	DefaultPeerRecentMinutes      = 60
	DefaultWorkspaceProbeTimeoutS = 10
	MaxPeerBatchRepos             = 10
)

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

type ProbeFailure struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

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

func (s WorkspaceProbeSpec) EffectiveTimeoutSeconds() int {
	if s.TimeoutSeconds > 0 {
		return s.TimeoutSeconds
	}
	return DefaultWorkspaceProbeTimeoutS
}

type WorkspaceProbeRequest struct {
	RepoRoot       string
	RepoSlug       string
	AllRepos       bool
	TimeoutSeconds int
}

type WorkspaceProbeResult struct {
	Workspaces []WorkspaceEntry `json:"workspaces"`
	Failures   []ProbeFailure   `json:"failures,omitempty"`
}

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

type PeerIssue struct {
	Repo      string `json:"repo"`
	Number    int    `json:"number"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	UpdatedAt string `json:"updatedAt"`
}

type RecentBranch struct {
	Repo          string `json:"repo"`
	Name          string `json:"name"`
	CommitOID     string `json:"commitOid"`
	CommittedDate string `json:"committedDate"`
	Author        string `json:"author,omitempty"`
}

type RateLimitInfo struct {
	Cost      int    `json:"cost"`
	Remaining int    `json:"remaining"`
	ResetAt   string `json:"resetAt,omitempty"`
}

type RepoPeerSnapshot struct {
	Repo           string         `json:"repo"`
	DefaultBranch  string         `json:"defaultBranch,omitempty"`
	DefaultHeadOID string         `json:"defaultHeadOid,omitempty"`
	OpenPRs        []PeerPR       `json:"openPrs,omitempty"`
	ClaimedIssues  []PeerIssue    `json:"claimedIssues,omitempty"`
	RecentBranches []RecentBranch `json:"recentBranches,omitempty"`
	Error          string         `json:"error,omitempty"`
}

type RemotePeerBatch struct {
	Repos     []RepoPeerSnapshot `json:"repos"`
	RateLimit *RateLimitInfo     `json:"rateLimit,omitempty"`
}

type FreshnessStatus struct {
	DefaultBranch    string `json:"defaultBranch,omitempty"`
	LocalHeadOID     string `json:"localHeadOid,omitempty"`
	OriginHeadOID    string `json:"originHeadOid,omitempty"`
	RemoteDefaultOID string `json:"remoteDefaultOid,omitempty"`
	Ahead            int    `json:"ahead"`
	Behind           int    `json:"behind"`
	StaleOriginRef   bool   `json:"staleOriginRef,omitempty"`
}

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
