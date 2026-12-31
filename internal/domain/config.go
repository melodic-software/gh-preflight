package domain

type LinkMode string

const (
	LinkModeEnforce  LinkMode = "enforce"
	LinkModeAdvisory LinkMode = "advisory"
	LinkModeOff      LinkMode = "off"
)

type TitleMode string

const (
	TitleModeEnforce TitleMode = "enforce"
	TitleModeOff     TitleMode = "off"
)

type DraftPolicy string

const (
	DraftPolicyAllow  DraftPolicy = "allow"
	DraftPolicyRefuse DraftPolicy = "refuse"
)

type ExternalProviderSource string

const (
	ExternalSourceUser ExternalProviderSource = "user-config"
	ExternalSourceEnv  ExternalProviderSource = "env"
	ExternalSourceRepo ExternalProviderSource = "repo-config"
)

const (
	DefaultNegatedWordWindow = 5
	DefaultProviderTimeoutS  = 30
	DefaultHoldLabel         = "needs-human"
	DefaultDoNotMergeLabel   = "do-not-merge"
)

type TitleContract struct {
	Mode          TitleMode `json:"mode"`
	AllowedTypes  []string  `json:"allowedTypes"`
	RequireScope  bool      `json:"requireScope"`
	CustomPattern string    `json:"customPattern,omitempty"`
	AcceptsRevert bool      `json:"acceptsRevert"`
	Source        string    `json:"source"`
}

type NegatedCloserContract struct {
	TriggerWords       []string `json:"triggerWords"`
	TriggerSuffixes    []string `json:"triggerSuffixes"`
	AffirmativePhrases []string `json:"affirmativePhrases"`
	WordWindow         int      `json:"wordWindow"`
}

type BodyContract struct {
	RequiredSections        []string              `json:"requiredSections"`
	SectionGuidance         map[string]string     `json:"sectionGuidance,omitempty"`
	SectionAliases          map[string][]string   `json:"sectionAliases,omitempty"`
	OptionalSections        []string              `json:"optionalSections,omitempty"`
	OptionalSectionGuidance map[string]string     `json:"optionalSectionGuidance,omitempty"`
	BriefingMaxLines        int                   `json:"briefingMaxLines,omitempty"`
	ClosingKeywords         []string              `json:"closingKeywords"`
	NonClosingMarkers       []string              `json:"nonClosingMarkers"`
	NoIssueMarkers          []string              `json:"noIssueMarkers"`
	NegatedClosers          NegatedCloserContract `json:"negatedClosers"`
	IssueRefPattern         string                `json:"issueRefPattern,omitempty"`
	LinkageMode             LinkMode              `json:"linkageMode"`
	TemplateSource          string                `json:"templateSource"`
}

type LifecycleContract struct {
	Draft            DraftPolicy `json:"draft"`
	HoldLabel        string      `json:"holdLabel"`
	EnforceHoldLabel bool        `json:"enforceHoldLabel"`
	DoNotMergeLabel  string      `json:"doNotMergeLabel"`
	AllowForks       bool        `json:"allowForks"`
	ExemptAuthors    []string    `json:"exemptAuthors,omitempty"`
}

type PullRequestContract struct {
	Title     TitleContract     `json:"title"`
	Body      BodyContract      `json:"body"`
	Lifecycle LifecycleContract `json:"lifecycle"`
}

type ExternalProviderSpec struct {
	ID             string                 `json:"id"`
	Summary        string                 `json:"summary,omitempty"`
	Commands       []string               `json:"commands,omitempty"`
	Surfaces       []string               `json:"surfaces,omitempty"`
	Profile        Profile                `json:"profile,omitempty"`
	Profiles       []Profile              `json:"profiles,omitempty"`
	MatchGlobs     []string               `json:"matchGlobs"`
	Command        []string               `json:"command"`
	DescribeArgs   []string               `json:"describeArgs,omitempty"`
	CheckArgs      []string               `json:"checkArgs,omitempty"`
	TimeoutSeconds int                    `json:"timeoutSeconds,omitempty"`
	Source         ExternalProviderSource `json:"source,omitempty"`
	ProviderDir    string                 `json:"providerDir,omitempty"`
	ManifestPath   string                 `json:"manifestPath,omitempty"`
	ConfiguredDir  string                 `json:"-"`
}

func (s ExternalProviderSpec) EffectiveProfiles() []Profile {
	if len(s.Profiles) > 0 {
		out := make([]Profile, len(s.Profiles))
		copy(out, s.Profiles)
		return out
	}
	if s.Profile == ProfileFull {
		return []Profile{ProfileFull}
	}
	return []Profile{ProfileFast, ProfileFull}
}

func (s ExternalProviderSpec) EffectiveTimeoutSeconds() int {
	if s.TimeoutSeconds > 0 {
		return s.TimeoutSeconds
	}
	return DefaultProviderTimeoutS
}

