package configloader

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

type prContractPolicyFile struct {
	SchemaVersion int                   `json:"schemaVersion,omitempty"`
	Title         *prPolicyTitleSection `json:"title,omitempty"`
	Body          *prPolicyBodySection  `json:"body,omitempty"`
	Evidence      *evidencePolicy       `json:"evidence,omitempty"`
	RefusedWords  []string              `json:"refusedWords,omitempty"`
}

type evidencePolicy struct {
	Guidance        string                       `json:"guidance,omitempty"`
	ExampleGuidance string                       `json:"exampleGuidance,omitempty"`
	Places          map[string]map[string]string `json:"places,omitempty"`
	WrongPlaces     []domain.WrongPlace          `json:"wrongPlaces,omitempty"`
}

type prPolicyTitleSection struct {
	AllowedTypes  []string `json:"allowedTypes,omitempty"`
	RequireScope  *bool    `json:"requireScope,omitempty"`
	AcceptsRevert *bool    `json:"acceptsRevert,omitempty"`
}

type prPolicyNegatedClosers struct {
	TriggerWords       []string `json:"triggerWords,omitempty"`
	TriggerSuffixes    []string `json:"triggerSuffixes,omitempty"`
	AffirmativePhrases []string `json:"affirmativePhrases,omitempty"`
	WordWindow         *int     `json:"wordWindow,omitempty"`
}

