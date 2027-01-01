package domain_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func contractWithLines(lines ...domain.SectionLine) domain.BodyContract {
	contract := domain.DefaultPullRequestContract().Body
	contract.RequiredSections = []string{"Facts"}
	contract.SectionLines = map[string][]domain.SectionLine{"facts": lines}
	contract.NonClosingMarkers = nil
	contract.NoIssueMarkers = nil
	contract.RefusedWords = domain.RefusedWords{"N/A", "n.a.", "TBD"}
	return contract
}

func rulesOf(t *testing.T, body string, contract domain.BodyContract) []string {
	t.Helper()
	diags, err := domain.ValidatePRBody(body, contract)
	if err != nil {
		t.Fatal(err)
	}
	var rules []string
	for _, diag := range diags {
		rules = append(rules, diag.Rule)
	}
	return rules
}

func TestLabeledLineNeedsVisibleContent(t *testing.T) {
	contract := contractWithLines(domain.SectionLine{Label: "Commit", Missing: "Unknown"}, domain.SectionLine{Label: "Place"})
	empty := []string{domain.RuleLineEmpty}
	for name, tc := range map[string]struct {
		text string
		want []string
	}{
		"nothing":                        {"**Commit:**\n", empty},
		"only a comment":                 {"**Commit:** <!-- Full hash.\nOver two lines. -->\n", empty},
		"next label follows":             {"**Commit:**\n**Place:** here\n", empty},
		"next heading follows":           {"**Commit:**\n\n### Part\n\nText.\n", empty},
		"folded next heading follows":    {"**Commit:**\n\n<details>\n<summary>Part</summary>\n\n### Part\n\nText.\n\n</details>\n", empty},
		"only a fold without text":       {"**Commit:**\n\n<details>\n</details>\n", empty},
		"colon after the bold text":      {"**Commit**:\n\n**Place**: here\n", empty},
		"label in a list, in lower case": {"- **commit:**\n- **Place:** here\n", empty},
		"second occurrence is empty":     {"**Commit:** abc\n\n**Commit:**\n", empty},
		"both occurrences are empty":     {"**Commit:**\n\n**Commit:**\n", empty},
		"both empty":                     {"**Commit:**\n\n**Place:**\n", []string{domain.RuleLineEmpty, domain.RuleLineEmpty}},
		"text on the same line":          {"**Commit:** abc\n", nil},
		"code on the same line":          {"**Commit:** `abc`\n", nil},
		"text below":                     {"**Commit:**\nabc\n", nil},
		"list below":                     {"**Commit:**\n\n- abc\n", nil},
		"table below":                    {"**Commit:**\n\n| a |\n| - |\n| b |\n", nil},
		"image below":                    {"**Commit:**\n\n![](a.png)\n", nil},
		"code block below":               {"**Commit:**\n\n```sh\nls\n```\n", nil},
		"fold with text below":           {"**Commit:**\n\n<details>\n<summary>Log</summary>\n\nabc\n\n</details>\n", nil},
		"label only inside a code block": {"```text\n**Commit:**\n```\n", nil},
		"label only inside a comment":    {"Text.\n\n<!--\n**Commit:**\n-->\n", nil},
		"label deleted":                  {"**Place:** here\n", nil},
		"word of missing":                {"**Commit:** Unknown\n", nil},
		"refused word":                   {"**Commit:** n.a.\n", empty},
		"other bold text is no label":    {"**Commit:**\n**Hash:** abc\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := rulesOf(t, "## Facts\n\n"+tc.text, contract); !slices.Equal(got, tc.want) {
				t.Errorf("rules = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFindingSaysWhatToWrite(t *testing.T) {
	lines := []domain.SectionLine{{Label: "Commit", Missing: "Unknown"}, {Label: "Place"}}
	for name, tc := range map[string]struct {
		lines                 []domain.SectionLine
		optional              bool
		text, message, advice string
	}{
		"line with a word":    {lines, false, "**Commit:**", `The line "**Commit:**" in the "## Facts" section is empty.`, `Write the content, write "Unknown", or delete the line.`},
		"line without a word": {lines, false, "**Place:**", `The line "**Place:**" in the "## Facts" section is empty.`, "Write the content or delete the line."},
		"line with TBD":       {lines, false, "**Place:** TBD", `The line "**Place:**" in the "## Facts" section holds only "TBD".`, "Write the content or delete the line."},
		"required section":    {[]domain.SectionLine{{Missing: "None"}}, false, "N/A", `The "## Facts" section holds only "N/A".`, `Write the content or write "None".`},
		"optional section":    {[]domain.SectionLine{{Missing: "None"}}, true, "", `The "## Facts" section is empty.`, `Write the content, write "None", or delete the section.`},
	} {
		t.Run(name, func(t *testing.T) {
			contract := contractWithLines(tc.lines...)
			if tc.optional {
				contract.RequiredSections, contract.OptionalSections = nil, []string{"Facts"}
			}
			diags, err := domain.ValidatePRBody("## Facts\n\n"+tc.text+"\n", contract)
			if err != nil {
				t.Fatal(err)
			}
			if len(diags) != 1 || diags[0].Message != tc.message || diags[0].Remediation != tc.advice {
				t.Errorf("got %+v, want %q and %q", diags, tc.message, tc.advice)
			}
		})
	}
}

func TestRefusedWordIsNoContentOfASection(t *testing.T) {
	withLines := contractWithLines(domain.SectionLine{Missing: "Unknown"})
	withoutLines := withLines
	withoutLines.SectionLines = nil
	withoutWords := withLines
	withoutWords.RefusedWords = nil
	refusedIsMissingWord := contractWithLines(domain.SectionLine{Missing: "N/A"})
	empty := []string{domain.RuleSectionEmpty}
	for name, tc := range map[string]struct {
		contract domain.BodyContract
		text     string
		want     []string
	}{
		"N/A":                           {withLines, "N/A", empty},
		"n.a.":                          {withLines, "n.a.", empty},
		"emphasized TBD":                {withLines, "_TBD_", empty},
		"TBD as a list item":            {withLines, "- TBD", empty},
		"word of missing":               {withLines, "Unknown", nil},
		"part of a sentence":            {withLines, "TBD by the owner", nil},
		"N/A is the word of missing":    {refusedIsMissingWord, "N/A", nil},
		"N/A in a policy without lines": {withoutLines, "N/A", empty},
		"N/A without refused words":     {withoutWords, "N/A", nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := rulesOf(t, "## Facts\n\n"+tc.text+"\n", tc.contract); !slices.Equal(got, tc.want) {
				t.Errorf("rules = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFilledAliasCountsBesideARefusedWord(t *testing.T) {
	contract := contractWithLines(domain.SectionLine{Description: "What is true."})
	contract.SectionAliases = map[string][]string{"Facts": {"Findings"}}
	for name, tc := range map[string]struct {
		body string
		want []string
	}{
		"alias is filled":              {"## Facts\n\nN/A\n\n## Findings\n\nIt works.\n", nil},
		"alias holds a refused word":   {"## Facts\n\n## Findings\n\nN/A\n", []string{domain.RuleSectionEmpty}},
		"both hold only refused words": {"## Facts\n\nN/A\n\n## Findings\n\nTBD\n", []string{domain.RuleSectionEmpty}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := rulesOf(t, tc.body, contract); !slices.Equal(got, tc.want) {
				t.Errorf("rules = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestInstructionWithoutLabelNeedsContentBesideLabeledLines(t *testing.T) {
	own := domain.SectionLine{Description: "Proof."}
	labeled := domain.SectionLine{Label: "Not checked"}
	for name, tc := range map[string]struct {
		lines []domain.SectionLine
		text  string
		want  []string
	}{
		"bare instruction":            {[]domain.SectionLine{own, labeled}, "<!-- Proof. -->\n\n**Not checked:** x", []string{domain.RuleSectionEmpty}},
		"instruction deleted":         {[]domain.SectionLine{own, labeled}, "**Not checked:** x", nil},
		"only labeled lines declared": {[]domain.SectionLine{labeled}, "<!-- Hint. -->\n\n**Not checked:** x", nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := rulesOf(t, "## Facts\n\n"+tc.text+"\n", contractWithLines(tc.lines...)); !slices.Equal(got, tc.want) {
				t.Errorf("rules = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestClosingKeywordAtTheEndIsNoContent(t *testing.T) {
	contract := contractWithLines(domain.SectionLine{Label: "Commit"})
	for name, tc := range map[string]struct {
		body string
		want []string
	}{
		"empty section":           {"## Facts\n\nCloses #5\n", []string{domain.RuleSectionEmpty}},
		"empty line":              {"## Facts\n\n**Commit:**\n\nCloses #5\nFixes #6, closes #7\n\n<!-- hint -->\n", []string{domain.RuleLineEmpty}},
		"filled line":             {"## Facts\n\n**Commit:** abc\n\nCloses #5\n", nil},
		"sentence that closes":    {"## Facts\n\nThis closes #5\n", nil},
		"before the next section": {"## Facts\n\nCloses #5\n\n## Other\n\nText.\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := rulesOf(t, tc.body, contract); !slices.Equal(got, tc.want) {
				t.Errorf("rules = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLinkIsOptionalWhenOnlyTheClosingKeywordIsAllowed(t *testing.T) {
	contract := domain.DefaultPullRequestContract().Body
	contract.NonClosingMarkers = []string{}
	contract.NoIssueMarkers = []string{}
	if got := rulesOf(t, "No link.\n", contract); got != nil {
		t.Errorf("rules = %v, want none", got)
	}

	diags, err := domain.ValidatePRBody("This does not close #12\n", contract)
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 || diags[0].Rule != domain.RuleNegatedClosingKeyword {
		t.Fatalf("diagnostics = %+v, want one %s", diags, domain.RuleNegatedClosingKeyword)
	}
	if advice := diags[0].Message + diags[0].Remediation; strings.Contains(advice, "Refs") || strings.Contains(advice, "non-closing") {
		t.Errorf("advice %q names a marker that the policy does not allow", advice)
	}
}

func TestAdviceNamesOnlyAllowedMarkers(t *testing.T) {
	contract := domain.DefaultPullRequestContract().Body
	contract.ClosingKeywords = []string{"Fixes"}
	contract.NonClosingMarkers = []string{"Part of"}
	contract.NoIssueMarkers = []string{}
	for body, want := range map[string]string{
		"No link.\n":                    "Add a closing keyword (e.g. Fixes #123) or a non-closing marker (e.g. Part of: #123).",
		"Part of: #1\n\nNot fixes #2\n": "Replace the negated closing keyword with `Part of: #N`.",
	} {
		diags, err := domain.ValidatePRBody(body, contract)
		if err != nil {
			t.Fatal(err)
		}
		if len(diags) != 1 || diags[0].Remediation != want || strings.Contains(diags[0].Message, "no GitHub issue") {
			t.Errorf("%q: got %+v, want remediation %q", body, diags, want)
		}
	}
}

func TestScaffoldShowsEverySectionWithItsLines(t *testing.T) {
	contract := contractWithLines(
		domain.SectionLine{Description: "What is\nknown.", Missing: "Nothing"},
		domain.SectionLine{Label: "Commit", Description: "Full hash.", Missing: "Unknown"},
		domain.SectionLine{Label: "Place"},
	)
	contract.RequiredSections = []string{"Summary", "Facts"}
	contract.SectionGuidance = map[string]string{"Summary": "What changes."}
	contract.OptionalSections = []string{"Later"}
	contract.OptionalSectionGuidance = map[string]string{"Later": "Open work."}

	const want = `## Summary

<!-- What changes. -->


## Facts

<!-- What is known. If it is missing: "Nothing". -->

**Commit:** <!-- Full hash. If it is missing: "Unknown". -->

**Place:**


## Later

<!-- Optional: delete this section if not used. Open work. -->


<!-- Last line, only if this closes an issue: Closes #N -->
`
	scaffold := domain.ScaffoldPRBody(contract)
	if scaffold != want {
		t.Errorf("scaffold = %s\nwant %s", scaffold, want)
	}

	diags, err := domain.ValidatePRBody(scaffold, contract)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, diag := range diags {
		found = append(found, diag.Message)
	}
	slices.Sort(found)
	if wantFound := []string{
		`The "## Facts" section is empty.`,
		`The "## Later" section is empty.`,
		`The "## Summary" section is empty.`,
		`The line "**Commit:**" in the "## Facts" section is empty.`,
		`The line "**Place:**" in the "## Facts" section is empty.`,
	}; !slices.Equal(found, wantFound) {
		t.Errorf("findings = %q, want %q", found, wantFound)
	}
}
