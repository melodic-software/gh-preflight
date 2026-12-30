package domain_test

import (
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

var fixAliases = map[string][]string{"Fix": {"Changes", "Changelog"}}

func validateFixSection(t *testing.T, required string, aliases map[string][]string, sections string) []domain.Diagnostic {
	t.Helper()
	contract := domain.DefaultPullRequestContract().Body
	contract.RequiredSections = []string{required}
	contract.SectionAliases = aliases
	diags, err := domain.ValidatePRBody("Closes #1\n\n"+sections, contract)
	if err != nil {
		t.Fatalf("ValidatePRBody: %v", err)
	}
	return diags
}

func TestValidatePRBodyAcceptsSectionAliases(t *testing.T) {
	for name, tc := range map[string]struct {
		required string
		sections string
	}{
		"populated canonical":                    {"Fix", "## Fix\nDone.\n"},
		"populated alias":                        {"Fix", "## Changes\nDone.\n"},
		"second alias":                           {"Fix", "## Changelog\nDone.\n"},
		"alias heading case":                     {"Fix", "## CHANGES\nDone.\n"},
		"canonical key case":                     {"fix", "## Changes\nDone.\n"},
		"code-only alias":                        {"Fix", "## Changes\n`go test ./...`\n"},
		"empty canonical and populated alias":    {"Fix", "## Fix\n\n## Changes\nDone.\n"},
		"populated canonical and empty alias":    {"Fix", "## Fix\nDone.\n\n## Changes\n"},
		"empty first alias and populated second": {"Fix", "## Changes\n\n## Changelog\nDone.\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if diags := validateFixSection(t, tc.required, fixAliases, tc.sections); len(diags) != 0 {
				t.Fatalf("got %+v, want no diagnostics", diags)
			}
		})
	}
}

func TestValidatePRBodyNamesTheAliasesOfAMissingSection(t *testing.T) {
	const aliasHint = `accepted aliases: "## Changes", "## Changelog"`
	for name, tc := range map[string]struct {
		aliases  map[string][]string
		sections string
		wantRule string
	}{
		"empty alias":                   {fixAliases, "## Changes\n", domain.RuleSectionEmpty},
		"comment-only alias":            {fixAliases, "## Changes\n<!-- todo -->\n", domain.RuleSectionEmpty},
		"canonical and aliases missing": {fixAliases, "## Other\nDone.\n", domain.RuleSectionMissing},
		"commented-out alias heading":   {fixAliases, "<!--\n## Changes\nDone.\n-->\n", domain.RuleSectionMissing},
		"aliases omitted":               {nil, "## Changes\nDone.\n", domain.RuleSectionMissing},
	} {
		t.Run(name, func(t *testing.T) {
			diags := validateFixSection(t, "Fix", tc.aliases, tc.sections)
			if len(diags) != 1 || diags[0].Rule != tc.wantRule {
				t.Fatalf("got %+v, want one %q", diags, tc.wantRule)
			}
			if got := strings.Contains(diags[0].Message, aliasHint); got != (tc.aliases != nil) {
				t.Fatalf("alias hint present = %t in message %q", got, diags[0].Message)
			}
		})
	}
}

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