const (
	MarkdownlintCheckID    = "markdownlint"
	MarkdownlintConfigFile = ".markdownlint-cli2.jsonc"
)

type PreflightConfig struct {
	RepoRoot                string                     `json:"repoRoot"`
	ConfigSources           []string                   `json:"configSources,omitempty"`
	Contract                PullRequestContract        `json:"contract"`
	Evidence                EvidenceContract           `json:"evidence,omitzero"`
	Automation              AutomationConfig           `json:"automation,omitempty"`
	ExternalProviders       []ExternalProviderSpec     `json:"externalProviders,omitempty"`
	WorkspaceProbeProviders []WorkspaceProbeSpec       `json:"workspaceProbeProviders,omitempty"`
	RelatedRepos            map[string][]string        `json:"relatedRepos,omitempty"`
	PeerClaimLabel          string                     `json:"peerClaimLabel,omitempty"`
	TrustedRepos            []string                   `json:"trustedRepos,omitempty"`
	DefaultDisabled         []string                   `json:"defaultDisabled,omitempty"`
	PRContractPolicy        string                     `json:"prContractPolicy,omitempty"`
	CheckPolicies           map[string]string          `json:"checkPolicies,omitempty"`
	IssueBodyContract       string                     `json:"issueBodyContract,omitempty"`
	IssueFieldsContract     string                     `json:"issueFieldsContract,omitempty"`
	DispatchBindings        map[string]DispatchBinding `json:"dispatchBindings,omitempty"`
	WatchInterval           string                     `json:"watchInterval,omitempty"`
	RunningServiceRules     *RunningServiceRules       `json:"runningServiceRules,omitempty"`
}

type DescribeReport struct {
	SchemaVersion       string                     `json:"schemaVersion"`
	RepoRoot            string                     `json:"repoRoot"`
	ConfigSources       []string                   `json:"configSources,omitempty"`
	Contract            PullRequestContract        `json:"contract"`
	Automation          *AutomationConfig          `json:"automation,omitempty"`
	PRContractPolicy    string                     `json:"prContractPolicy,omitempty"`
	CheckPolicies       map[string]string          `json:"checkPolicies,omitempty"`
	IssueBodyContract   string                     `json:"issueBodyContract,omitempty"`
	IssueFieldsContract string                     `json:"issueFieldsContract,omitempty"`
	DispatchBindings    map[string]DispatchBinding `json:"dispatchBindings,omitempty"`
	WatchInterval       string                     `json:"watchInterval,omitempty"`
	Providers           []ProviderDescriptor       `json:"providers"`
}

type PullRequestCheckReport struct {
	SchemaVersion string        `json:"schemaVersion"`
	OK            bool          `json:"ok"`
	RepoRoot      string        `json:"repoRoot,omitempty"`
	Diagnostics   []Diagnostic  `json:"diagnostics"`
	Unverified    []CheckResult `json:"unverified,omitempty"`
}

type PullRequestScaffoldReport struct {
	SchemaVersion    string   `json:"schemaVersion"`
	RepoRoot         string   `json:"repoRoot,omitempty"`
	TemplateSource   string   `json:"templateSource"`
	RequiredSections []string `json:"requiredSections"`
	OptionalSections []string `json:"optionalSections,omitempty"`
	Body             string   `json:"body"`
}

func DefaultAllowedTitleTypes() []string {
	return []string{
		"build",
		"chore",
		"ci",
		"docs",
		"feat",
		"fix",
		"perf",
		"refactor",
		"revert",
		"security",
		"style",
		"test",
	}
}

func DefaultPullRequestContract() PullRequestContract {
	return PullRequestContract{
		Title: TitleContract{
			Mode:          TitleModeEnforce,
			AllowedTypes:  DefaultAllowedTitleTypes(),
			RequireScope:  false,
			AcceptsRevert: true,
			Source:        "default",
		},
		Body: BodyContract{
			RequiredSections:  []string{},
			OptionalSections:  []string{},
			ClosingKeywords:   []string{"Closes", "Fixes", "Resolves"},
			NonClosingMarkers: []string{"Refs", "Relates to"},
			NoIssueMarkers:    []string{"No linked issue", "No related issue"},
			NegatedClosers: NegatedCloserContract{
				TriggerWords:       []string{"not", "never", "no", "without", "deliberately", "intentionally"},
				TriggerSuffixes:    []string{"n't"},
				AffirmativePhrases: []string{"not only"},
				WordWindow:         DefaultNegatedWordWindow,
			},
			LinkageMode:    LinkModeEnforce,
			TemplateSource: "none",
		},
		Lifecycle: LifecycleContract{
			Draft:            DraftPolicyAllow,
			HoldLabel:        DefaultHoldLabel,
			EnforceHoldLabel: true,
			DoNotMergeLabel:  DefaultDoNotMergeLabel,
			AllowForks:       false,
		},
	}
}
