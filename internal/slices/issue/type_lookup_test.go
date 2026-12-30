package issue_test

import (
	"bytes"
	"context"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/quick"
	"unicode"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/issue"
)

const aliasTestContractJSON = `{
  "schemaVersion": 1,
  "headingLevels": [2, 3],
  "emptyAnswer": "_No response_",
  "types": {
    "bug": {
      "name": "Defect Report",
      "nativeType": "IssueBug",
      "labels": ["triage", "kind:defect"],
      "fields": [
        { "id": "steps", "heading": "Steps to reproduce", "kind": "textarea", "required": true },
        { "id": "severity", "heading": "Severity", "kind": "dropdown", "required": true, "options": ["low", "high"] }
      ]
    },
    "task": {
      "name": "Task",
      "nativeType": "Task",
      "labels": ["work-item"],
      "fields": [
        { "id": "context", "heading": "Context", "kind": "textarea", "required": true },
        { "id": "acceptance", "heading": "Acceptance criteria", "kind": "textarea", "required": true }
      ]
    }
  }
}`

const validBugBody = "## Steps to reproduce\n\nRun the command.\n\n## Severity\n\nhigh\n"
const validTaskBody = "## Context\n\nNeed alias lookup.\n\n## Acceptance criteria\n\n- [ ] Works across subcommands\n"

func runIssueCLI(workDir string, store domain.WorkItemStore, stdin string, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := issue.RunCLI(context.Background(), args, issue.CommandDeps{
		Describer: staticDescriber{cfg: domain.PreflightConfig{}},
		Store:     store,
		Renderer:  renderer.New(),
		Stdin:     strings.NewReader(stdin),
		Stdout:    &stdout,
		Stderr:    &stderr,
		WorkDir:   workDir,
	})
	return code, stdout.String(), stderr.String()
}

func TestIssueValidateResolvesKeyNameAndNativeTypeCaseInsensitively(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, aliasTestContractJSON)

	cases := []struct {
		name      string
		inputType string
		body      string
		wantType  string
	}{
		{name: "key lower", inputType: "bug", body: validBugBody, wantType: "bug"},
		{name: "key upper", inputType: "BUG", body: validBugBody, wantType: "bug"},
		{name: "key mixed", inputType: "BuG", body: validBugBody, wantType: "bug"},
		{name: "name exact", inputType: "Defect Report", body: validBugBody, wantType: "bug"},
		{name: "name lower", inputType: "defect report", body: validBugBody, wantType: "bug"},
		{name: "name upper", inputType: "DEFECT REPORT", body: validBugBody, wantType: "bug"},
		{name: "name mixed with spaces", inputType: "  dEfEcT rEpOrT  ", body: validBugBody, wantType: "bug"},
		{name: "nativeType exact", inputType: "IssueBug", body: validBugBody, wantType: "bug"},
		{name: "nativeType lower", inputType: "issuebug", body: validBugBody, wantType: "bug"},
		{name: "nativeType upper", inputType: "ISSUEBUG", body: validBugBody, wantType: "bug"},
		{name: "same-word type lower", inputType: "task", body: validTaskBody, wantType: "task"},
		{name: "same-word type title", inputType: "Task", body: validTaskBody, wantType: "task"},
		{name: "same-word type upper", inputType: "TASK", body: validTaskBody, wantType: "task"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runIssueCLI(
				tmp, nil, "",
				"validate", "--contract", contractPath,
				"--type", tc.inputType,
				"--title", "Fix issue lookup handling",
				"--body", tc.body,
				"--json",
			)
			if code != domain.ExitOK {
				t.Fatalf("exit=%d, want ExitOK; stdout=%s stderr=%s", code, stdout, stderr)
			}
			var rep domain.IssueValidateReport
			if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
				t.Fatalf("unmarshal validate report: %v\nraw=%s", err, stdout)
			}
			if !rep.OK || rep.Type != tc.wantType {
				t.Fatalf("report = %+v, want OK=true Type=%q", rep, tc.wantType)
			}
		})
	}

	t.Run("diagnostics report canonical type key for alias", func(t *testing.T) {
		code, stdout, stderr := runIssueCLI(
			tmp, nil, "",
			"validate", "--contract", contractPath,
			"--type", "DEFECT REPORT",
			"--title", "Handle missing sections",
			"--body", "## Steps to reproduce\n\n_No response_\n",
			"--json",
		)
		if code != domain.ExitFindings {
			t.Fatalf("exit=%d, want ExitFindings; stdout=%s stderr=%s", code, stdout, stderr)
		}
		var rep domain.IssueValidateReport
		if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
			t.Fatalf("unmarshal validate report: %v", err)
		}
		if rep.Type != "bug" {
			t.Fatalf("report.Type = %q, want %q", rep.Type, "bug")
		}
		if len(rep.Diagnostics) != 2 {
			t.Fatalf("diagnostics = %+v, want 2 (empty + missing)", rep.Diagnostics)
		}
		for _, diag := range rep.Diagnostics {
			if !strings.Contains(diag.Message, `for issue type "bug"`) {
				t.Errorf("diagnostic %q did not normalize type to canonical key \"bug\": %s", diag.Rule, diag.Message)
			}
		}
	})
}

