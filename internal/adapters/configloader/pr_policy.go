package configloader

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

type prContractPolicyFile struct {
	SchemaVersion int                    `json:"schemaVersion,omitempty"`
	Title         *prPolicyTitleSection  `json:"title,omitempty"`
	Body          *prPolicyBodySection   `json:"body,omitempty"`
}

type prPolicyTitleSection struct {
	AllowedTypes []string `json:"allowedTypes,omitempty"`
	RequireScope *bool    `json:"requireScope,omitempty"`
}

type prPolicyNegatedClosers struct {
	TriggerWords       []string `json:"triggerWords,omitempty"`
	TriggerSuffixes    []string `json:"triggerSuffixes,omitempty"`
	AffirmativePhrases []string `json:"affirmativePhrases,omitempty"`
	WordWindow         *int     `json:"wordWindow,omitempty"`
}

type prPolicyBodySection struct {
	BriefingMaxLines        *int                    `json:"briefingMaxLines,omitempty"`
	RequiredSections        []string                `json:"requiredSections,omitempty"`
	SectionGuidance         map[string]string       `json:"sectionGuidance,omitempty"`
	OptionalSections        []string                `json:"optionalSections,omitempty"`
	OptionalSectionGuidance map[string]string       `json:"optionalSectionGuidance,omitempty"`
	ClosingKeywords         []string                `json:"closingKeywords,omitempty"`
	NonClosingMarkers       []string                `json:"nonClosingMarkers,omitempty"`
	NoIssueMarkers          []string                `json:"noIssueMarkers,omitempty"`
	NegatedClosers          *prPolicyNegatedClosers `json:"negatedClosers,omitempty"`
}

func loadPRContractPolicy(policyPath string) (prContractPolicyFile, error) {
	raw, err := os.ReadFile(policyPath)
	if err != nil {
		return prContractPolicyFile{}, fmt.Errorf("read PR contract policy %s: %w", policyPath, err)
	}
	var policy prContractPolicyFile
	if err := json.Unmarshal(raw, &policy); err != nil {
		return prContractPolicyFile{}, fmt.Errorf("parse PR contract policy %s: %w", policyPath, err)
	}
	return policy, nil
}

func applyPRContractPolicy(contract *domain.PullRequestContract, policy prContractPolicyFile, source string) {
	if policy.Title != nil {
		if types := cleanStringSlice(policy.Title.AllowedTypes); len(types) > 0 {
			contract.Title.AllowedTypes = types
			contract.Title.CustomPattern = ""
			contract.Title.AcceptsRevert = true
			contract.Title.Source = source
		}
		if policy.Title.RequireScope != nil {
			contract.Title.RequireScope = *policy.Title.RequireScope
		}
	}

	if policy.Body == nil {
		return
	}

	if policy.Body.RequiredSections != nil {
		sections := cleanStringSlice(policy.Body.RequiredSections)
		contract.Body.RequiredSections = sections
		if len(sections) > 0 {
			contract.Body.TemplateSource = source
		}
	}
	if len(policy.Body.SectionGuidance) > 0 {
		contract.Body.SectionGuidance = cleanStringMap(policy.Body.SectionGuidance)
	}
	if policy.Body.OptionalSections != nil {
		contract.Body.OptionalSections = cleanStringSlice(policy.Body.OptionalSections)
	}
	if len(policy.Body.OptionalSectionGuidance) > 0 {
		contract.Body.OptionalSectionGuidance = cleanStringMap(policy.Body.OptionalSectionGuidance)
	}
	if policy.Body.BriefingMaxLines != nil && *policy.Body.BriefingMaxLines > 0 {
		contract.Body.BriefingMaxLines = *policy.Body.BriefingMaxLines
	}
	if kw := cleanStringSlice(policy.Body.ClosingKeywords); len(kw) > 0 {
		contract.Body.ClosingKeywords = kw
	}
	if nc := cleanStringSlice(policy.Body.NonClosingMarkers); len(nc) > 0 {
		contract.Body.NonClosingMarkers = nc
	}
	if ni := cleanStringSlice(policy.Body.NoIssueMarkers); len(ni) > 0 {
		contract.Body.NoIssueMarkers = ni
	}
	if nc := policy.Body.NegatedClosers; nc != nil {
		if tw := cleanStringSlice(nc.TriggerWords); len(tw) > 0 {
			contract.Body.NegatedClosers.TriggerWords = tw
		}
		if ts := cleanStringSlice(nc.TriggerSuffixes); len(ts) > 0 {
			contract.Body.NegatedClosers.TriggerSuffixes = ts
		}
		if ap := cleanStringSlice(nc.AffirmativePhrases); len(ap) > 0 {
			contract.Body.NegatedClosers.AffirmativePhrases = ap
		}
		if nc.WordWindow != nil && *nc.WordWindow > 0 {
			contract.Body.NegatedClosers.WordWindow = *nc.WordWindow
		}
	}
}

func cleanStringMap(items map[string]string) map[string]string {
	out := make(map[string]string, len(items))
	for k, v := range items {
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if key != "" && val != "" {
			out[key] = val
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
