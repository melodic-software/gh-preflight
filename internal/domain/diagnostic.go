package domain

import "sort"

const (
	ExitOK          = 0
	ExitFindings    = 1
	ExitConfigError = 2
	ExitUnverified  = 3
)

const SchemaVersionExternalProvider = "preflight.provider.v1"

const SchemaVersionOutput = "gh-preflight.v1"

type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
	SeverityInfo    Severity = "info"
)

type CheckStatus string

const (
	StatusPassed     CheckStatus = "passed"
	StatusFailed     CheckStatus = "failed"
	StatusSkipped    CheckStatus = "skipped"
	StatusUnverified CheckStatus = "unverified"
)

type Profile string

const (
	ProfileFast Profile = "fast"
	ProfileFull Profile = "full"
)

func ParseProfile(raw string) (Profile, bool) {
	switch Profile(raw) {
	case ProfileFast:
		return ProfileFast, true
	case ProfileFull:
		return ProfileFull, true
	default:
		return "", false
	}
}

const CapabilityReasonUnavailable = "capability-unavailable"

const RuleLatencyBudgetExceeded = "latency-budget-exceeded"

const RuleUntrustedDisabledCheck = "untrusted-disabled-check"

type CapabilityUnavailableError struct {
	Reason      string
	Remediation string
}

func (e *CapabilityUnavailableError) Error() string {
	return e.Reason
}

type UnverifiedError struct {
	Reason      string
	Remediation string
}

func (e *UnverifiedError) Error() string {
	return e.Reason
}

type Diagnostic struct {
	CheckID     string   `json:"checkId"`
	Rule        string   `json:"rule,omitempty"`
	Severity    Severity `json:"severity"`
	File        string   `json:"file,omitempty"`
	Line        int      `json:"line,omitempty"`
	Column      int      `json:"column,omitempty"`
	Message     string   `json:"message"`
	Remediation string   `json:"remediation,omitempty"`
}

type CapabilityProbe struct {
	Available   bool   `json:"available"`
	Reason      string `json:"reason,omitempty"`
	Remediation string `json:"remediation,omitempty"`
}

type ProviderDescriptor struct {
	ID         string    `json:"id"`
	Summary    string    `json:"summary"`
	Profiles   []Profile `json:"profiles"`
	Commands   []string  `json:"commands"`
	Surfaces   []string  `json:"surfaces,omitempty"`
	FileGlobs  []string  `json:"fileGlobs"`
	External   bool      `json:"external"`
	Trusted    bool      `json:"trusted"`
	Source     string    `json:"source,omitempty"`
	TrustError string    `json:"trustError,omitempty"`
}

type CheckResult struct {
	CheckID      string       `json:"checkId"`
	Status       CheckStatus  `json:"status"`
	Reason       string       `json:"reason,omitempty"`
	Remediation  string       `json:"remediation,omitempty"`
	MatchedFiles int          `json:"matchedFiles"`
	DurationMs   int64        `json:"durationMs"`
	Diagnostics  []Diagnostic `json:"diagnostics"`
}

type RunSummary struct {
	SchemaVersion  string        `json:"schemaVersion"`
	OK             bool          `json:"ok"`
	RepoRoot       string        `json:"repoRoot"`
	Profile        Profile       `json:"profile"`
	ChangedOnly    bool          `json:"changedOnly"`
	BaseRef        string        `json:"baseRef,omitempty"`
	FileCount      int           `json:"fileCount"`
	DurationMs     int64         `json:"durationMs"`
	BudgetMs       int64         `json:"budgetMs,omitempty"`
	BudgetExceeded bool          `json:"budgetExceeded,omitempty"`
	Results        []CheckResult `json:"results"`
	Diagnostics    []Diagnostic  `json:"diagnostics"`
}

func SortDiagnostics(diags []Diagnostic) {
	sort.SliceStable(diags, func(i, j int) bool {
		if severityRank(diags[i].Severity) != severityRank(diags[j].Severity) {
			return severityRank(diags[i].Severity) < severityRank(diags[j].Severity)
		}
		if diags[i].File != diags[j].File {
			return diags[i].File < diags[j].File
		}
		if diags[i].Line != diags[j].Line {
			return diags[i].Line < diags[j].Line
		}
		if diags[i].Column != diags[j].Column {
			return diags[i].Column < diags[j].Column
		}
		if diags[i].CheckID != diags[j].CheckID {
			return diags[i].CheckID < diags[j].CheckID
		}
		if diags[i].Rule != diags[j].Rule {
			return diags[i].Rule < diags[j].Rule
		}
		return diags[i].Message < diags[j].Message
	})
}

func HasBlockingDiagnostics(diags []Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == SeverityError {
			return true
		}
	}
	return false
}

func UnverifiedResults(results []CheckResult) []CheckResult {
	var unverified []CheckResult
	for _, r := range results {
		if r.Status == StatusUnverified {
			unverified = append(unverified, r)
		}
	}
	return unverified
}

func CheckExitCode(diags []Diagnostic, results []CheckResult) int {
	switch {
	case HasBlockingDiagnostics(diags):
		return ExitFindings
	case len(UnverifiedResults(results)) > 0:
		return ExitUnverified
	default:
		return ExitOK
	}
}

func severityRank(s Severity) int {
	switch s {
	case SeverityError:
		return 0
	case SeverityWarning:
		return 1
	case SeverityInfo:
		return 2
	default:
		return 3
	}
}