type createAliasCase struct {
	name           string
	inputType      string
	body           string
	wantType       string
	wantNativeType string
	wantLabels     []string
}

func runCreateAndDecode(t *testing.T, workDir string, store domain.WorkItemStore, args ...string) domain.IssueCreateReport {
	t.Helper()
	code, stdout, stderr := runIssueCLI(workDir, store, "", args...)
	if code != domain.ExitOK {
		t.Fatalf("exit=%d, want ExitOK; stdout=%s stderr=%s", code, stdout, stderr)
	}
	var rep domain.IssueCreateReport
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("unmarshal create report: %v\nraw=%s", err, stdout)
	}
	return rep
}

func createAliasTestCases() []createAliasCase {
	return []createAliasCase{
		{
			name:           "key upper",
			inputType:      "BUG",
			body:           validBugBody,
			wantType:       "bug",
			wantNativeType: "IssueBug",
			wantLabels:     []string{"triage", "kind:defect", "urgent"},
		},
		{
			name:           "name mixed",
			inputType:      "dEfEcT rEpOrT",
			body:           validBugBody,
			wantType:       "bug",
			wantNativeType: "IssueBug",
			wantLabels:     []string{"triage", "kind:defect", "urgent"},
		},
		{
			name:           "nativeType lower",
			inputType:      "issuebug",
			body:           validBugBody,
			wantType:       "bug",
			wantNativeType: "IssueBug",
			wantLabels:     []string{"triage", "kind:defect", "urgent"},
		},
		{
			name:           "task upper",
			inputType:      "TASK",
			body:           validTaskBody,
			wantType:       "task",
			wantNativeType: "Task",
			wantLabels:     []string{"work-item", "urgent"},
		},
	}
}

func TestIssueCreateDryRunResolvesAliasesToCanonicalTypeAndNativeType(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, aliasTestContractJSON)

	for _, tc := range createAliasTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeStore()
			rep := runCreateAndDecode(
				t, tmp, store,
				"create", "-R", "acme/widget", "--contract", contractPath,
				"--type", tc.inputType,
				"--title", "Resolve issue type aliases",
				"--body", tc.body,
				"--label", "urgent",
				"--dry-run", "--json",
			)
			if len(store.created) != 0 {
				t.Fatalf("dry-run created %d issues, want 0", len(store.created))
			}
			if !rep.OK || rep.Type != tc.wantType || rep.NativeType != tc.wantNativeType {
				t.Fatalf("dry-run report = %+v, want OK=true Type=%q NativeType=%q", rep, tc.wantType, tc.wantNativeType)
			}
		})
	}
}

func TestIssueCreateLivePreservesNativeTypeAndLabelsAcrossAliases(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, aliasTestContractJSON)

	for _, tc := range createAliasTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeStore()
			rep := runCreateAndDecode(
				t, tmp, store,
				"create", "-R", "acme/widget", "--contract", contractPath,
				"--type", tc.inputType,
				"--title", "Resolve issue type aliases",
				"--body", tc.body,
				"--label", "urgent",
				"--json",
			)
			if !rep.OK || rep.Type != tc.wantType || rep.NativeType != tc.wantNativeType {
				t.Fatalf("live report = %+v, want OK=true Type=%q NativeType=%q", rep, tc.wantType, tc.wantNativeType)
			}
			if len(store.created) != 1 {
				t.Fatalf("created count = %d, want 1", len(store.created))
			}
			got := store.created[0]
			if got.NativeType != tc.wantNativeType {
				t.Errorf("created.NativeType = %q, want %q", got.NativeType, tc.wantNativeType)
			}
			if !slices.Equal(got.Labels, tc.wantLabels) {
				t.Errorf("created.Labels = %v, want %v", got.Labels, tc.wantLabels)
			}
		})
	}
}