type prPolicyBodySection struct {
	BriefingMaxLines        *int                            `json:"briefingMaxLines,omitempty"`
	RequiredSections        []string                        `json:"requiredSections,omitempty"`
	SectionGuidance         map[string]string               `json:"sectionGuidance,omitempty"`
	SectionAliases          map[string][]string             `json:"sectionAliases,omitempty"`
	OptionalSections        []string                        `json:"optionalSections,omitempty"`
	OptionalSectionGuidance map[string]string               `json:"optionalSectionGuidance,omitempty"`
	SectionLines            map[string][]domain.SectionLine `json:"sectionLines,omitempty"`
	ClosingKeywords         []string                        `json:"closingKeywords,omitempty"`
	NonClosingMarkers       []string                        `json:"nonClosingMarkers,omitempty"`
	NoIssueMarkers          []string                        `json:"noIssueMarkers,omitempty"`
	NegatedClosers          *prPolicyNegatedClosers         `json:"negatedClosers,omitempty"`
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

func applyPRContractPolicy(contract *domain.PullRequestContract, policy prContractPolicyFile, source string) error {
	if policy.Title != nil {
		applyTitlePolicy(&contract.Title, policy.Title, source)
	}
	contract.Body.RefusedWords = cleanStringSlice(policy.RefusedWords)

	if policy.Body == nil {
		return nil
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
	if policy.Body.NonClosingMarkers != nil {
		contract.Body.NonClosingMarkers = cleanStringSlice(policy.Body.NonClosingMarkers)
	}
	if policy.Body.NoIssueMarkers != nil {
		contract.Body.NoIssueMarkers = cleanStringSlice(policy.Body.NoIssueMarkers)
	}
	applyNegatedClosers(&contract.Body.NegatedClosers, policy.Body.NegatedClosers)

	aliases, err := resolveSectionAliases(policy.Body.SectionAliases, contract.Body)
	if err != nil {
		return fmt.Errorf("PR contract policy %s: %w", source, err)
	}
	contract.Body.SectionAliases = aliases

	lines, err := resolveSectionLines(policy.Body.SectionLines, contract.Body)
	if err != nil {
		return fmt.Errorf("PR contract policy %s: %w", source, err)
	}
	contract.Body.SectionLines = lines
	return nil
}

func resolveSectionLines(raw map[string][]domain.SectionLine, body domain.BodyContract) (map[string][]domain.SectionLine, error) {
	for _, section := range slices.Sorted(maps.Keys(raw)) {
		if !domain.ContainsHeading(body.RequiredSections, section) && !domain.ContainsHeading(body.OptionalSections, section) {
			return nil, fmt.Errorf("sectionLines key %q is not a declared section", section)
		}
		if err := domain.CheckLabels(raw[section], false); err != nil {
			return nil, fmt.Errorf("sectionLines[%q]: %w", section, err)
		}
	}
	return raw, nil
}

const (
	pullRequestEvidence = "pullRequest"
	issueEvidence       = "issue"
)

func applyEvidencePolicy(cfg *domain.PreflightConfig, policy *evidencePolicy) {
	if policy == nil {
		return
	}
	cfg.Evidence = domain.EvidenceContract{
		PullRequestGuidance: policy.guidanceFor(pullRequestEvidence),
		IssueGuidance:       policy.guidanceFor(issueEvidence),
		ExampleGuidance:     policy.ExampleGuidance,
		WrongPlaces:         policy.WrongPlaces,
	}
	section := policy.Places[pullRequestEvidence]["section"]
	guidance := cfg.Contract.Body.SectionGuidance
	if guidance == nil {
		guidance = make(map[string]string, 1)
		cfg.Contract.Body.SectionGuidance = guidance
	}
	guidance[section] = strings.TrimSpace(guidance[section] + " " + cfg.Evidence.PullRequestGuidance)
}

func (p *evidencePolicy) guidanceFor(kind string) string {
	place := p.Places[kind]
	replacements := make([]string, 0, 2*len(place))
	for _, name := range slices.Sorted(maps.Keys(place)) {
		replacements = append(replacements, "{"+name+"}", place[name])
	}
	return strings.NewReplacer(replacements...).Replace(p.Guidance)
}

func resolveSectionAliases(raw map[string][]string, body domain.BodyContract) (map[string][]string, error) {
	claimed := append(append([]string(nil), body.RequiredSections...), body.OptionalSections...)
	out := make(map[string][]string, len(raw))
	for _, key := range slices.Sorted(maps.Keys(raw)) {
		canonical := strings.TrimSpace(key)
		index := slices.IndexFunc(body.RequiredSections, func(section string) bool {
			return strings.EqualFold(section, canonical)
		})
		if index == -1 {
			return nil, fmt.Errorf("sectionAliases key %q is not a required section", key)
		}
		canonical = body.RequiredSections[index]
		for _, value := range raw[key] {
			alias := strings.TrimSpace(value)
			if alias == "" {
				return nil, fmt.Errorf("sectionAliases[%q] contains a blank alias", key)
			}
			if domain.ContainsHeading(claimed, alias) {
				return nil, fmt.Errorf("sectionAliases[%q] alias %q is already declared as a section or alias", key, alias)
			}
			claimed = append(claimed, alias)
			out[canonical] = append(out[canonical], alias)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func applyTitlePolicy(title *domain.TitleContract, policy *prPolicyTitleSection, source string) {
	if types := cleanStringSlice(policy.AllowedTypes); len(types) > 0 {
		title.AllowedTypes = types
		title.CustomPattern = ""
		title.AcceptsRevert = true
		title.Source = source
	}
	if policy.RequireScope != nil {
		title.RequireScope = *policy.RequireScope
	}
	if policy.AcceptsRevert != nil {
		title.AcceptsRevert = *policy.AcceptsRevert
	}
}

func applyNegatedClosers(dst *domain.NegatedCloserContract, src *prPolicyNegatedClosers) {
	if src == nil {
		return
	}
	if src.TriggerWords != nil {
		dst.TriggerWords = cleanStringSlice(src.TriggerWords)
	}
	if src.TriggerSuffixes != nil {
		dst.TriggerSuffixes = cleanStringSlice(src.TriggerSuffixes)
	}
	if src.AffirmativePhrases != nil {
		dst.AffirmativePhrases = cleanStringSlice(src.AffirmativePhrases)
	}
	if src.WordWindow != nil && *src.WordWindow > 0 {
		dst.WordWindow = *src.WordWindow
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
