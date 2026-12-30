package issue_test

import (
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/quick"

	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/issue"
)

func loadContract(t *testing.T, raw []byte) (domain.IssueBodyContract, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "contract.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return issue.LoadBodyContract(path)
}

func mustValidate(t *testing.T, contract domain.IssueBodyContract, issueType, body string) []domain.Diagnostic {
	t.Helper()
	diags, err := issue.ValidateIssue(issueType, "", false, body, contract)
	if err != nil {
		t.Fatal(err)
	}
	return diags
}

func TestSharedSectionMissingIsReportedForEveryType(t *testing.T) {
	contract, err := loadContract(t, []byte(`{
	  "schemaVersion": 2,
	  "sections": { "shared": { "heading": "Shared", "requiredFrom": "filing" } },
	  "types": { "first": { "sections": ["shared"] }, "second": { "sections": ["shared"] } }
	}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, issueType := range []string{"first", "second"} {
		diags := mustValidate(t, contract, issueType, "")
		if len(diags) != 1 || diags[0].Rule != issue.RuleSectionMissing {
			t.Errorf("%s: diagnostics = %+v, want one %s", issueType, diags, issue.RuleSectionMissing)
		}
	}
}

func TestRequiredFromDecidesWhetherCreationRequiresASection(t *testing.T) {
	for name, tc := range map[string]struct {
		key      string
		required bool
	}{
		"filing": {`, "requiredFrom": "filing"`, true},
		"ready":  {`, "requiredFrom": "ready"`, false},
		"never":  {`, "requiredFrom": "never"`, false},
	} {
		t.Run(name, func(t *testing.T) {
			contract, err := loadContract(t, []byte(`{
			  "sections": { "one": { "heading": "One"`+tc.key+` } },
			  "types": { "kind": { "sections": ["one"] } }
			}`))
			if err != nil {
				t.Fatal(err)
			}
			if diags := mustValidate(t, contract, "kind", ""); (len(diags) == 1) != tc.required {
				t.Errorf("diagnostics = %+v, want required = %v", diags, tc.required)
			}
		})
	}
}

func TestContractThatWouldCheckNothingIsRefused(t *testing.T) {
	const defined = `"sections": { "one": { "heading": "One", "requiredFrom": "filing" } }`
	const field = `"fields": [{ "id": "one", "heading": "One", "kind": "textarea", "required": true }]`
	for name, tc := range map[string]struct{ contract, want string }{
		"undefined section": {`{` + defined + `, "types": { "kind": { "sections": ["other"] } } }`, `undefined section "other"`},
		"unknown requiredFrom": {`{ "sections": { "one": { "heading": "One", "requiredFrom": "later" } },
		  "types": { "kind": { "sections": ["one"] } } }`, `section "one" needs "requiredFrom"`},
		"required instead of requiredFrom": {`{ "sections": { "one": { "heading": "One", "required": true } },
		  "types": { "kind": { "sections": ["one"] } } }`, `section "one" needs "requiredFrom"`},
		"no heading": {`{ "sections": { "one": { "requiredFrom": "filing" } },
		  "types": { "kind": { "sections": ["one"] } } }`, `section "one" has no heading`},
		"empty requiredFrom": {`{ "sections": { "one": { "heading": "One", "requiredFrom": "" } },
		  "types": { "kind": { "sections": ["one"] } } }`, `section "one" needs "requiredFrom"`},
		"both":                  {`{` + defined + `, "types": { "kind": { ` + field + `, "sections": ["one"] } } }`, "has both"},
		"both, one list empty":  {`{` + defined + `, "types": { "kind": { "fields": [], "sections": ["one"] } } }`, "has both"},
		"neither":               {`{` + defined + `, "types": { "kind": {} } }`, "has neither"},
		"neither, empty list":   {`{` + defined + `, "types": { "kind": { "sections": [] } } }`, "has neither"},
		"neither, empty fields": {`{ "types": { "kind": { "fields": [] } } }`, "has neither"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadContract(t, []byte(tc.contract))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestSectionHoldingOnlyACommentIsEmpty(t *testing.T) {
	contract, err := loadContract(t, []byte(`{
	  "sections": { "one": { "heading": "One", "requiredFrom": "filing" } },
	  "types": { "kind": { "sections": ["one"] } }
	}`))
	if err != nil {
		t.Fatal(err)
	}
	diags := mustValidate(t, contract, "kind", "## One\n\n<!-- Describe it here.\nOver two lines. -->\n")
	if len(diags) != 1 || diags[0].Rule != issue.RuleSectionEmpty {
		t.Errorf("diagnostics = %+v, want one %s", diags, issue.RuleSectionEmpty)
	}
}

type structureCase struct {
	shared, inline []byte
	bodies         map[string]string
}

func pick[T any](r *rand.Rand, values ...T) T { return values[r.Intn(len(values))] }

func (structureCase) Generate(r *rand.Rand, _ int) reflect.Value {
	ids := []string{"s0", "s1", "s2", "s3"}
	options := []string{"low", "high"}
	sections := map[string]domain.IssueSectionSpec{}
	for i, id := range ids {
		spec := domain.IssueSectionSpec{
			Heading:      "Heading " + string(rune('A'+i)),
			Kind:         pick(r, "", "textarea", "dropdown"),
			RequiredFrom: pick(r, domain.RequiredFromFiling, domain.RequiredFromReady, domain.RequiredFromNever),
		}
		if spec.Kind == "dropdown" {
			spec.Options = options
		}
		sections[id] = spec
	}
	emptyAnswer := pick(r, "", "nothing")

	shared := map[string]domain.IssueTypeSpec{}
	inline := map[string]domain.IssueTypeSpec{}
	bodies := map[string]string{}
	for _, name := range []string{"first", "second", "third"} {
		var listed []string
		var fields []domain.IssueFieldSpec
		var body strings.Builder
		for _, i := range r.Perm(len(ids))[:1+r.Intn(len(ids))] {
			id := ids[i]
			spec := sections[id]
			listed = append(listed, id)
			fields = append(fields, domain.IssueFieldSpec{
				ID: id, Heading: spec.Heading, Kind: spec.Kind, Options: spec.Options,
				Required: spec.RequiredFrom == domain.RequiredFromFiling,
			})
			if r.Intn(4) == 0 {
				continue
			}
			content := pick(r, "", "text", "low", "high", "<!-- hint -->", "_No response_", "nothing")
			section := pick(r, "#", "##", "###") + " " + spec.Heading + "\n\n" + content + "\n\n"
			if r.Intn(8) == 0 {
				section = "```\n" + section + "```\n"
			}
			body.WriteString(section)
		}
		shared[name] = domain.IssueTypeSpec{Sections: listed}
		inline[name] = domain.IssueTypeSpec{Fields: fields}
		bodies[name] = body.String()
	}

	write := func(c domain.IssueBodyContract) []byte {
		c.EmptyAnswer = emptyAnswer
		raw, err := json.Marshal(c)
		if err != nil {
			panic(err)
		}
		return raw
	}
	return reflect.ValueOf(structureCase{
		shared: write(domain.IssueBodyContract{SchemaVersion: 2, Sections: sections, Types: shared}),
		inline: write(domain.IssueBodyContract{SchemaVersion: 1, Types: inline}),
		bodies: bodies,
	})
}

func TestBothStructuresGiveTheSameFindings(t *testing.T) {
	seen := map[string]bool{}
	property := func(c structureCase) bool {
		shared, sharedErr := loadContract(t, c.shared)
		inline, inlineErr := loadContract(t, c.inline)
		if sharedErr != nil || inlineErr != nil {
			t.Logf("load: shared = %v, inline = %v", sharedErr, inlineErr)
			return false
		}
		for name, body := range c.bodies {
			got := mustValidate(t, shared, name, body)
			for _, diag := range got {
				seen[diag.Rule] = true
			}
			if !slices.Equal(got, mustValidate(t, inline, name, body)) {
				return false
			}
		}
		return true
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Error(err)
	}
	for _, rule := range []string{issue.RuleSectionMissing, issue.RuleSectionEmpty, issue.RuleDropdownInvalidOption} {
		if !seen[rule] {
			t.Errorf("generated cases never produced %s", rule)
		}
	}
}
