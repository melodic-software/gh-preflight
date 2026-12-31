package domain_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestValidatePRTitle(t *testing.T) {
	base := domain.DefaultPullRequestContract().Title
	scoped := base
	scoped.RequireScope = true
	custom := base
	custom.CustomPattern = `^JIRA-\d+: .+$`
	off := base
	off.Mode = domain.TitleModeOff

	for _, tc := range []struct {
		contract domain.TitleContract
		title    string
		wantRule string
	}{
		{base, "feat: add preflight command", ""},
		{base, "fix(parser): handle curly apostrophes", ""},
		{base, "refactor!: drop legacy flags", ""},
		{base, "ci(workflows): update build matrix", ""},
		{base, `Revert "feat: add preflight command"`, ""},
		{base, "", domain.RuleTitleEmpty},
		{base, "   ", domain.RuleTitleEmpty},
		{base, "Update README", domain.RuleTitleNotConventional},
		{base, "unknown: not in allowed types", domain.RuleTitleNotConventional},
		{base, "feat:missing space", domain.RuleTitleNotConventional},
		{base, `Revert ""`, domain.RuleTitleNotConventional},
		{base, `Revert " leading space"`, domain.RuleTitleNotConventional},
		{scoped, "feat: no scope", domain.RuleTitleNotConventional},
		{scoped, "feat(cli): scoped", ""},
		{custom, "JIRA-42: ship feature", ""},
		{custom, "feat: wrong format", domain.RuleTitleNotConventional},
		{off, "", ""},
	} {
		diags, err := domain.ValidatePRTitle(tc.title, tc.contract)
		if err != nil {
			t.Fatalf("ValidatePRTitle(%q) unexpected error: %v", tc.title, err)
		}
		gotRule := ""
		if len(diags) > 0 {
			gotRule = diags[0].Rule
		}
		if gotRule != tc.wantRule || len(diags) > 1 {
			t.Errorf("ValidatePRTitle(%q) got %+v, want rule %q", tc.title, diags, tc.wantRule)
		}
	}
}

func TestValidatePRTitleWithoutReverts(t *testing.T) {
	noRevert := domain.DefaultPullRequestContract().Title
	noRevert.AcceptsRevert = false
	diags, err := domain.ValidatePRTitle(`Revert "feat: add preflight command"`, noRevert)
	if err != nil {
		t.Fatalf("ValidatePRTitle(noRevert) unexpected error: %v", err)
	}
	if len(diags) != 1 || diags[0].Rule != domain.RuleTitleNotConventional {
		t.Fatalf("expected Revert title rejected when AcceptsRevert=false, got %+v", diags)
	}
	if strings.Contains(diags[0].Message, "Revert") {
		t.Fatalf("expected diagnostic message not to advertise Revert when disallowed, got: %s", diags[0].Message)
	}
	if diags, _ := domain.ValidatePRTitle("feat: still valid", noRevert); len(diags) != 0 {
		t.Fatalf("expected conventional title valid when AcceptsRevert=false, got %+v", diags)
	}
}

