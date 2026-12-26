package prcontract_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/prcontract"
)

func TestValidateTitle(t *testing.T) {
	base := domain.DefaultPullRequestContract().Title

	validTitles := []string{
		"feat: add preflight command",
		"fix(parser): handle curly apostrophes",
		"refactor!: drop legacy flags",
		"ci(workflows): update build matrix",
		`Revert "feat: add preflight command"`,
	}
	for _, title := range validTitles {
		diags, err := prcontract.ValidateTitle(title, base)
		if err != nil {
			t.Fatalf("ValidateTitle(%q) unexpected error: %v", title, err)
		}
		if len(diags) != 0 {
			t.Fatalf("ValidateTitle(%q) got diagnostics %+v, want none", title, diags)
		}
	}

	invalidCases := []struct {
		title string
		rule  string
	}{
		{"", prcontract.RuleTitleEmpty},
		{"   ", prcontract.RuleTitleEmpty},
		{"Update README", prcontract.RuleTitleNotConventional},
		{"unknown: not in allowed types", prcontract.RuleTitleNotConventional},
		{"feat:missing space", prcontract.RuleTitleNotConventional},
		{`Revert ""`, prcontract.RuleTitleNotConventional},
		{`Revert " leading space"`, prcontract.RuleTitleNotConventional},
	}
	for _, tc := range invalidCases {
		diags, err := prcontract.ValidateTitle(tc.title, base)
		if err != nil {
			t.Fatalf("ValidateTitle(%q) unexpected error: %v", tc.title, err)
		}
		if len(diags) != 1 || diags[0].Rule != tc.rule {
			t.Fatalf("ValidateTitle(%q) got %+v, want rule %q", tc.title, diags, tc.rule)
		}
	}

	// Scope required mode.
	scoped := base
	scoped.RequireScope = true
	if diags, _ := prcontract.ValidateTitle("feat: no scope", scoped); len(diags) != 1 {
		t.Fatalf("expected scope-required rejection, got %+v", diags)
	}
	if diags, _ := prcontract.ValidateTitle("feat(cli): scoped", scoped); len(diags) != 0 {
		t.Fatalf("expected scoped title to pass, got %+v", diags)
	}

	// Custom regex pattern.
	custom := base
	custom.CustomPattern = `^JIRA-\d+: .+$`
	if diags, _ := prcontract.ValidateTitle("JIRA-42: ship feature", custom); len(diags) != 0 {
		t.Fatalf("expected custom pattern pass, got %+v", diags)
	}
	if diags, _ := prcontract.ValidateTitle("feat: wrong format", custom); len(diags) != 1 {
		t.Fatalf("expected custom pattern fail, got %+v", diags)
	}

	// Title mode off.
	off := base
	off.Mode = domain.TitleModeOff
	if diags, _ := prcontract.ValidateTitle("", off); len(diags) != 0 {
		t.Fatalf("expected title mode off to skip checks, got %+v", diags)
	}
}