type expectedCreatedTreeItem struct {
	nativeType string
	labels     []string
	headings   []string
}

func assertCreatedTreeItems(t *testing.T, got []domain.CreateIssueRequest, want []expectedCreatedTreeItem) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("created count = %d, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].NativeType != w.nativeType {
			t.Errorf("created[%d].NativeType = %q, want %q", i, got[i].NativeType, w.nativeType)
		}
		if !slices.Equal(got[i].Labels, w.labels) {
			t.Errorf("created[%d].Labels = %v, want %v", i, got[i].Labels, w.labels)
		}
		for _, heading := range w.headings {
			if !strings.Contains(got[i].Body, heading) {
				t.Errorf("created[%d].Body missing rendered heading %q:\n%s", i, heading, got[i].Body)
			}
		}
	}
}

func TestIssueTreeResolvesAliasesAndPreservesSectionsNativeTypeAndLabels(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, aliasTestContractJSON)

	planYAML := `items:
  - id: root-task
    type: TASK
    title: Coordinate alias rollout
    labels: [release]
    sections:
      context: Root tracking task resolved by uppercase key.
      acceptance: "- [ ] Sub-items created"
  - id: bug-by-name
    type: defect report
    title: Fix lookup by name
    parent: root-task
    sections:
      steps: Pass lowercase name alias in plan.
      severity: high
  - id: bug-by-native
    type: ISSUEBUG
    title: Fix lookup by native type
    parent: root-task
    blocked_by: [bug-by-name]
    labels: [extra]
    sections:
      steps: Pass uppercase nativeType alias in plan.
      severity: low
`
	planPath := filepath.Join(tmp, "alias-plan.yaml")
	if err := os.WriteFile(planPath, []byte(planYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	store := newFakeStore()
	code, stdout, stderr := runIssueCLI(
		tmp, store, "",
		"tree", "-R", "acme/widget", "-f", planPath, "--contract", contractPath, "--json",
	)
	if code != domain.ExitOK {
		t.Fatalf("tree exit=%d, want ExitOK; stdout=%s stderr=%s", code, stdout, stderr)
	}

	var rep domain.IssueTreeReport
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("unmarshal tree report: %v", err)
	}
	wantOrder := []string{"root-task", "bug-by-name", "bug-by-native"}
	if !slices.Equal(rep.Order, wantOrder) {
		t.Fatalf("Order = %v, want %v", rep.Order, wantOrder)
	}

	assertCreatedTreeItems(t, store.created, []expectedCreatedTreeItem{
		{
			nativeType: "Task",
			labels:     []string{"work-item", "release"},
			headings:   []string{"## Context", "## Acceptance criteria"},
		},
		{
			nativeType: "IssueBug",
			labels:     []string{"triage", "kind:defect"},
			headings:   []string{"## Steps to reproduce", "## Severity"},
		},
		{
			nativeType: "IssueBug",
			labels:     []string{"triage", "kind:defect", "extra"},
			headings:   []string{"## Steps to reproduce", "## Severity"},
		},
	})
}

