package domain

import (
	"slices"
	"strings"
)

const (
	EffectReadOnly         = "read-only"
	EffectLabel            = "label"
	effectBranchPush       = "branch-push"
	effectPullRequestWrite = "pull-request-write"
)

func ChangeEffects() []string {
	return []string{effectBranchPush, effectPullRequestWrite}
}

// StagePolicy represents the parsed policy for a named automation stage.
type StagePolicy struct {
	Enabled *bool  `json:"enabled,omitempty"`
	Mode    string `json:"mode,omitempty"`
}

// IsDisabled reports whether the stage is explicitly disabled or set to mode "off".
func (s StagePolicy) IsDisabled() bool {
	if s.Enabled != nil && !*s.Enabled {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(s.Mode), "off")
}

// IsEnabled reports whether the stage is enabled.
func (s StagePolicy) IsEnabled() bool {
	if s.IsDisabled() {
		return false
	}
	if s.Enabled != nil {
		return *s.Enabled
	}
	return strings.TrimSpace(s.Mode) != ""
}

// CapabilityActivityPolicy represents an optional activity-level effect entry inside a capability.
type CapabilityActivityPolicy struct {
	Enabled *bool  `json:"enabled,omitempty"`
	Effect  string `json:"effect,omitempty"`
}

// CapabilityPolicy represents a named capability entry in automation.json.
type CapabilityPolicy struct {
	Enabled        *bool                               `json:"enabled,omitempty"`
	AllowedEffects []string                            `json:"allowedEffects,omitempty"`
	Activities     map[string]CapabilityActivityPolicy `json:"activities,omitempty"`
}

// IsEnabled reports whether the capability is explicitly enabled (fail-closed when omitted).
func (c CapabilityPolicy) IsEnabled() bool {
	return c.Enabled != nil && *c.Enabled
}

// HasEffect reports whether effect is permitted (case-insensitive). Omitted AllowedEffects limit nothing; an empty list permits nothing.
func (c CapabilityPolicy) HasEffect(effect string) bool {
	target := strings.TrimSpace(effect)
	if target == "" {
		return false
	}
	if c.AllowedEffects == nil {
		return true
	}
	for _, allowed := range c.AllowedEffects {
		if strings.EqualFold(strings.TrimSpace(allowed), target) {
			return true
		}
	}
	return false
}

func (c CapabilityPolicy) AllowsChanges() *bool {
	lacksEffect := func(effect string) bool { return !c.HasEffect(effect) }
	if slices.ContainsFunc(ChangeEffects(), lacksEffect) {
		return new(bool)
	}
	return c.Enabled
}

// WorkAdmissionPolicy represents workAdmission settings in automation.json.
type WorkAdmissionPolicy struct {
	Enabled    *bool    `json:"enabled,omitempty"`
	LowWater   *int     `json:"lowWater,omitempty"`
	HighWater  *int     `json:"highWater,omitempty"`
	BypassTags []string `json:"bypassTags,omitempty"`
}

func (w WorkAdmissionPolicy) IsEnabled() bool {
	return w.Enabled == nil || *w.Enabled
}

type DiscoveryPolicy struct {
	CrossRepoRead bool `json:"crossRepoRead"`
}

// WorkTrackingPolicy represents workTracking settings in automation.json.
type WorkTrackingPolicy struct {
	Provider    string `json:"provider,omitempty"`
	StatusField string `json:"statusField,omitempty"`
	Project     string `json:"project,omitempty"`
}

// AutomationRunChecksPolicy captures per-check toggles and exclusion patterns from automation.json.
type AutomationRunChecksPolicy struct {
	Markdown            *bool  `json:"markdown,omitempty"`
	MarkdownExtraGlobs  string `json:"markdownExtraGlobs,omitempty"`
	Typos               *bool  `json:"typos,omitempty"`
	TyposExclude        string `json:"typosExclude,omitempty"`
	Editorconfig        *bool  `json:"editorconfig,omitempty"`
	EditorconfigExclude string `json:"editorconfigExclude,omitempty"`
	Shellcheck          *bool  `json:"shellcheck,omitempty"`
	Shfmt               *bool  `json:"shfmt,omitempty"`
}

// AutomationChecksPolicy captures local repo-parity check metadata from automation.json.
type AutomationChecksPolicy struct {
	Languages           []string                   `json:"languages,omitempty"`
	PrePrCommand        string                     `json:"prePrCommand,omitempty"`
	AffectedTestCommand string                     `json:"affectedTestCommand,omitempty"`
	RunChecks           *AutomationRunChecksPolicy `json:"runChecks,omitempty"`
}

// AutomationConfig captures capability readiness and workflow policies parsed from automation.json.
type AutomationConfig struct {
	Present       bool                        `json:"present,omitempty"`
	Source        string                      `json:"source,omitempty"`
	Checks        *AutomationChecksPolicy     `json:"checks,omitempty"`
	WorkTracking  *WorkTrackingPolicy         `json:"workTracking,omitempty"`
	WorkAdmission *WorkAdmissionPolicy        `json:"workAdmission,omitempty"`
	Discovery     *DiscoveryPolicy            `json:"discovery,omitempty"`
	Stages        map[string]StagePolicy      `json:"stages,omitempty"`
	Capabilities  map[string]CapabilityPolicy `json:"capabilities,omitempty"`
}

// DispatchBinding maps a capability or alias in user config to a workflow dispatch target
// and input translation rules so zero org or workflow names are hardcoded.
type DispatchBinding struct {
	Provider      string            `json:"provider,omitempty"`
	Workflow      string            `json:"workflow"`
	Capability    string            `json:"capability,omitempty"`
	Stage         string            `json:"stage,omitempty"`
	DefaultInputs map[string]string `json:"defaultInputs,omitempty"`
	InputMap      map[string]string `json:"inputMap,omitempty"`
}