func TestValidatePRSections(t *testing.T) {
	contract := domain.DefaultPullRequestContract()
	contract.Body.RequiredSections = []string{"Summary", "Verification", "Related"}
	contract.Body.OptionalSections = []string{"Follow-ups"}

	goodBody := "Closes #10\n\n## Summary\nGood\n\n## Verification\n`go test ./...`\n\n## Related\nNone.\n"
	diags, err := domain.ValidatePRBody(goodBody, contract.Body)
	if err != nil {
		t.Fatalf("ValidatePRBody unexpected error: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("expected 0 diagnostics, got %+v", diags)
	}

	badBody := "Closes #10\n\n<!-- ## Summary\nhidden -->\n\n## Verification\n\n## Related\nSee #10\n\n## Follow-ups\n"
	diags, err = domain.ValidatePRBody(badBody, contract.Body)
	if err != nil {
		t.Fatalf("ValidatePRBody unexpected error: %v", err)
	}
	if len(diags) != 3 {
		t.Fatalf("expected 3 section diagnostics, got %d: %+v", len(diags), diags)
	}
}

type expectedLinkage struct {
	closing    bool
	nonClosing bool
	noIssue    bool
	negated    string
}

func TestLinkageLockstepMatrix(t *testing.T) {
	contract := domain.DefaultPullRequestContract()
	contract.Body.RequiredSections = []string{"Summary", "Fix", "Verification", "Related"}

	type sample struct {
		line   string
		expect expectedLinkage
	}
	var cases []sample
	add := func(line string, expect expectedLinkage) {
		cases = append(cases, sample{line: line, expect: expect})
	}

	for _, kw := range contract.Body.ClosingKeywords {
		lower := strings.ToLower(kw)
		add(kw+" #12", expectedLinkage{closing: true})
		add(kw+" owner/repo#12", expectedLinkage{closing: true})
		add(strings.ToUpper(kw)+" #12", expectedLinkage{closing: true})
		add(kw+": #12", expectedLinkage{closing: true})
		add(kw+"#12", expectedLinkage{closing: true})
		add(kw+"\t#12", expectedLinkage{closing: true})
		add(kw+" #12\r", expectedLinkage{closing: true})
		add("- "+kw+" #12", expectedLinkage{closing: true})
		add("> "+kw+" #12", expectedLinkage{closing: true})
		add("x"+lower+" #12", expectedLinkage{})
		add(kw+" #12x", expectedLinkage{})
		add(kw+" https://github.com/owner/repo/issues/12", expectedLinkage{})
	}

	for _, marker := range contract.Body.NonClosingMarkers {
		add(marker+": #12", expectedLinkage{nonClosing: true})
		add("   "+marker+": owner/repo#12", expectedLinkage{nonClosing: true})
		add("See "+marker+": #12 for context", expectedLinkage{})
		add(marker+": #12 and more", expectedLinkage{})
		add(strings.ToUpper(marker)+": #12", expectedLinkage{nonClosing: true})
		add(marker+":#12", expectedLinkage{nonClosing: true})
		add(marker+": #12 \t", expectedLinkage{nonClosing: true})
		add(marker+": #12\r", expectedLinkage{nonClosing: true})
		add(marker+" #12", expectedLinkage{})
		add("- "+marker+": #12", expectedLinkage{nonClosing: true})
		add("-"+marker+": #12", expectedLinkage{})
		add("> "+marker+": #12", expectedLinkage{})
		if strings.Contains(marker, " ") {
			add(strings.ReplaceAll(marker, " ", " \t")+": #12", expectedLinkage{nonClosing: true})
		}
	}

	for _, marker := range contract.Body.NoIssueMarkers {
		add(marker+": housekeeping", expectedLinkage{noIssue: true})
		add(strings.ToUpper(marker)+": housekeeping", expectedLinkage{noIssue: true})
		add("There is "+strings.ToLower(marker)+" here", expectedLinkage{noIssue: true})
		add(marker+"s here", expectedLinkage{})
	}

	addNegatedClosers(contract, add)
	addMaskedLinkage(add)
	triggerExtract := regexp.MustCompile(`\(trigger "([^"]+)"\)`)
	const sectionsTail = "\n\n## Summary\ns\n\n## Fix\nf\n\n## Verification\nv\n\n## Related\nr\n"

	for idx, tc := range cases {
		diags, err := domain.ValidatePullRequest(domain.PullRequestInput{
			Title: "feat: lockstep vector",
			Body:  tc.line + sectionsTail,
		}, contract)
		if err != nil {
			t.Fatalf("case %d (%q) unexpected error: %v", idx, tc.line, err)
		}

		gotLinked, gotNegated := linkageFromDiagnostics(diags, triggerExtract)
		wantLinked := tc.expect.closing || tc.expect.nonClosing || tc.expect.noIssue
		if gotLinked != wantLinked || gotNegated != tc.expect.negated {
			t.Fatalf("case %d %q: got (linked=%t, negated=%q), want (linked=%t, negated=%q); diags=%+v",
				idx, tc.line, gotLinked, gotNegated, wantLinked, tc.expect.negated, diags)
		}
	}
}

type addLinkage func(line string, expect expectedLinkage)

func capitalize(word string) string { return strings.ToUpper(word[:1]) + word[1:] }

func curlyApostrophes(word string) string { return strings.ReplaceAll(word, "'", "\u2019") }

func addNegatedClosers(contract domain.PullRequestContract, add addLinkage) {
	negation := contract.Body.NegatedClosers
	firstTrigger := negation.TriggerWords[0]
	for _, closer := range contract.Body.ClosingKeywords {
		addNegationTriggers(negation, closer, add)
		addNegationSuffixes(negation, closer, add)
		addNegationWindow(firstTrigger, closer, add)
		addClauseBoundaries(firstTrigger, closer, add)
		for _, phrase := range negation.AffirmativePhrases {
			add(fmt.Sprintf("This %s %s #12", phrase, strings.ToLower(closer)), expectedLinkage{closing: true})
			add(fmt.Sprintf("This %s %s #12", strings.ToUpper(phrase), strings.ToLower(closer)), expectedLinkage{closing: true})
		}
	}

	for _, form := range []string{"close", "closes", "closed", "fix", "fixes", "fixed", "resolve", "resolves", "resolved"} {
		add(capitalize(form)+" #12", expectedLinkage{closing: true})
		add(strings.ToUpper(form)+" #12", expectedLinkage{closing: true})
		add(fmt.Sprintf("This does %s %s #12", firstTrigger, form), expectedLinkage{negated: firstTrigger})
	}
}

func addNegationTriggers(negation domain.NegatedCloserContract, closer string, add addLinkage) {
	triggers := slices.Clone(negation.TriggerWords)
	for _, suffix := range negation.TriggerSuffixes {
		triggers = append(triggers, "does"+suffix)
	}
	for _, trigger := range triggers {
		add(fmt.Sprintf("%s alpha bravo charlie delta %s #12", trigger, closer), expectedLinkage{negated: trigger})
		add(fmt.Sprintf("%s alpha bravo charlie delta echo %s #12", trigger, closer), expectedLinkage{closing: true})
		for _, cased := range []string{trigger, strings.ToUpper(trigger), capitalize(trigger)} {
			add(fmt.Sprintf("This %s %s #12", cased, strings.ToLower(closer)), expectedLinkage{negated: cased})
			add(fmt.Sprintf("This %s %s #12", curlyApostrophes(cased), strings.ToLower(closer)), expectedLinkage{negated: cased})
		}
	}
}

func addNegationSuffixes(negation domain.NegatedCloserContract, closer string, add addLinkage) {
	for _, suffix := range negation.TriggerSuffixes {
		for _, host := range []string{"wo", "ca", "is", "should"} {
			word := host + suffix
			for _, cased := range []string{word, strings.ToUpper(word), capitalize(word)} {
				add(fmt.Sprintf("This %s %s #12", cased, strings.ToLower(closer)), expectedLinkage{negated: cased})
				add(fmt.Sprintf("This %s %s #12", curlyApostrophes(cased), strings.ToLower(closer)), expectedLinkage{negated: cased})
			}
		}
	}
}

func addNegationWindow(trigger, closer string, add addLinkage) {
	add(fmt.Sprintf("This %se %s #12", trigger, strings.ToLower(closer)), expectedLinkage{closing: true})
	add(fmt.Sprintf("This can%s %s #12", trigger, strings.ToLower(closer)), expectedLinkage{closing: true})
	add(fmt.Sprintf("%s alpha-bravo charlie delta echo %s #12", trigger, closer), expectedLinkage{closing: true})
	add(fmt.Sprintf("%s #1 #2 #3 #4 #5 %s #12", trigger, closer), expectedLinkage{negated: trigger})
}

func addClauseBoundaries(trigger, closer string, add addLinkage) {
	for _, delimiter := range []string{".", "!", "?", ";", ",", "\n"} {
		add(fmt.Sprintf("It is %s%s %s #12", trigger, delimiter, closer), expectedLinkage{closing: true})
	}
	for _, mark := range []string{":", "-", "(", ")", `"`, "/", "[", "]", "*", "&"} {
		add(fmt.Sprintf("It is %s%s %s #12", trigger, mark, closer), expectedLinkage{negated: trigger})
	}
	both := expectedLinkage{closing: true, negated: trigger}
	add(fmt.Sprintf("%s #11 but does %s %s #12", closer, trigger, strings.ToLower(closer)), both)
	add(fmt.Sprintf("This does %s %s #12; %s #11", trigger, strings.ToLower(closer), closer), both)
}

func addMaskedLinkage(add func(string, expectedLinkage)) {
	type maskSpec struct {
		name string
		wrap func(string) string
	}
	maskings := []maskSpec{
		{"html-comment", func(s string) string { return "<!-- " + s + " -->" }},
		{"multiline-html-comment", func(s string) string { return "<!--\n" + s + "\n-->" }},
		{"backtick-fence", func(s string) string { return "```\n" + s + "\n```" }},
		{"tilde-fence", func(s string) string { return "~~~text\n" + s + "\n~~~" }},
		{"indented-spaces", func(s string) string { return "    " + s }},
		{"indented-tab", func(s string) string { return "\t" + s }},
		{"inline-code-single", func(s string) string { return "See `" + s + "` here" }},
		{"inline-code-double", func(s string) string { return "``" + s + "``" }},
		{"unclosed-html-comment", func(s string) string { return "<!--\n" + s }},
		{"unclosed-backtick-fence", func(s string) string { return "```\n" + s }},
		{"unclosed-tilde-fence", func(s string) string { return "~~~\n" + s }},
	}

	maskedTargets := []string{
		"Closes #12",
		"Refs: #12",
		"Relates to: #12",
		"This does not closes #12",
		"No linked issue: housekeeping",
	}
	for _, mask := range maskings {
		for _, text := range maskedTargets {
			add(mask.wrap(text), expectedLinkage{})
		}
	}
}

func linkageFromDiagnostics(diags []domain.Diagnostic, triggerExtract *regexp.Regexp) (bool, string) {
	gotLinked := true
	gotNegated := ""
	for _, d := range diags {
		if d.Rule == domain.RuleClosingKeywordMissing {
			gotLinked = false
		}
		if d.Rule == domain.RuleNegatedClosingKeyword && gotNegated == "" {
			if m := triggerExtract.FindStringSubmatch(d.Message); m != nil {
				gotNegated = m[1]
			}
		}
	}

	return gotLinked, gotNegated
}

func TestAdvisoryLinkageModeIsNonBlocking(t *testing.T) {
	contract := domain.DefaultPullRequestContract()
	contract.Body.LinkageMode = domain.LinkModeAdvisory

	diags, err := domain.ValidatePRBody("Just some notes with no issue link.", contract.Body)
	if err != nil {
		t.Fatalf("ValidatePRBody unexpected error: %v", err)
	}
	if len(diags) != 1 || diags[0].Rule != domain.RuleClosingKeywordMissing {
		t.Fatalf("expected 1 closing-keyword-missing diagnostic, got %+v", diags)
	}
	if diags[0].Severity != domain.SeverityWarning {
		t.Fatalf("expected SeverityWarning in advisory mode, got %q", diags[0].Severity)
	}
	if domain.HasBlockingDiagnostics(diags) {
		t.Fatalf("expected advisory missing-linkage diagnostic to be non-blocking")
	}
}

func TestScaffoldPRBodyRendersSectionsAndGuidanceAndFailsUnfilledValidation(t *testing.T) {
	contract := domain.DefaultPullRequestContract()
	contract.Body.RequiredSections = []string{"Summary", "Fix", "Verification", "Related"}
	contract.Body.SectionGuidance = map[string]string{
		"Summary": "One-sentence summary of the change.",
		"Fix":     "Line 1.\nLine 2.",
	}

	body := domain.ScaffoldPRBody(contract.Body)

	for _, want := range []string{
		"<!-- First line: Closes #N, Refs: #N, \"No linked issue\" -->",
		"## Summary\n\n<!-- One-sentence summary of the change. -->",
		"## Fix\n\n<!--\nLine 1.\nLine 2.\n-->",
		"## Verification\n",
		"## Related\n",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected scaffold to contain %q, got:\n%s", want, body)
		}
	}

	diags, err := domain.ValidatePRBody(body, contract.Body)
	if err != nil {
		t.Fatalf("ValidatePRBody() error: %v", err)
	}
	if !domain.HasBlockingDiagnostics(diags) {
		t.Fatalf("expected unfilled scaffold to fail validation, got 0 blocking diagnostics")
	}
}

