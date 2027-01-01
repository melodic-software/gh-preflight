package domain

type IssueTitlePolicy struct {
	ForbidConventionalPrefix *bool    `json:"forbidConventionalPrefix,omitempty"`
	RequireVerbFirst         bool     `json:"requireVerbFirst,omitempty"`
	ForbiddenPrefixes        []string `json:"forbiddenPrefixes,omitempty"`
	Pattern                  string   `json:"pattern,omitempty"`
}

type IssueFieldSpec struct {
	ID          string   `json:"id"`
	Heading     string   `json:"heading"`
	Kind        string   `json:"kind"`
	Required    bool     `json:"required"`
	Description string   `json:"description,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Options     []string `json:"options,omitempty"`

	Lines []SectionLine `json:"-"`
}

const (
	RequiredFromFiling = "filing"
	RequiredFromReady  = "ready"
	RequiredFromNever  = "never"
)

type IssueSectionSpec struct {
	Heading      string        `json:"heading"`
	Kind         string        `json:"kind,omitempty"`
	RequiredFrom string        `json:"requiredFrom"`
	Description  string        `json:"description,omitempty"`
	Placeholder  string        `json:"placeholder,omitempty"`
	Options      []string      `json:"options,omitempty"`
	Lines        []SectionLine `json:"lines,omitempty"`
	Missing      string        `json:"missing,omitempty"`
}

type IssueTypeSpec struct {
	Form        string           `json:"form,omitempty"`
	Name        string           `json:"name,omitempty"`
	Description string           `json:"description,omitempty"`
	NativeType  string           `json:"nativeType,omitempty"`
	Labels      []string         `json:"labels,omitempty"`
	Fields      []IssueFieldSpec `json:"fields,omitempty"`
	Sections    []string         `json:"sections,omitempty"`
}

type IssueBodyContract struct {
	SchemaVersion int                         `json:"schemaVersion"`
	HeadingLevels []int                       `json:"headingLevels,omitempty"`
	EmptyAnswer   string                      `json:"emptyAnswer,omitempty"`
	TitlePolicy   *IssueTitlePolicy           `json:"titlePolicy,omitempty"`
	Sections      map[string]IssueSectionSpec `json:"sections,omitempty"`
	Types         map[string]IssueTypeSpec    `json:"types"`

	RefusedWords RefusedWords `json:"-"`
}

type OrgIssueFieldOption struct {
	ID   int64  `json:"id,omitempty"`
	Name string `json:"name"`
}

type OrgIssueField struct {
	ID       int64                 `json:"id,omitempty"`
	Name     string                `json:"name"`
	DataType string                `json:"dataType,omitempty"`
	Options  []OrgIssueFieldOption `json:"options,omitempty"`
}

type IssueFieldValue struct {
	FieldID   int64  `json:"fieldId,omitempty"`
	FieldName string `json:"fieldName"`
	OptionID  int64  `json:"optionId,omitempty"`
	Value     string `json:"value"`
}

type IssueArtifactSpec struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type CreateIssueRequest struct {
	Repo       string
	Title      string
	Body       string
	NativeType string
	Labels     []string
}

type CreatedIssue struct {
	ID     int64  `json:"id,omitempty"`
	Number int    `json:"number"`
	URL    string `json:"url"`
}

type IssueValidateReport struct {
	SchemaVersion string       `json:"schemaVersion"`
	OK            bool         `json:"ok"`
	Type          string       `json:"type"`
	ContractPath  string       `json:"contractPath,omitempty"`
	Diagnostics   []Diagnostic `json:"diagnostics"`
}

type IssueCreateReport struct {
	SchemaVersion string              `json:"schemaVersion"`
	OK            bool                `json:"ok"`
	DryRun        bool                `json:"dryRun"`
	Repo          string              `json:"repo,omitempty"`
	Type          string              `json:"type"`
	NativeType    string              `json:"nativeType,omitempty"`
	Title         string              `json:"title"`
	Number        int                 `json:"number,omitempty"`
	URL           string              `json:"url,omitempty"`
	Parent        int                 `json:"parent,omitempty"`
	BlockedBy     []int               `json:"blockedBy,omitempty"`
	RelatesTo     []IssueRef          `json:"relatesTo,omitempty"`
	Fields        []IssueFieldValue   `json:"fields,omitempty"`
	Artifacts     []IssueArtifactSpec `json:"artifacts,omitempty"`
	Diagnostics   []Diagnostic        `json:"diagnostics"`
}

type IssueTreeItem struct {
	ID        string            `json:"id" yaml:"id"`
	Type      string            `json:"type" yaml:"type"`
	Title     string            `json:"title" yaml:"title"`
	Body      string            `json:"body,omitempty" yaml:"body,omitempty"`
	Sections  map[string]string `json:"sections,omitempty" yaml:"sections,omitempty"`
	Parent    string            `json:"parent,omitempty" yaml:"parent,omitempty"`
	BlockedBy []string          `json:"blocked_by,omitempty" yaml:"blocked_by,omitempty"`
	Fields    map[string]string `json:"fields,omitempty" yaml:"fields,omitempty"`
	Artifacts map[string]string `json:"artifacts,omitempty" yaml:"artifacts,omitempty"`
	Labels    []string          `json:"labels,omitempty" yaml:"labels,omitempty"`
}

type IssueTreePlan struct {
	Items []IssueTreeItem `json:"items" yaml:"items"`
}

type IssueTreeNodeResult struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

type IssueTreeReport struct {
	SchemaVersion string                         `json:"schemaVersion"`
	OK            bool                           `json:"ok"`
	DryRun        bool                           `json:"dryRun"`
	Repo          string                         `json:"repo,omitempty"`
	Order         []string                       `json:"order,omitempty"`
	Items         map[string]IssueTreeNodeResult `json:"items"`
	Diagnostics   []Diagnostic                   `json:"diagnostics"`
}
