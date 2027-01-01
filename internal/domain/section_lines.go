package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain/markdown"
)

const (
	RuleSectionEmpty = "section-empty"
	RuleLineEmpty    = "line-empty"
)

type SectionLine struct {
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
	Missing     string `json:"missing,omitempty"`
}

type SectionRules struct {
	CheckID       string
	Heading       string
	MessageEnd    string
	Optional      bool
	Lines         []SectionLine
	IsPlaceholder func(text string) bool
}

func CheckLabels(lines []SectionLine, required bool) error {
	var seen []string
	for _, line := range lines {
		switch {
		case line.Label == "" && required:
			return errors.New("a line has no label")
		case line.Label == "":
			continue
		case strings.ContainsAny(line.Label, "*:\n") || strings.TrimSpace(line.Label) != line.Label:
			return fmt.Errorf(`label %q must be plain text without "*", ":" and outer spaces`, line.Label)
		case ContainsHeading(seen, line.Label):
			return fmt.Errorf("label %q is repeated", line.Label)
		}
		seen = append(seen, line.Label)
	}
	return nil
}

func IsPlaceholder(text string) bool {
	return slices.Contains([]string{"n/a", "n.a", "tbd"}, strings.ToLower(strings.Trim(text, "*_-. ")))
}

func ValidateSection(document *markdown.Document, visible markdown.View, section markdown.Section, rules SectionRules) []Diagnostic {
	labels, ownMissing, hasOwnText := rules.splitLines()
	if text := visible.SectionText(section); rules.isUnwritten(text, ownMissing) {
		return []Diagnostic{rules.emptySection(text, ownMissing)}
	}

	parts := document.SplitAtLabels(section, labels)
	var diags []Diagnostic
	ownText := visible.SectionText(parts[0])
	hasInstruction := document.Without().SectionText(parts[0]) != ""
	if hasOwnText && hasInstruction && rules.isUnwritten(ownText, ownMissing) {
		diags = append(diags, rules.emptySection(ownText, ownMissing))
	}
	for _, line := range rules.Lines {
		diags = append(diags, rules.validateLine(visible, parts[1:], line)...)
	}
	return diags
}

func (r SectionRules) splitLines() (labels, ownMissing []string, hasOwnText bool) {
	hasOwnText = len(r.Lines) == 0
	for _, line := range r.Lines {
		if line.Label != "" {
			labels = append(labels, line.Label)
			continue
		}
		hasOwnText = true
		ownMissing = append(ownMissing, line.missingWords()...)
	}
	return labels, ownMissing, hasOwnText
}

func (r SectionRules) validateLine(visible markdown.View, parts []markdown.Section, line SectionLine) []Diagnostic {
	missing := line.missingWords()
	for _, part := range parts {
		text := visible.SectionText(part)
		if strings.EqualFold(part.Title, line.Label) && r.isUnwritten(text, missing) {
			return []Diagnostic{r.emptyLine(line.Label, text, missing)}
		}
	}
	return nil
}

func (l SectionLine) missingWords() []string {
	if l.Missing == "" {
		return nil
	}
	return []string{l.Missing}
}

func (r SectionRules) isUnwritten(text string, missing []string) bool {
	return !ContainsHeading(missing, text) && (text == "" || r.IsPlaceholder(text))
}

func (r SectionRules) emptySection(text string, missing []string) Diagnostic {
	deletable := ""
	if r.Optional {
		deletable = "section"
	}
	return Diagnostic{
		CheckID:     r.CheckID,
		Rule:        RuleSectionEmpty,
		Severity:    SeverityError,
		Message:     fmt.Sprintf(`The "## %s" section %s%s.`, r.Heading, describeUnwritten(text), r.MessageEnd),
		Remediation: adviseWriting(missing, deletable),
	}
}

func (r SectionRules) emptyLine(label, text string, missing []string) Diagnostic {
	return Diagnostic{
		CheckID:     r.CheckID,
		Rule:        RuleLineEmpty,
		Severity:    SeverityError,
		Message:     fmt.Sprintf(`The line "%s" in the "## %s" section %s.`, formatLabel(label), r.Heading, describeUnwritten(text)),
		Remediation: adviseWriting(missing, "line"),
	}
}

func describeUnwritten(text string) string {
	if text == "" {
		return "is empty"
	}
	return fmt.Sprintf("holds only %q", text)
}

func adviseWriting(missing []string, deletable string) string {
	options := []string{"write the content"}
	for _, word := range missing {
		options = append(options, fmt.Sprintf("write %q", word))
	}
	if deletable != "" {
		options = append(options, "delete the "+deletable)
	}
	advice := joinAlternatives(options)
	return strings.ToUpper(advice[:1]) + advice[1:] + "."
}

func joinAlternatives(options []string) string {
	last := len(options) - 1
	switch last {
	case 0:
		return options[0]
	case 1:
		return options[0] + " or " + options[1]
	default:
		return strings.Join(options[:last], ", ") + ", or " + options[last]
	}
}

func formatLabel(label string) string {
	return "**" + label + ":**"
}