func TestLinkageModeOffIgnoresTheIssueReference(t *testing.T) {
	contract := domain.DefaultPullRequestContract().Body
	contract.LinkageMode = domain.LinkModeOff
	contract.IssueRefPattern = "("
	if diags, err := domain.ValidatePRBody("No link.", contract); err != nil || len(diags) != 0 {
		t.Fatalf("got (%+v, %v), want no finding", diags, err)
	}

	contract.LinkageMode = domain.LinkModeEnforce
	if diags, err := domain.ValidatePRBody("No link.", contract); err == nil {
		t.Fatalf("got %+v, want an error about the pattern", diags)
	}
}

func TestValidatePRBodyReadsSectionsAsMarkdown(t *testing.T) {
	contract := domain.DefaultPullRequestContract().Body
	contract.RequiredSections = []string{"Fix"}
	for name, tc := range map[string]struct {
		sections string
		want     string
	}{
		"closing number signs":                {sections: "## Fix ##\nDone.\n"},
		"comment after the title":             {sections: "## Fix <!-- required -->\nDone.\n"},
		"in a list item":                      {sections: "- a\n\n  ## Fix\n  Done.\n"},
		"line under the text of the section":  {sections: "## Fix\nDone.\n---\n"},
		"only a code block":                   {sections: "## Fix\n```sh\nls\n```\n"},
		"subsection":                          {sections: "## Fix\n### Part\n"},
		"ends at a heading of a higher level": {sections: "## Fix\n# Other\nDone.\n", want: domain.RuleSectionEmpty},
		"underlined title":                    {sections: "Fix\n---\nDone.\n", want: domain.RuleSectionMissing},
		"in a quote":                          {sections: "> ## Fix\n> Done.\n", want: domain.RuleSectionMissing},
		"after a list marker":                 {sections: "- ## Fix\n  Done.\n", want: domain.RuleSectionMissing},
		"in an HTML block":                    {sections: "<div>\n## Fix\nDone.\n</div>\n", want: domain.RuleSectionMissing},
	} {
		t.Run(name, func(t *testing.T) {
			diags, err := domain.ValidatePRBody("Closes #1\n\n"+tc.sections, contract)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" && len(diags) == 0 {
				return
			}
			if len(diags) != 1 || diags[0].Rule != tc.want {
				t.Fatalf("got %+v, want rule %q", diags, tc.want)
			}
		})
	}
}
