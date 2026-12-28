package domain_test

import (
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestValidatePRBodySectionAliases(t *testing.T) {
	const aliasHint = `accepted aliases: "## Changes", "## Changelog"`
	fixAliases := map[string][]string{"Fix": {"Changes", "Changelog"}}

	cases := []struct {
		name     string
		aliases  map[string][]string
		required []string
		sections string
		wantRule string // empty means no diagnostics
	}{
		{name: "populated canonical", aliases: fixAliases, sections: "## Fix\nDone.\n"},
		{name: "populated alias", aliases: fixAliases, sections: "## Changes\nDone.\n"},
		{name: "second alias", aliases: fixAliases, sections: "## Changelog\nDone.\n"},
		{name: "alias heading case", aliases: fixAliases, sections: "## CHANGES\nDone.\n"},
		{name: "canonical key case", aliases: fixAliases, required: []string{"fix"}, sections: "## Changes\nDone.\n"},
		{name: "code-only alias", aliases: fixAliases, sections: "## Changes\n`go test ./...`\n"},
		{name: "empty canonical and populated alias", aliases: fixAliases, sections: "## Fix\n\n## Changes\nDone.\n"},
		{name: "populated canonical and empty alias", aliases: fixAliases, sections: "## Fix\nDone.\n\n## Changes\n"},
		{name: "empty first alias and populated second", aliases: fixAliases, sections: "## Changes\n\n## Changelog\nDone.\n"},
		{name: "empty alias", aliases: fixAliases, sections: "## Changes\n", wantRule: domain.RuleSectionEmpty},
		{name: "comment-only alias", aliases: fixAliases, sections: "## Changes\n<!-- todo -->\n", wantRule: domain.RuleSectionEmpty},
		{name: "canonical and aliases missing", aliases: fixAliases, sections: "## Other\nDone.\n", wantRule: domain.RuleSectionMissing},
		{name: "commented-out alias heading", aliases: fixAliases, sections: "<!--\n## Changes\nDone.\n-->\n", wantRule: domain.RuleSectionMissing},
		{name: "aliases omitted", sections: "## Changes\nDone.\n", wantRule: domain.RuleSectionMissing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			contract := domain.DefaultPullRequestContract().Body
			contract.RequiredSections = []string{"Fix"}
			if tc.required != nil {
				contract.RequiredSections = tc.required
			}
			contract.SectionAliases = tc.aliases

			diags, err := domain.ValidatePRBody("Closes #1\n\n"+tc.sections, contract)
			if err != nil {
				t.Fatalf("ValidatePRBody: %v", err)
			}
			if tc.wantRule == "" {
				if len(diags) != 0 {
					t.Fatalf("got %+v, want no diagnostics", diags)
				}
				return
			}
			if len(diags) != 1 || diags[0].Rule != tc.wantRule {
				t.Fatalf("got %+v, want one %q", diags, tc.wantRule)
			}
			if got := strings.Contains(diags[0].Message, aliasHint); got != (tc.aliases != nil) {
				t.Fatalf("alias hint present = %t in message %q", got, diags[0].Message)
			}
		})
	}
}

// A repository template or override can redeclare an alias heading as its own
// section; that heading must then no longer stand in for the canonical one.
func TestValidatePRBodyIgnoresAliasThatIsADeclaredSection(t *testing.T) {
	for _, tc := range []struct{ required, optional []string }{
		{required: []string{"Fix", "Changes"}},
		{required: []string{"Fix"}, optional: []string{"Changes"}},
	} {
		contract := domain.DefaultPullRequestContract().Body
		contract.RequiredSections = tc.required
		contract.OptionalSections = tc.optional
		contract.SectionAliases = map[string][]string{"Fix": {"Changes"}}

		diags, err := domain.ValidatePRBody("Closes #1\n\n## Changes\nDone.\n", contract)
		if err != nil {
			t.Fatalf("ValidatePRBody: %v", err)
		}
		if len(diags) != 1 || diags[0].Rule != domain.RuleSectionMissing {
			t.Fatalf("required=%v optional=%v: got %+v, want one section-missing", tc.required, tc.optional, diags)
		}
	}
}
