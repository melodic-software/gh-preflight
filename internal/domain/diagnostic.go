package domain

import "sort"

// Exit codes used across all CLI subcommands.
const (
	ExitOK          = 0
	ExitFindings    = 1
	ExitConfigError = 2
	ExitUnverified  = 3
)

// SchemaVersionExternalProvider is the wire protocol version for external providers.
const SchemaVersionExternalProvider = "preflight.provider.v1"

// SchemaVersionOutput is the JSON output schema version for gh-preflight responses.
const SchemaVersionOutput = "gh-preflight.v1"

// Severity classifies a diagnostic finding.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
	SeverityInfo    Severity = "info"
)

// CheckStatus describes the execution outcome of a single check provider.
type CheckStatus string

const (
	StatusPassed     CheckStatus = "passed"
	StatusFailed     CheckStatus = "failed"
	StatusSkipped    CheckStatus = "skipped"
	StatusUnverified CheckStatus = "unverified"
)

// Profile selects the cost/depth tier of checks to run.
type Profile string

const (
	ProfileFast Profile = "fast"
	ProfileFull Profile = "full"
)

// ParseProfile validates and normalizes a profile flag value.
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

// CapabilityReasonUnavailable starts the reason of a check that did not run because its tool is absent.
const CapabilityReasonUnavailable = "capability-unavailable"

// RuleLatencyBudgetExceeded is emitted as an advisory warning when total check wall time exceeds budget.
const RuleLatencyBudgetExceeded = "latency-budget-exceeded"

// RuleUntrustedDisabledCheck is emitted when an untrusted repo-local .preflight.json
// attempts to disable a user-config or env-registered external provider.
const RuleUntrustedDisabledCheck = "untrusted-disabled-check"

// CapabilityUnavailableError signals during Run that a runtime dependency is absent.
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

// Diagnostic is an immutable normalized finding produced by any built-in or external check.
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

// CapabilityProbe reports whether a check provider can execute in the current environment.
type CapabilityProbe struct {
	Available   bool   `json:"available"`
	Reason      string `json:"reason,omitempty"`
	Remediation string `json:"remediation,omitempty"`
}

// ProviderDescriptor summarizes a registered check provider for `describe` and dispatching.
// Commands names the CLI subcommands the provider participates in (e.g. "describe", "check");
// Surfaces names the repository concern areas the provider inspects (e.g. "workflows", "code", "docs").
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

// CheckResult captures the outcome of running one CheckProvider.
type CheckResult struct {
	CheckID      string       `json:"checkId"`
	Status       CheckStatus  `json:"status"`
	Reason       string       `json:"reason,omitempty"`
	Remediation  string       `json:"remediation,omitempty"`
	MatchedFiles int          `json:"matchedFiles"`
	DurationMs   int64        `json:"durationMs"`
	Diagnostics  []Diagnostic `json:"diagnostics"`
}

// RunSummary aggregates all check results and diagnostics for a preflight check run.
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

// SortDiagnostics sorts diagnostics deterministically by severity, file, line, column, checkId, rule, message.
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

// HasBlockingDiagnostics reports whether any diagnostic has error severity.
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
