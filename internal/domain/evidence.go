package domain

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain/markdown"
)

const (
	RuleEvidenceMisplaced = "evidence-misplaced"

	repositoryPlaceholder = "{repository}"
	maxShownMatches       = 3
)

type WrongPlace struct {
	Rule     string   `json:"rule"`
	Patterns []string `json:"patterns,omitempty"`
}

type EvidenceContract struct {
	PullRequestGuidance string       `json:"pullRequestGuidance,omitempty"`
	IssueGuidance       string       `json:"issueGuidance,omitempty"`
	ExampleGuidance     string       `json:"exampleGuidance,omitempty"`
	WrongPlaces         []WrongPlace `json:"wrongPlaces,omitempty"`
}

type EvidenceInput struct {
	CheckID    string
	Guidance   string
	Body       string
	Repository string
	Attached   []string
}

func ValidateEvidence(input EvidenceInput, contract EvidenceContract) ([]Diagnostic, error) {
	text := markdown.Parse(input.Body).Without(markdown.Comment, markdown.FencedCode, markdown.CodeSpanWithSpace).String()
	var diags []Diagnostic
	for _, place := range contract.WrongPlaces {
		found, err := findMisplaced(text, place.Patterns, input)
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			continue
		}
		diags = append(diags, Diagnostic{
			CheckID:     input.CheckID,
			Rule:        RuleEvidenceMisplaced,
			Severity:    SeverityError,
			Message:     fmt.Sprintf("Wrong place for evidence: %s. %s", listMatches(found), place.Rule),
			Remediation: strings.TrimSpace(input.Guidance + " " + contract.ExampleGuidance),
		})
	}
	return diags, nil
}

func findMisplaced(text string, patterns []string, input EvidenceInput) ([]string, error) {
	_, repository, known := NormalizeRepoSlug(input.Repository)
	var found []string
	for _, pattern := range patterns {
		if !known && strings.Contains(pattern, repositoryPlaceholder) {
			continue
		}
		expr, err := regexp.Compile("(?m)" + strings.ReplaceAll(pattern, repositoryPlaceholder, regexp.QuoteMeta(repository)))
		if err != nil {
			return nil, fmt.Errorf("invalid evidence pattern %q: %w", pattern, err)
		}
		for _, match := range expr.FindAllStringSubmatch(text, -1) {
			shown := strings.TrimRight(match[min(1, len(match)-1)], ".,;:")
			if !slices.Contains(input.Attached, shown) && !slices.Contains(found, shown) {
				found = append(found, shown)
			}
		}
	}
	return found, nil
}

func listMatches(found []string) string {
	shown := found[:min(len(found), maxShownMatches)]
	list := "`" + strings.Join(shown, "`, `") + "`"
	if rest := len(found) - len(shown); rest > 0 {
		list += fmt.Sprintf(" and %d more", rest)
	}
	return list
}
