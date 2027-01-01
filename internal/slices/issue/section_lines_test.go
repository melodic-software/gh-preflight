package issue_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/issue"
)

const contractWithLines = `{
  "schemaVersion": 2,
  "sections": {
    "goal": { "heading": "Goal", "requiredFrom": "filing" },
    "origin": { "heading": "Origin", "requiredFrom": "never", "lines": [
      { "label": "Commit", "description": "Full hash.", "missing": "Unknown" },
      { "label": "Place", "description": "Where it runs." }
    ] },
    "cause": { "heading": "Cause", "requiredFrom": "never", "missing": "Not known yet" },
    "decisions": { "heading": "Decisions", "requiredFrom": "never", "folded": true }
  },
  "types": { "task": { "sections": ["goal", "origin", "cause", "decisions"] } }
}`

func mustLoad(t *testing.T, raw string) domain.IssueBodyContract {
	t.Helper()
	contract, err := loadContract(t, []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return contract
}

func TestUntouchedTemplateNamesEachSectionAndLineOnce(t *testing.T) {
	const template = `## Goal

<!-- Required when filing. -->

## Origin

<!-- Optional: delete this section if not used. -->

**Commit:** <!-- Full hash. -->

**Place:** <!-- Where it runs. -->

## Cause

<!-- Optional: delete this section if not used. -->

<details>
<summary>Decisions</summary>

## Decisions

<!-- Optional: delete this section if not used. -->

</details>
`
	var got []string
	for _, diag := range mustValidate(t, mustLoad(t, contractWithLines), "task", template) {
		got = append(got, strings.TrimSuffix(diag.Message, ` for issue type "task".`)+" "+diag.Remediation)
	}
	slices.Sort(got)
	want := []string{
		`The "## Cause" section is empty Write the content, write "Not known yet", or delete the section.`,
		`The "## Decisions" section is empty Write the content or delete the section.`,
		`The "## Goal" section is empty Write the content.`,
		`The line "**Commit:**" in the "## Origin" section is empty. Write the content, write "Unknown", or delete the line.`,
		`The line "**Place:**" in the "## Origin" section is empty. Write the content or delete the line.`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestStatesAndRefusedWordsInAnIssue(t *testing.T) {
	withLines := mustLoad(t, contractWithLines)
	withoutLines := mustLoad(t, `{
	  "sections": { "goal": { "heading": "Goal", "requiredFrom": "filing" }, "cause": { "heading": "Cause", "requiredFrom": "never" } },
	  "types": { "task": { "sections": ["goal", "cause"] } }
	}`)
	withoutWords := withLines
	withLines.RefusedWords = domain.RefusedWords{"N/A", "TBD"}
	withoutLines.RefusedWords = withLines.RefusedWords
	for name, tc := range map[string]struct {
		contract domain.IssueBodyContract
		body     string
		want     []string
	}{
		"words of missing":                      {withLines, "## Goal\n\nShip.\n\n## Origin\n\n**Commit:** Unknown\n\n## Cause\n\nNot known yet\n", nil},
		"refused word in a line":                {withLines, "## Goal\n\nShip.\n\n## Origin\n\n**Commit:** N/A\n", []string{issue.RuleLineEmpty}},
		"refused word in a plain section":       {withLines, "## Goal\n\nTBD\n", []string{issue.RuleSectionEmpty}},
		"refused word, contract without states": {withoutLines, "## Goal\n\nTBD\n", []string{issue.RuleSectionEmpty}},
		"no refused words":                      {withoutWords, "## Goal\n\nN/A\n\n## Origin\n\n**Commit:** N/A\n", nil},
		"skipped form field":                    {withoutLines, "## Goal\n\nShip.\n\n## Cause\n\n_No response_\n", nil},
		"optional section without text":         {withoutLines, "## Goal\n\nShip.\n\n## Cause\n", []string{issue.RuleSectionEmpty}},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, diag := range mustValidate(t, tc.contract, "task", tc.body) {
				got = append(got, diag.Rule)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("rules = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestInvalidLinesAreRefused(t *testing.T) {
	for name, tc := range map[string]struct{ section, want string }{
		"no label":          {`"lines": [{ "description": "Full hash." }]`, "has no label"},
		"repeated label":    {`"lines": [{ "label": "Commit" }, { "label": "commit" }]`, "is repeated"},
		"label as Markdown": {`"lines": [{ "label": "**Commit:**" }]`, "must be plain text"},
		"outer spaces":      {`"lines": [{ "label": " Commit" }]`, "must be plain text"},
		"lines and missing": {`"lines": [{ "label": "Commit" }], "missing": "Unknown"`, `both "lines" and "missing"`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadContract(t, []byte(`{
			  "sections": { "one": { "heading": "One", "requiredFrom": "never", `+tc.section+` } },
			  "types": { "kind": { "sections": ["one"] } }
			}`))
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), `section "one"`) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}
