package issue_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/issue"
)

type failingStore struct {
	*fakeWorkItemStore
	fail string
}

func (s failingStore) result(call string) error {
	if call == s.fail {
		return errors.New("store refused")
	}
	return nil
}

func (s failingStore) CreateIssue(ctx context.Context, req domain.CreateIssueRequest) (domain.CreatedIssue, error) {
	if err := s.result("CreateIssue"); err != nil {
		return domain.CreatedIssue{}, err
	}
	return s.fakeWorkItemStore.CreateIssue(ctx, req)
}

func (s failingStore) GetIssue(ctx context.Context, repo string, number int) (domain.CreatedIssue, error) {
	if err := s.result("GetIssue"); err != nil {
		return domain.CreatedIssue{}, err
	}
	return s.fakeWorkItemStore.GetIssue(ctx, repo, number)
}

func (s failingStore) LinkSubIssue(context.Context, string, int, int64) error {
	return s.result("LinkSubIssue")
}

func (s failingStore) LinkBlockedBy(context.Context, string, int, int64) error {
	return s.result("LinkBlockedBy")
}

func (s failingStore) SetIssueFieldValues(context.Context, string, int, []domain.IssueFieldValue) error {
	return s.result("SetIssueFieldValues")
}

func (s failingStore) AttachArtifact(context.Context, string, int, domain.IssueArtifactSpec) error {
	return s.result("AttachArtifact")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestIssueCreateNamesTheCreatedIssueAndTheStepThatFailed(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, sampleIssueContractJSON)
	artifactPath := filepath.Join(tmp, "design.md")
	writeFile(t, artifactPath, "# Design\n")
	created := "created #101 (https://github.com/acme/widget/issues/101), but not everything was added to it. Do not create it again; add what is missing:\n"

	for call, want := range map[string]string{
		"CreateIssue":         "gh-preflight issue create: store refused",
		"LinkSubIssue":        created + "linking parent #12: store refused",
		"GetIssue":            "gh-preflight issue create: resolving blocker #5: store refused",
		"LinkBlockedBy":       created + "linking blocked-by #5: store refused",
		"SetIssueFieldValues": created + "setting issue fields: store refused",
		"AttachArtifact":      created + `attaching artifact "design": store refused`,
	} {
		t.Run(call, func(t *testing.T) {
			code, stdout, stderr := runIssueCLI(
				tmp, failingStore{newFakeStore(), call}, "",
				"create", "-R", "acme/widget", "--contract", contractPath,
				"--type", "task", "--title", "Add thing", "--body", validTaskBody,
				"--parent", "12", "--blocked-by", "5", "--field", "Priority=High", "--artifact", "design="+artifactPath,
			)
			requireExit(t, code, domain.ExitConfigError, stdout, stderr)
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}

func TestIssueCreateRefusesInvalidFlags(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, sampleIssueContractJSON)

	for name, tc := range map[string]struct {
		flags []string
		want  string
	}{
		"missing title":      {[]string{"--type", "task"}, "--title is required"},
		"two bodies":         {[]string{"--type", "task", "--title", "Add", "--body", "x", "--body-file", "y"}, "pass at most one of --body, --body-file, or --stdin"},
		"invalid blocker":    {[]string{"--type", "task", "--title", "Add", "--blocked-by", "x"}, `invalid issue number "x" in --blocked-by`},
		"field without name": {[]string{"--type", "task", "--title", "Add", "--field", "=High"}, `invalid --field "=High" (expected Name=Value)`},
		"artifact, no path":  {[]string{"--type", "task", "--title", "Add", "--artifact", "design"}, `invalid --artifact "design" (expected name=path)`},
	} {
		t.Run(name, func(t *testing.T) {
			store := newFakeStore()
			args := append([]string{"create", "-R", "acme/widget", "--contract", contractPath}, tc.flags...)
			code, stdout, stderr := runIssueCLI(tmp, store, "", args...)
			requireExit(t, code, domain.ExitConfigError, stdout, stderr)
			requireNothingCreated(t, store)
			if !strings.Contains(stderr, "gh-preflight issue create: "+tc.want) {
				t.Errorf("stderr = %q, want %q", stderr, tc.want)
			}
		})
	}
}

func TestIssueCreateChecksFieldsAgainstTheOrganization(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, sampleIssueContractJSON)
	orgFields := []domain.OrgIssueField{
		{ID: 501, Name: "Priority", Options: []domain.OrgIssueFieldOption{{ID: 601, Name: "High"}, {ID: 602, Name: "Low"}}},
		{ID: 502, Name: "Estimate"},
	}

	for name, tc := range map[string]struct {
		field     string
		orgFields []domain.OrgIssueField
		want      domain.IssueFieldValue
		wantIssue string
	}{
		"option by ID":              {field: "priority=602", orgFields: orgFields, want: domain.IssueFieldValue{FieldID: 501, FieldName: "Priority", OptionID: 602, Value: "Low"}},
		"field without options":     {field: "Estimate=3", orgFields: orgFields, want: domain.IssueFieldValue{FieldID: 502, FieldName: "Estimate", Value: "3"}},
		"no organization fields":    {field: "Priority=High", want: domain.IssueFieldValue{FieldName: "Priority", Value: "High"}},
		"unknown field":             {field: "Size=3", orgFields: orgFields, wantIssue: `Unknown org issue field "Size" (known: Estimate, Priority).`},
		"value that is no option":   {field: "Priority=Urgent", orgFields: orgFields, wantIssue: `Invalid value "Urgent" for issue field "Priority" (allowed: High, Low).`},
		"ID that belongs to no one": {field: "Priority=0", orgFields: orgFields, wantIssue: `Invalid value "0" for issue field "Priority" (allowed: High, Low).`},
	} {
		t.Run(name, func(t *testing.T) {
			store := newFakeStore()
			store.orgFields = tc.orgFields
			code, stdout, stderr := runIssueCLI(
				tmp, store, "",
				"create", "-R", "acme/widget", "--contract", contractPath,
				"--type", "task", "--title", "Add thing", "--body", validTaskBody, "--field", tc.field, "--json",
			)
			if tc.wantIssue != "" {
				requireExit(t, code, domain.ExitFindings, stdout, stderr)
				requireNothingCreated(t, store)
				rep := decodeReport[domain.IssueCreateReport](t, stdout)
				if len(rep.Diagnostics) != 1 || rep.Diagnostics[0].Message != tc.wantIssue {
					t.Errorf("diagnostics = %+v, want one with message %q", rep.Diagnostics, tc.wantIssue)
				}
				return
			}
			requireExit(t, code, domain.ExitOK, stdout, stderr)
			if got := store.fieldSets[101]; len(got) != 1 || got[0] != tc.want {
				t.Errorf("fields = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestIssueTreeNamesTheItemAndTheStepThatFailed(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, sampleIssueContractJSON)
	writeFile(t, filepath.Join(tmp, "spec.md"), "# Spec\n")
	planPath := filepath.Join(tmp, "plan.yaml")
	writeFile(t, planPath, `items:
  - id: only
    type: task
    title: Add thing
    parent: "#7"
    sections: { context: "x", acceptance: "y" }
    fields: { Priority: High }
    artifacts: { spec: spec.md }
`)

	for call, want := range map[string]string{
		"CreateIssue":         `create item "only": store refused`,
		"LinkSubIssue":        `link item "only" (#101) under parent #7: store refused`,
		"SetIssueFieldValues": `set fields on item "only" (#101): store refused`,
		"AttachArtifact":      `attach artifact "spec" on item "only" (#101): store refused`,
	} {
		t.Run(call, func(t *testing.T) {
			code, stdout, stderr := runIssueCLI(
				tmp, failingStore{newFakeStore(), call}, "",
				"tree", "-R", "acme/widget", "-f", planPath, "--contract", contractPath,
			)
			requireExit(t, code, domain.ExitConfigError, stdout, stderr)
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}

func TestIssueTreeReportsEveryFindingWithItsItem(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, sampleIssueContractJSON)

	for name, tc := range map[string]struct {
		plan string
		want []string
	}{
		"title and artifact of one item": {
			plan: `items:
  - id: one
    type: task
    title: "fix: thing"
    sections: { context: "x", acceptance: "y" }
    artifacts: { spec: missing.md }
`,
			want: []string{"one: " + issue.RuleArtifactMissing, "one: " + issue.RuleTitleConventionalPrefix},
		},
		"unknown blocker and content of an unordered plan": {
			plan: `items:
  - id: one
    type: task
    title: Add thing
    blocked_by: [nobody, one]
    sections: { context: "x" }
`,
			want: []string{": " + issue.RuleSelfReference, ": " + issue.RuleUnknownReference, "one: " + issue.RuleSectionMissing},
		},
	} {
		t.Run(name, func(t *testing.T) {
			planPath := filepath.Join(tmp, "plan.yaml")
			writeFile(t, planPath, tc.plan)
			store := newFakeStore()
			code, stdout, stderr := runIssueCLI(tmp, store, "", "tree", "-R", "acme/widget", "-f", planPath, "--contract", contractPath, "--json")
			requireExit(t, code, domain.ExitFindings, stdout, stderr)
			requireNothingCreated(t, store)
			rep := decodeReport[domain.IssueTreeReport](t, stdout)
			var got []string
			for _, diag := range rep.Diagnostics {
				got = append(got, diag.File+": "+diag.Rule)
			}
			slices.Sort(got)
			if slices.Sort(tc.want); !slices.Equal(got, tc.want) {
				t.Errorf("findings = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIssueTreeFindsTheCycleBehindItemsWithoutOne(t *testing.T) {
	plan := domain.IssueTreePlan{Items: []domain.IssueTreeItem{
		{ID: "top", BlockedBy: []string{"left", "right"}},
		{ID: "left", BlockedBy: []string{"base"}},
		{ID: "right", BlockedBy: []string{"base", "loop-a"}},
		{ID: "base"},
		{ID: "loop-a", BlockedBy: []string{"loop-b"}},
		{ID: "loop-b", BlockedBy: []string{"loop-a"}},
	}}
	_, diags := issue.BuildTreePlan(plan)
	if len(diags) != 1 || diags[0].Rule != issue.RuleDependencyCycle || !strings.Contains(diags[0].Message, "loop-a -> loop-b -> loop-a") {
		t.Fatalf("diagnostics = %+v, want the cycle loop-a -> loop-b -> loop-a", diags)
	}

	plan.Items[5].BlockedBy = nil
	if ordered, diags := issue.BuildTreePlan(plan); len(diags) != 0 || len(ordered.Order) != 6 {
		t.Fatalf("order = %v, diagnostics = %+v, want six items without findings", ordered.Order, diags)
	}
}
