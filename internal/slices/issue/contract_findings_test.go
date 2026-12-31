package issue_test

import (
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/issue"
)

func TestValidateTitleAppliesThePolicy(t *testing.T) {
	verbFirst := &domain.IssueTitlePolicy{RequireVerbFirst: true}
	pattern := &domain.IssueTitlePolicy{Pattern: "^Add "}

	for name, tc := range map[string]struct {
		title  string
		policy *domain.IssueTitlePolicy
		want   string
	}{
		"empty":                               {title: "  ", want: issue.RuleTitleEmpty},
		"conventional prefix, no policy":      {title: "fix: thing", want: issue.RuleTitleConventionalPrefix},
		"conventional prefix, silent policy":  {title: "fix: thing", policy: verbFirst, want: issue.RuleTitleConventionalPrefix},
		"bracket before the verb":             {title: "[cli] Add thing", policy: verbFirst, want: issue.RuleTitleNotVerbFirst},
		"digit before the verb":               {title: "3 things", policy: verbFirst, want: issue.RuleTitleNotVerbFirst},
		"bracket, verb first is not required": {title: "[cli] Add thing"},
		"letter first":                        {title: "Ändern", policy: verbFirst},
		"pattern does not match":              {title: "Fix thing", policy: pattern, want: issue.RuleTitlePatternMismatch},
		"pattern matches":                     {title: "Add thing", policy: pattern},
	} {
		t.Run(name, func(t *testing.T) {
			diags, err := issue.ValidateTitle(tc.title, tc.policy)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" && len(diags) == 0 {
				return
			}
			if len(diags) != 1 || diags[0].Rule != tc.want {
				t.Errorf("diagnostics = %+v, want rule %q", diags, tc.want)
			}
		})
	}

	if _, err := issue.ValidateTitle("Add thing", &domain.IssueTitlePolicy{Pattern: "("}); err == nil || !strings.Contains(err.Error(), "titlePolicy.pattern") {
		t.Errorf("err = %v, want one that names titlePolicy.pattern", err)
	}
}

func TestSectionIsFoundOnlyOutsideCodeAndComments(t *testing.T) {
	contract := domain.IssueBodyContract{Types: map[string]domain.IssueTypeSpec{
		"task": {Fields: []domain.IssueFieldSpec{{ID: "context", Heading: "Context", Kind: "textarea", Required: true}}},
	}}

	for name, tc := range map[string]struct {
		body string
		want string
	}{
		"comment sign in inline code":            {body: "Use `<!--` here.\n\n## Context\n\nFilled.\n"},
		"comment sign in code with two ticks":    {body: "Use ``a ` <!-- b`` here.\n\n## Context\n\nFilled.\n"},
		"comment sign in code over two lines":    {body: "Use `a <!--\nb` here.\n\n## Context\n\nFilled.\n"},
		"comment sign that starts a line":        {body: "Use `a\n<!-- b` here.\n\n## Context\n\nHidden.\n", want: issue.RuleSectionMissing},
		"comment sign without end in a line":     {body: "A ` tick <!-- opens\n\n## Context\n\nFilled.\n"},
		"code ends at a blank line":              {body: "A ` tick\n\n<!-- ` -->\n## Context\n\nFilled.\n"},
		"two comments in one line":               {body: "## Context\n\n<!-- a -->Filled.<!-- b -->\n"},
		"only comments":                          {body: "## Context\n\n<!-- a --><!-- b -->\n", want: issue.RuleSectionEmpty},
		"fence inside a comment is no fence":     {body: "<!--\n```\n-->\n## Context\n\nFilled.\n"},
		"comment sign in indented code":          {body: "    <!--\n\n## Context\n\nFilled.\n"},
		"comment sign in code indented by a tab": {body: "\t<!--\n\n## Context\n\nFilled.\n"},
		"section inside a fence":                 {body: "```\n## Context\n\nFilled.\n```\n", want: issue.RuleSectionMissing},
	} {
		t.Run(name, func(t *testing.T) {
			diags := mustValidate(t, contract, "task", tc.body)
			if tc.want == "" && len(diags) == 0 {
				return
			}
			if len(diags) != 1 || diags[0].Rule != tc.want {
				t.Errorf("diagnostics = %+v, want rule %q", diags, tc.want)
			}
		})
	}
}
