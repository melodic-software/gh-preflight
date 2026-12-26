package domain

// IssueTitlePolicy controls optional title validation rules in an issue-body contract.
type IssueTitlePolicy struct {
	ForbidConventionalPrefix *bool    `json:"forbidConventionalPrefix,omitempty"`
	RequireVerbFirst         bool     `json:"requireVerbFirst,omitempty"`
	ForbiddenPrefixes        []string `json:"forbiddenPrefixes,omitempty"`
	Pattern                  string   `json:"pattern,omitempty"`
}

// IssueFieldSpec describes a single markdown section field in an issue-body contract.
type IssueFieldSpec struct {
	ID          string   `json:"id"`
	Heading     string   `json:"heading"`
	Kind        string   `json:"kind"`
	Required    bool     `json:"required"`
	Description string   `json:"description,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Options     []string `json:"options,omitempty"`
}

// IssueTypeSpec describes one issue type in an issue-body contract.
type IssueTypeSpec struct {
	Form        string           `json:"form,omitempty"`
	Name        string           `json:"name,omitempty"`
	Description string           `json:"description,omitempty"`
	NativeType  string           `json:"nativeType,omitempty"`
	Labels      []string         `json:"labels,omitempty"`
	Fields      []IssueFieldSpec `json:"fields,omitempty"`
}

// IssueBodyContract is the pure domain representation of an issue-body-contract JSON file.
type IssueBodyContract struct {
	SchemaVersion int                      `json:"schemaVersion"`
	HeadingLevels []int                    `json:"headingLevels,omitempty"`
	EmptyAnswer   string                   `json:"emptyAnswer,omitempty"`
	TitlePolicy   *IssueTitlePolicy        `json:"titlePolicy,omitempty"`
	Types         map[string]IssueTypeSpec `json:"types"`
}

// OrgIssueFieldOption represents one selectable option of an org-level single-select issue field.
type OrgIssueFieldOption struct {
	ID   int64  `json:"id,omitempty"`
	Name string `json:"name"`
}

// OrgIssueField represents an org-level issue field definition (from REST API or contract JSON).
type OrgIssueField struct {
	ID       int64                 `json:"id,omitempty"`
	Name     string                `json:"name"`
	DataType string                `json:"dataType,omitempty"`
	Options  []OrgIssueFieldOption `json:"options,omitempty"`
}

// IssueFieldValue represents a resolved org issue field assignment.
type IssueFieldValue struct {
	FieldID   int64  `json:"fieldId,omitempty"`
	FieldName string `json:"fieldName"`
	OptionID  int64  `json:"optionId,omitempty"`
	Value     string `json:"value"`
}

// IssueArtifactSpec represents a native GitHub Issue Artifact to attach to an issue.
type IssueArtifactSpec struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// CreateIssueRequest carries validated parameters for creating a GitHub issue.
type CreateIssueRequest struct {
	Repo       string
	Title      string
	Body       string
	NativeType string
	Labels     []string
}

// CreatedIssue holds the identity of a created or fetched GitHub issue.
type CreatedIssue struct {
	ID     int64  `json:"id,omitempty"`
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// IssueValidateReport is the output model for `gh preflight issue validate`.
type IssueValidateReport struct {
	SchemaVersion string       `json:"schemaVersion"`
	OK            bool         `json:"ok"`
	Type          string       `json:"type"`
	ContractPath  string       `json:"contractPath,omitempty"`
	Diagnostics   []Diagnostic `json:"diagnostics"`
}

// IssueCreateReport is the output model for `gh preflight issue create`.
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
	Fields        []IssueFieldValue   `json:"fields,omitempty"`
	Artifacts     []IssueArtifactSpec `json:"artifacts,omitempty"`
	Diagnostics   []Diagnostic        `json:"diagnostics"`
}

// IssueTreeItem represents one declarative work item in a YAML/JSON plan file.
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

// IssueTreePlan represents a declarative work-item tree plan file.
type IssueTreePlan struct {
	Items []IssueTreeItem `json:"items" yaml:"items"`
}

// IssueTreeNodeResult maps one plan item ID to its created (or planned) issue identity.
type IssueTreeNodeResult struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// IssueTreeReport is the output model for `gh preflight issue tree`.
type IssueTreeReport struct {
	SchemaVersion string                         `json:"schemaVersion"`
	OK            bool                           `json:"ok"`
	DryRun        bool                           `json:"dryRun"`
	Repo          string                         `json:"repo,omitempty"`
	Order         []string                       `json:"order,omitempty"`
	Items         map[string]IssueTreeNodeResult `json:"items"`
	Diagnostics   []Diagnostic                   `json:"diagnostics"`
}