func TestValidateSections(t *testing.T) {
	contract := domain.DefaultPullRequestContract()
	contract.Body.RequiredSections = []string{"Summary", "Verification", "Related"}
	contract.Body.OptionalSections = []string{"Follow-ups"}

	goodBody := "Closes #10\n\n## Summary\nGood\n\n## Verification\n`go test ./...`\n\n## Related\nNone.\n"
	diags, err := prcontract.ValidateBody(goodBody, contract.Body)
	if err != nil {
		t.Fatalf("ValidateBody unexpected error: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("expected 0 diagnostics, got %+v", diags)
	}

	badBody := "Closes #10\n\n<!-- ## Summary\nhidden -->\n\n## Verification\n\n## Related\nSee #10\n\n## Follow-ups\n"
	diags, err = prcontract.ValidateBody(badBody, contract.Body)
	if err != nil {
		t.Fatalf("ValidateBody unexpected error: %v", err)
	}
	// Expect: Summary missing, Verification empty, Follow-ups empty.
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

// TestLinkageLockstepMatrix verifies complete behavioral parity with the
// PR linkage specification: closing keywords & inflections, non-closing markers,
// no-issue escapes, 5-word clause-bounded negated closers, affirmative phrases,
// curly apostrophes, and all Markdown/HTML masking forms.
func TestLinkageLockstepMatrix(t *testing.T) {
	contract := domain.DefaultPullRequestContract()
	contract.Body.RequiredSections = []string{"Summary", "Fix", "Verification", "Related"}

	clauseDelimiters := []string{".", "!", "?", ";", ","}
	nonDelimiters := []string{":", "-", "(", ")", `"`, "/", "[", "]", "*", "&"}
	suffixHosts := []string{"wo", "ca", "is", "should"}
	githubClosingKeywords := []string{
		"close", "closes", "closed",
		"fix", "fixes", "fixed",
		"resolve", "resolves", "resolved",
	}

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

	neg := contract.Body.NegatedClosers
	triggers := append([]string(nil), neg.TriggerWords...)
	for _, suffix := range neg.TriggerSuffixes {
		triggers = append(triggers, "does"+suffix)
	}
	firstTrigger := neg.TriggerWords[0]
	inside := "alpha bravo charlie delta"       // 4 words (wordWindow - 1)
	outside := "alpha bravo charlie delta echo" // 5 words (wordWindow)
	capitalize := func(w string) string { return strings.ToUpper(w[:1]) + w[1:] }

	for _, closer := range contract.Body.ClosingKeywords {
		lower := strings.ToLower(closer)
		negLine := fmt.Sprintf("This does %s %s #12", firstTrigger, lower)

		for _, trigger := range triggers {
			add(fmt.Sprintf("%s %s %s #12", trigger, inside, closer), expectedLinkage{negated: trigger})
			add(fmt.Sprintf("%s %s %s #12", trigger, outside, closer), expectedLinkage{closing: true})
			for _, cased := range []string{strings.ToUpper(trigger), capitalize(trigger)} {
				add(fmt.Sprintf("This %s %s #12", cased, lower), expectedLinkage{negated: cased})
			}
			if strings.Contains(trigger, "'") {
				for _, written := range []string{trigger, strings.ToUpper(trigger)} {
					curly := strings.ReplaceAll(written, "'", "\u2019")
					add(fmt.Sprintf("This %s %s #12", curly, lower), expectedLinkage{negated: written})
				}
			}
		}

		for _, suffix := range neg.TriggerSuffixes {
			for _, host := range suffixHosts {
				word := host + suffix
				for _, cased := range []string{word, strings.ToUpper(word), capitalize(word)} {
					add(fmt.Sprintf("This %s %s #12", cased, lower), expectedLinkage{negated: cased})
					if strings.Contains(cased, "'") {
						curly := strings.ReplaceAll(cased, "'", "\u2019")
						add(fmt.Sprintf("This %s %s #12", curly, lower), expectedLinkage{negated: cased})
					}
				}
			}
		}

		add(fmt.Sprintf("This %se %s #12", firstTrigger, lower), expectedLinkage{closing: true})
		add(fmt.Sprintf("This can%s %s #12", firstTrigger, lower), expectedLinkage{closing: true})
		add(fmt.Sprintf("%s %s %s #12", firstTrigger, strings.Replace(outside, " ", "-", 1), closer), expectedLinkage{closing: true})
		add(fmt.Sprintf("%s #1 #2 #3 #4 #5 %s #12", firstTrigger, closer), expectedLinkage{negated: firstTrigger})
		add(fmt.Sprintf("%s\n%s #12", firstTrigger, closer), expectedLinkage{closing: true})

		for _, delim := range clauseDelimiters {
			add(fmt.Sprintf("It is %s%s %s #12", firstTrigger, delim, closer), expectedLinkage{closing: true})
		}
		for _, mark := range nonDelimiters {
			add(fmt.Sprintf("It is %s%s %s #12", firstTrigger, mark, closer), expectedLinkage{negated: firstTrigger})
		}
		for _, phrase := range neg.AffirmativePhrases {
			add(fmt.Sprintf("This %s %s #12", phrase, lower), expectedLinkage{closing: true})
			add(fmt.Sprintf("This %s %s #12", strings.ToUpper(phrase), lower), expectedLinkage{closing: true})
		}

		add(fmt.Sprintf("%s #11 but does %s %s #12", closer, firstTrigger, lower), expectedLinkage{closing: true, negated: firstTrigger})
		add(fmt.Sprintf("%s; %s #11", negLine, closer), expectedLinkage{closing: true, negated: firstTrigger})
	}

	for _, form := range githubClosingKeywords {
		add(capitalize(form)+" #12", expectedLinkage{closing: true})
		add(strings.ToUpper(form)+" #12", expectedLinkage{closing: true})
		add(fmt.Sprintf("This does %s %s #12", firstTrigger, form), expectedLinkage{negated: firstTrigger})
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

	sectionsTail := "\n\n## Summary\ns\n\n## Fix\nf\n\n## Verification\nv\n\n## Related\nr\n"
	triggerExtract := regexp.MustCompile(`\(trigger "([^"]+)"\)`)

	for idx, tc := range cases {
		body := tc.line + sectionsTail
		diags, err := prcontract.Validate(prcontract.Input{
			Title: "feat: lockstep vector",
			Body:  body,
		}, contract)
		if err != nil {
			t.Fatalf("case %d (%q) unexpected error: %v", idx, tc.line, err)
		}

		gotLinked := true
		gotNegated := ""
		for _, d := range diags {
			if d.Rule == prcontract.RuleClosingKeywordMissing {
				gotLinked = false
			}
			if d.Rule == prcontract.RuleNegatedClosingKeyword && gotNegated == "" {
				if m := triggerExtract.FindStringSubmatch(d.Message); m != nil {
					gotNegated = m[1]
				}
			}
		}

		wantLinked := tc.expect.closing || tc.expect.nonClosing || tc.expect.noIssue
		if gotLinked != wantLinked || gotNegated != tc.expect.negated {
			t.Fatalf("case %d %q: got (linked=%t, negated=%q), want (linked=%t, negated=%q); diags=%+v",
				idx, tc.line, gotLinked, gotNegated, wantLinked, tc.expect.negated, diags)
		}
	}
}

type staticDescriber struct {
	cfg domain.PreflightConfig
}

func (s staticDescriber) Load(_ string) (domain.PreflightConfig, error) {
	return s.cfg, nil
}

func TestPRContractCLI(t *testing.T) {
	tmpDir := t.TempDir()
	titlePath := filepath.Join(tmpDir, "title.txt")
	bodyPath := filepath.Join(tmpDir, "body.md")
	if err := os.WriteFile(titlePath, []byte("feat(cli): add validator\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bodyPath, []byte("Closes #42\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := domain.PreflightConfig{
		RepoRoot: tmpDir,
		Contract: domain.DefaultPullRequestContract(),
	}

	var stdout, stderr bytes.Buffer
	code := prcontract.RunCLI(
		[]string{"--title-file", titlePath, "--body-file", bodyPath, "--json"},
		prcontract.CommandDeps{
			Describer: staticDescriber{cfg: cfg},
			Renderer:  renderer.New(),
			Stdin:     strings.NewReader(""),
			Stdout:    &stdout,
			Stderr:    &stderr,
			WorkDir:   tmpDir,
		},
	)
	if code != domain.ExitOK {
		t.Fatalf("expected ExitOK, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), `"ok": true`) {
		t.Fatalf("expected JSON ok=true, got %s", stdout.String())
	}

	// Test stdin body failing negated closer.
	stdout.Reset()
	stderr.Reset()
	code = prcontract.RunCLI(
		[]string{"--title", "feat: test", "--stdin"},
		prcontract.CommandDeps{
			Describer: staticDescriber{cfg: cfg},
			Renderer:  renderer.New(),
			Stdin:     strings.NewReader("This does not close #99\n"),
			Stdout:    &stdout,
			Stderr:    &stderr,
			WorkDir:   tmpDir,
		},
	)
	if code != domain.ExitFindings {
		t.Fatalf("expected ExitFindings, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), prcontract.RuleNegatedClosingKeyword) {
		t.Fatalf("expected negated closer diagnostic, got %s", stdout.String())
	}
}

func TestAdvisoryLinkageModeIsNonBlocking(t *testing.T) {
	contract := domain.DefaultPullRequestContract()
	contract.Body.LinkageMode = domain.LinkModeAdvisory

	diags, err := prcontract.ValidateBody("Just some notes with no issue link.", contract.Body)
	if err != nil {
		t.Fatalf("ValidateBody unexpected error: %v", err)
	}
	if len(diags) != 1 || diags[0].Rule != prcontract.RuleClosingKeywordMissing {
		t.Fatalf("expected 1 closing-keyword-missing diagnostic, got %+v", diags)
	}
	if diags[0].Severity != domain.SeverityWarning {
		t.Fatalf("expected SeverityWarning in advisory mode, got %q", diags[0].Severity)
	}
	if domain.HasBlockingDiagnostics(diags) {
		t.Fatalf("expected advisory missing-linkage diagnostic to be non-blocking")
	}
}