func TestIssueTreeAliasMissingSectionCitesCanonicalKey(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, aliasTestContractJSON)

	badPlanPath := filepath.Join(tmp, "alias-missing-section.yaml")
	badPlanYAML := `items:
  - id: bad-bug
    type: DEFECT REPORT
    title: Report missing severity
    sections:
      steps: Only steps provided.
`
	if err := os.WriteFile(badPlanPath, []byte(badPlanYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	badStore := newFakeStore()
	code, stdout, stderr := runIssueCLI(
		tmp, badStore, "",
		"tree", "-R", "acme/widget", "-f", badPlanPath, "--contract", contractPath, "--json",
	)
	if code != domain.ExitFindings {
		t.Fatalf("exit=%d, want ExitFindings; stdout=%s stderr=%s", code, stdout, stderr)
	}
	if len(badStore.created) != 0 {
		t.Fatalf("expected 0 created issues, got %d", len(badStore.created))
	}
	var badRep domain.IssueTreeReport
	if err := json.Unmarshal([]byte(stdout), &badRep); err != nil {
		t.Fatalf("unmarshal tree report: %v", err)
	}
	if len(badRep.Diagnostics) != 1 || badRep.Diagnostics[0].Rule != issue.RuleSectionMissing {
		t.Fatalf("diagnostics = %+v, want single %s", badRep.Diagnostics, issue.RuleSectionMissing)
	}
	if !strings.Contains(badRep.Diagnostics[0].Message, `for issue type "bug"`) {
		t.Errorf("diagnostic message = %q, want canonical key \"bug\"", badRep.Diagnostics[0].Message)
	}
}

func TestUnknownIssueTypeListsCanonicalKeysAcrossCommands(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, aliasTestContractJSON)

	t.Run("validate", func(t *testing.T) {
		code, _, stderr := runIssueCLI(
			tmp, nil, "",
			"validate", "--contract", contractPath,
			"--type", "epic", "--title", "Ship release",
		)
		if code != domain.ExitConfigError {
			t.Fatalf("exit=%d, want ExitConfigError; stderr=%s", code, stderr)
		}
		if !strings.Contains(stderr, `unknown issue type "epic"; expected one of: bug, task`) {
			t.Fatalf("stderr = %q, want canonical expected list", stderr)
		}
		if strings.Contains(stderr, "Defect Report") || strings.Contains(stderr, "IssueBug") {
			t.Errorf("stderr should list canonical keys only, got: %s", stderr)
		}
	})

	t.Run("create", func(t *testing.T) {
		store := newFakeStore()
		code, _, stderr := runIssueCLI(
			tmp, store, "",
			"create", "-R", "acme/widget", "--contract", contractPath,
			"--type", "epic", "--title", "Ship release", "--body", validTaskBody,
		)
		if code != domain.ExitConfigError {
			t.Fatalf("exit=%d, want ExitConfigError; stderr=%s", code, stderr)
		}
		if len(store.created) != 0 {
			t.Fatalf("expected 0 created issues, got %d", len(store.created))
		}
		if !strings.Contains(stderr, `unknown issue type "epic"; expected one of: bug, task`) {
			t.Fatalf("stderr = %q, want canonical expected list", stderr)
		}
	})

	t.Run("tree", func(t *testing.T) {
		planPath := filepath.Join(tmp, "unknown-type.yaml")
		planYAML := `items:
  - id: bad-item
    type: epic
    title: Unknown issue type item
    sections:
      context: Context text.
`
		if err := os.WriteFile(planPath, []byte(planYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		store := newFakeStore()
		code, stdout, stderr := runIssueCLI(
			tmp, store, "",
			"tree", "-R", "acme/widget", "-f", planPath, "--contract", contractPath, "--json",
		)
		if code != domain.ExitFindings {
			t.Fatalf("exit=%d, want ExitFindings; stdout=%s stderr=%s", code, stdout, stderr)
		}
		if len(store.created) != 0 {
			t.Fatalf("expected 0 created issues, got %d", len(store.created))
		}
		var rep domain.IssueTreeReport
		if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
			t.Fatalf("unmarshal tree report: %v", err)
		}
		if len(rep.Diagnostics) != 1 || rep.Diagnostics[0].Rule != issue.RuleUnknownIssueType {
			t.Fatalf("diagnostics = %+v, want single %s", rep.Diagnostics, issue.RuleUnknownIssueType)
		}
		if !strings.Contains(rep.Diagnostics[0].Message, "expected one of: bug, task") {
			t.Errorf("diagnostic message = %q, want canonical expected list", rep.Diagnostics[0].Message)
		}
	})
}

func TestAmbiguousIssueTypeContractsAreRefused(t *testing.T) {
	const oneField = `"fields": [{ "id": "ctx", "heading": "Context", "kind": "textarea", "required": true }]`

	refusalCases := map[string]struct {
		contractJSON string
		wantContains []string
	}{
		"keys differing only by case": {
			contractJSON: `{ "types": {
				"Task": { ` + oneField + ` },
				"task": { ` + oneField + ` }
			} }`,
			wantContains: []string{"ambiguous issue type", `"Task"`, `"task"`},
		},
		"key collides with other type name": {
			contractJSON: `{ "types": {
				"bug": { "name": "Defect", ` + oneField + ` },
				"defect": { "name": "Other", ` + oneField + ` }
			} }`,
			wantContains: []string{"ambiguous issue type", `"bug"`, `"defect"`},
		},
		"key collides with other type nativeType": {
			contractJSON: `{ "types": {
				"bug": { "nativeType": "Task", ` + oneField + ` },
				"task": { "nativeType": "Work", ` + oneField + ` }
			} }`,
			wantContains: []string{"ambiguous issue type", `"bug"`, `"task"`},
		},
		"name collides with other type name": {
			contractJSON: `{ "types": {
				"alpha": { "name": "Work Item", ` + oneField + ` },
				"beta": { "name": "work item", ` + oneField + ` }
			} }`,
			wantContains: []string{"ambiguous issue type", `"alpha"`, `"beta"`},
		},
		"name collides with other type nativeType": {
			contractJSON: `{ "types": {
				"alpha": { "name": "Incident", ` + oneField + ` },
				"beta": { "nativeType": "INCIDENT", ` + oneField + ` }
			} }`,
			wantContains: []string{"ambiguous issue type", `"alpha"`, `"beta"`},
		},
		"nativeType collides with other type nativeType": {
			contractJSON: `{ "types": {
				"bug": { "nativeType": "Bug", ` + oneField + ` },
				"regression": { "nativeType": "bug", ` + oneField + ` }
			} }`,
			wantContains: []string{"ambiguous issue type", `"bug"`, `"regression"`},
		},
		"empty key": {
			contractJSON: `{ "types": {
				"": { ` + oneField + ` }
			} }`,
			wantContains: []string{"issue type key must not be empty"},
		},
		"whitespace-only key": {
			contractJSON: `{ "types": {
				"   ": { ` + oneField + ` }
			} }`,
			wantContains: []string{"issue type key must not be empty"},
		},
	}

	for name, tc := range refusalCases {
		t.Run(name, func(t *testing.T) {
			_, err := loadContract(t, []byte(tc.contractJSON))
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			for _, want := range tc.wantContains {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want substring %q", err.Error(), want)
				}
			}
		})
	}

	t.Run("positive control allows same type reusing word across key name and nativeType", func(t *testing.T) {
		contract, err := loadContract(t, []byte(`{ "types": {
			"task": { "name": "Task", "nativeType": "TASK", `+oneField+` }
		} }`))
		if err != nil {
			t.Fatalf("unexpected load error: %v", err)
		}
		for _, token := range []string{"task", "Task", "TASK"} {
			diags := mustValidate(t, contract, token, "## Context\n\nFilled.\n")
			if len(diags) != 0 {
				t.Errorf("token %q produced unexpected diagnostics: %+v", token, diags)
			}
		}
	})

	t.Run("CLI subcommands exit config error on ambiguous contract", func(t *testing.T) {
		tmp := t.TempDir()
		ambiguousJSON := `{ "types": {
			"alpha": { "nativeType": "Shared", ` + oneField + ` },
			"beta": { "nativeType": "shared", ` + oneField + ` }
		} }`
		contractPath := writeContractFile(t, tmp, ambiguousJSON)
		planPath := filepath.Join(tmp, "plan.yaml")
		if err := os.WriteFile(planPath, []byte("items:\n  - id: one\n    type: alpha\n    title: Valid title\n    sections:\n      ctx: ok\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		subcommands := []struct {
			name string
			args []string
		}{
			{
				name: "validate",
				args: []string{"validate", "--contract", contractPath, "--type", "alpha", "--title", "Check ambiguity", "--body", "## Context\n\nok\n"},
			},
			{
				name: "create",
				args: []string{"create", "-R", "acme/widget", "--contract", contractPath, "--type", "alpha", "--title", "Check ambiguity", "--body", "## Context\n\nok\n"},
			},
			{
				name: "tree",
				args: []string{"tree", "-R", "acme/widget", "-f", planPath, "--contract", contractPath},
			},
		}

		for _, sc := range subcommands {
			t.Run(sc.name, func(t *testing.T) {
				store := newFakeStore()
				code, _, stderr := runIssueCLI(tmp, store, "", sc.args...)
				if code != domain.ExitConfigError {
					t.Fatalf("exit=%d, want ExitConfigError; stderr=%s", code, stderr)
				}
				if len(store.created) != 0 {
					t.Fatalf("expected 0 created issues, got %d", len(store.created))
				}
				if !strings.Contains(stderr, "ambiguous issue type") {
					t.Errorf("stderr = %q, want ambiguous issue type error", stderr)
				}
			})
		}
	})

	t.Run("direct ValidateIssue fails closed on unvalidated ambiguous contract", func(t *testing.T) {
		unvalidated := domain.IssueBodyContract{
			Types: map[string]domain.IssueTypeSpec{
				"bug": {
					NativeType: "SharedType",
					Fields:     []domain.IssueFieldSpec{{ID: "ctx", Heading: "Context", Required: true}},
				},
				"defect": {
					NativeType: "sharedtype",
					Fields:     []domain.IssueFieldSpec{{ID: "ctx", Heading: "Context", Required: true}},
				},
			},
		}
		_, err := issue.ValidateIssue("bug", "Fix thing", true, "## Context\n\nFilled.\n", unvalidated)
		if err == nil || !strings.Contains(err.Error(), "ambiguous issue type") {
			t.Fatalf("err = %v, want ambiguous issue type error", err)
		}
	})
}

type aliasPropertyCase struct {
	contract    domain.IssueBodyContract
	rawJSON     []byte
	queries     []aliasQuery
	unknownTok  string
	bodyPerType map[string]string
}

type aliasQuery struct {
	canonicalKey string
	source       string
	rawToken     string
}

func perturbCaseAndSpaces(r *rand.Rand, s string) string {
	var b strings.Builder
	for _, ch := range s {
		if r.Intn(2) == 0 {
			b.WriteRune(unicode.ToUpper(ch))
		} else {
			b.WriteRune(unicode.ToLower(ch))
		}
	}
	padLeft := pick(r, "", " ", "\t")
	padRight := pick(r, "", " ", "  ")
	return padLeft + b.String() + padRight
}

func optionalToken(r *rand.Rand, pool []string, upper bool) string {
	if r.Intn(4) == 0 {
		return ""
	}
	word := pick(r, pool...)
	if r.Intn(2) != 0 {
		return word
	}
	if upper {
		return strings.ToUpper(word)
	}
	return strings.ToUpper(word[:1]) + word[1:]
}

func buildRandomAliasTypes(r *rand.Rand) ([]string, map[string]domain.IssueTypeSpec, map[string]string) {
	pool := []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta", "eta", "theta"}
	if r.Intn(3) == 0 {
		pool = pool[:3]
	}

	typeCount := 1 + r.Intn(3)
	types := make(map[string]domain.IssueTypeSpec, typeCount)
	bodyPerType := make(map[string]string, typeCount)
	keys := make([]string, 0, typeCount)

	for i := 0; i < typeCount; i++ {
		key := pick(r, pool...)
		if r.Intn(2) == 0 {
			key = strings.TrimSpace(perturbCaseAndSpaces(r, key))
		}
		if _, exists := types[key]; exists {
			continue
		}
		heading := "Section " + string(rune('A'+i))
		types[key] = domain.IssueTypeSpec{
			Name:       optionalToken(r, pool, false),
			NativeType: optionalToken(r, pool, true),
			Fields: []domain.IssueFieldSpec{
				{ID: "sec", Heading: heading, Kind: "textarea", Required: true},
			},
		}
		if r.Intn(2) == 0 {
			bodyPerType[key] = "## " + heading + "\n\nFilled content.\n"
		} else {
			bodyPerType[key] = ""
		}
		keys = append(keys, key)
	}
	return keys, types, bodyPerType
}

func buildAliasQueries(r *rand.Rand, keys []string, types map[string]domain.IssueTypeSpec) []aliasQuery {
	var queries []aliasQuery
	for _, key := range keys {
		spec := types[key]
		queries = append(queries, aliasQuery{
			canonicalKey: key,
			source:       "key",
			rawToken:     perturbCaseAndSpaces(r, key),
		})
		foldedKey := strings.ToLower(strings.TrimSpace(key))
		foldedName := strings.ToLower(strings.TrimSpace(spec.Name))
		foldedNative := strings.ToLower(strings.TrimSpace(spec.NativeType))
		if foldedName != "" && foldedName != foldedKey {
			queries = append(queries, aliasQuery{
				canonicalKey: key,
				source:       "name",
				rawToken:     perturbCaseAndSpaces(r, spec.Name),
			})
		}
		if foldedNative != "" && foldedNative != foldedKey && foldedNative != foldedName {
			queries = append(queries, aliasQuery{
				canonicalKey: key,
				source:       "nativeType",
				rawToken:     perturbCaseAndSpaces(r, spec.NativeType),
			})
		}
	}
	return queries
}

func (aliasPropertyCase) Generate(r *rand.Rand, _ int) reflect.Value {
	keys, types, bodyPerType := buildRandomAliasTypes(r)
	contract := domain.IssueBodyContract{
		SchemaVersion: 1,
		Types:         types,
	}
	rawJSON, err := json.Marshal(contract)
	if err != nil {
		panic(err)
	}

	return reflect.ValueOf(aliasPropertyCase{
		contract:    contract,
		rawJSON:     rawJSON,
		queries:     buildAliasQueries(r, keys, types),
		unknownTok:  "unmatched-type-token",
		bodyPerType: bodyPerType,
	})
}

func contractHasAmbiguityOrBlankKey(c domain.IssueBodyContract) bool {
	ownerByFolded := make(map[string]string)
	for key, spec := range c.Types {
		if strings.TrimSpace(key) == "" {
			return true
		}
		for _, cand := range []string{key, spec.Name, spec.NativeType} {
			folded := strings.ToLower(strings.TrimSpace(cand))
			if folded == "" {
				continue
			}
			if owner, exists := ownerByFolded[folded]; exists && owner != key {
				return true
			}
			ownerByFolded[folded] = key
		}
	}
	return false
}

func TestIssueTypeAliasLookupProperties(t *testing.T) {
	seen := map[string]bool{}

	property := func(c aliasPropertyCase) bool {
		wantAmbiguous := contractHasAmbiguityOrBlankKey(c.contract)
		loaded, loadErr := loadContract(t, c.rawJSON)

		if wantAmbiguous {
			seen["ambiguous"] = true
			return loadErr != nil
		}
		if loadErr != nil {
			t.Logf("unexpected load error for unambiguous contract: %v", loadErr)
			return false
		}

		for _, q := range c.queries {
			body := c.bodyPerType[q.canonicalKey]
			wantDiags, wantErr := issue.ValidateIssue(q.canonicalKey, "", false, body, loaded)
			gotDiags, gotErr := issue.ValidateIssue(q.rawToken, "", false, body, loaded)
			if wantErr != nil || gotErr != nil {
				t.Logf("validate error: canonical=%v alias(%s=%q)=%v", wantErr, q.source, q.rawToken, gotErr)
				return false
			}
			if !slices.Equal(gotDiags, wantDiags) {
				t.Logf("diagnostics mismatch for %s %q -> %q: got=%+v want=%+v", q.source, q.rawToken, q.canonicalKey, gotDiags, wantDiags)
				return false
			}
			seen[q.source] = true
		}

		_, unkErr := issue.ValidateIssue(c.unknownTok, "", false, "", loaded)
		if unkErr == nil {
			return false
		}
		sortedKeys := make([]string, 0, len(loaded.Types))
		for k := range loaded.Types {
			sortedKeys = append(sortedKeys, k)
		}
		slices.Sort(sortedKeys)
		wantList := "expected one of: " + strings.Join(sortedKeys, ", ")
		if !strings.Contains(unkErr.Error(), wantList) {
			t.Logf("unknown error %q missing %q", unkErr.Error(), wantList)
			return false
		}
		seen["unknown"] = true
		return true
	}

	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
	for _, bucket := range []string{"key", "name", "nativeType", "ambiguous", "unknown"} {
		if !seen[bucket] {
			t.Errorf("property generator never exercised %q", bucket)
		}
	}
}
