package issue_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/issue"
)

const sampleIssueContractJSON = `{
  "schemaVersion": 1,
  "headingLevels": [2, 3],
  "emptyAnswer": "_No response_",
  "types": {
    "bug": {
      "nativeType": "Bug",
      "labels": ["triage"],
      "fields": [
        { "id": "steps", "heading": "Steps to reproduce", "kind": "textarea", "required": true },
        { "id": "severity", "heading": "Severity", "kind": "dropdown", "required": true, "options": ["low", "medium", "high", "critical"] },
        { "id": "notes", "heading": "Notes", "kind": "textarea", "required": false }
      ]
    },
    "task": {
      "nativeType": "Task",
      "labels": [],
      "fields": [
        { "id": "context", "heading": "Context", "kind": "textarea", "required": true },
        { "id": "acceptance", "heading": "Acceptance criteria", "kind": "textarea", "required": true }
      ]
    }
  }
}`

type staticDescriber struct {
	cfg domain.PreflightConfig
}

func (s staticDescriber) Load(_ string) (domain.PreflightConfig, error) {
	return s.cfg, nil
}

type fakeSlugResolver struct {
	slug string
}

func (f fakeSlugResolver) ResolveSlug(_ context.Context, _ string) (string, error) {
	return f.slug, nil
}

type fakeWorkItemStore struct {
	nextNumber         int
	nextID             int64
	created            []domain.CreateIssueRequest
	subIssueLinks      [][2]int64 // [parentNumber, childID]
	blockedByLinks     [][2]int64 // [issueNumber, blockerID]
	orgFields          []domain.OrgIssueField
	fieldSets          map[int][]domain.IssueFieldValue
	artifacts          map[int][]domain.IssueArtifactSpec
	externalIssues     map[int]domain.CreatedIssue
	artifactSupportErr error
	lastOrgHost        string
	lastOrgName        string
}

func newFakeStore() *fakeWorkItemStore {
	return &fakeWorkItemStore{
		nextNumber:     100,
		nextID:         10000,
		fieldSets:      make(map[int][]domain.IssueFieldValue),
		artifacts:      make(map[int][]domain.IssueArtifactSpec),
		externalIssues: make(map[int]domain.CreatedIssue),
	}
}

func (s *fakeWorkItemStore) CreateIssue(_ context.Context, req domain.CreateIssueRequest) (domain.CreatedIssue, error) {
	s.nextNumber++
	s.nextID++
	s.created = append(s.created, req)
	return domain.CreatedIssue{
		ID:     s.nextID,
		Number: s.nextNumber,
		URL:    fmt.Sprintf("https://github.com/%s/issues/%d", req.Repo, s.nextNumber),
	}, nil
}

func (s *fakeWorkItemStore) GetIssue(_ context.Context, repo string, number int) (domain.CreatedIssue, error) {
	if ext, ok := s.externalIssues[number]; ok {
		return ext, nil
	}
	return domain.CreatedIssue{
		ID:     int64(number) * 1000,
		Number: number,
		URL:    fmt.Sprintf("https://github.com/%s/issues/%d", repo, number),
	}, nil
}

func (s *fakeWorkItemStore) LinkSubIssue(_ context.Context, _ string, parentNumber int, subIssueID int64) error {
	s.subIssueLinks = append(s.subIssueLinks, [2]int64{int64(parentNumber), subIssueID})
	return nil
}

func (s *fakeWorkItemStore) LinkBlockedBy(_ context.Context, _ string, issueNumber int, blockerIssueID int64) error {
	s.blockedByLinks = append(s.blockedByLinks, [2]int64{int64(issueNumber), blockerIssueID})
	return nil
}

func (s *fakeWorkItemStore) ListOrgIssueFields(_ context.Context, host string, org string) ([]domain.OrgIssueField, error) {
	s.lastOrgHost = host
	s.lastOrgName = org
	return s.orgFields, nil
}

func (s *fakeWorkItemStore) CheckArtifactSupport(_ context.Context) error {
	return s.artifactSupportErr
}

func (s *fakeWorkItemStore) SetIssueFieldValues(_ context.Context, _ string, issueNumber int, values []domain.IssueFieldValue) error {
	s.fieldSets[issueNumber] = append(s.fieldSets[issueNumber], values...)
	return nil
}

func (s *fakeWorkItemStore) AttachArtifact(_ context.Context, _ string, issueNumber int, artifact domain.IssueArtifactSpec) error {
	s.artifacts[issueNumber] = append(s.artifacts[issueNumber], artifact)
	return nil
}

func writeContractFile(t *testing.T, dir string, content string) string {
	t.Helper()
	p := filepath.Join(dir, "issue-contract.json")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestIssueValidateTableDriven(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, sampleIssueContractJSON)

	tests := []struct {
		name      string
		args      []string
		stdin     string
		wantExit  int
		wantRules []string
	}{
		{
			name:     "valid bug with level-3 heading and fenced code",
			args:     []string{"validate", "--contract", contractPath, "--type", "bug", "--title", "Fix cache invalidation race", "--body-file", "-", "--json"},
			stdin:    "### Steps to reproduce\n\n```md\n## Severity\ninvalid-inside-fence\n```\nRun test.\n\n## Severity\n\nhigh\n",
			wantExit: domain.ExitOK,
		},
		{
			name:      "rejects conventional commit prefix in title",
			args:      []string{"validate", "--contract", contractPath, "--type", "task", "--title", "feat(cli): add thing", "--body-file", "-", "--json"},
			stdin:     "## Context\n\nNeeded.\n\n## Acceptance criteria\n\n- [ ] Passes\n",
			wantExit:  domain.ExitFindings,
			wantRules: []string{issue.RuleTitleConventionalPrefix},
		},
		{
			name:      "rejects missing section, empty answer, and invalid dropdown",
			args:      []string{"validate", "--contract", contractPath, "--type", "bug", "--title", "Handle null pointer", "--body-file", "-", "--json"},
			stdin:     "## Steps to reproduce\n\n_No response_\n\n## Severity\n\nurgent\n",
			wantExit:  domain.ExitFindings,
			wantRules: []string{issue.RuleSectionEmpty, issue.RuleDropdownInvalidOption},
		},
		{
			name:      "ignores heading inside HTML comment",
			args:      []string{"validate", "--contract", contractPath, "--type", "task", "--title", "Add telemetry check", "--body-file", "-", "--json"},
			stdin:     "<!-- ## Context\nhidden\n-->\n## Acceptance criteria\n\n- [ ] Done\n",
			wantExit:  domain.ExitFindings,
			wantRules: []string{issue.RuleSectionMissing},
		},
		{
			name:     "unknown issue type exits config error",
			args:     []string{"validate", "--contract", contractPath, "--type", "epic", "--title", "Ship release"},
			wantExit: domain.ExitConfigError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := issue.RunCLI(context.Background(), tc.args, issue.CommandDeps{
				Describer: staticDescriber{cfg: domain.PreflightConfig{}},
				Renderer:  renderer.New(),
				Stdin:     strings.NewReader(tc.stdin),
				Stdout:    &stdout,
				Stderr:    &stderr,
				WorkDir:   tmp,
			})
			if code != tc.wantExit {
				t.Fatalf("exit=%d, want %d; stdout=%s stderr=%s", code, tc.wantExit, stdout.String(), stderr.String())
			}
			if len(tc.wantRules) > 0 {
				var rep domain.IssueValidateReport
				if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
					t.Fatalf("invalid validate JSON: %v\nraw=%s", err, stdout.String())
				}
				foundRules := make(map[string]bool)
				for _, d := range rep.Diagnostics {
					foundRules[d.Rule] = true
				}
				for _, want := range tc.wantRules {
					if !foundRules[want] {
						t.Fatalf("missing rule %q in diagnostics: %+v", want, rep.Diagnostics)
					}
				}
			}
		})
	}
}

func TestIssueValidateRespectsTitlePolicyAllowConventional(t *testing.T) {
	tmp := t.TempDir()
	allowConvContract := `{
  "schemaVersion": 1,
  "titlePolicy": {
    "forbidConventionalPrefix": false,
    "forbiddenPrefixes": ["[WIP]"]
  },
  "types": {
    "task": {
      "fields": [
        { "id": "context", "heading": "Context", "kind": "textarea", "required": true }
      ]
    }
  }
}`
	contractPath := writeContractFile(t, tmp, allowConvContract)

	var stdout, stderr bytes.Buffer
	code := issue.RunCLI(context.Background(), []string{
		"validate", "--contract", contractPath, "--type", "task",
		"--title", "chore: tidy scripts", "--body", "## Context\n\nCleanup.",
	}, issue.CommandDeps{
		Renderer: renderer.New(),
		Stdin:    strings.NewReader(""),
		Stdout:   &stdout,
		Stderr:   &stderr,
		WorkDir:  tmp,
	})
	if code != domain.ExitOK {
		t.Fatalf("expected ExitOK when forbidConventionalPrefix=false, got %d stderr=%s", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = issue.RunCLI(context.Background(), []string{
		"validate", "--contract", contractPath, "--type", "task",
		"--title", "[WIP] Add thing", "--body", "## Context\n\nCleanup.", "--json",
	}, issue.CommandDeps{
		Renderer: renderer.New(),
		Stdin:    strings.NewReader(""),
		Stdout:   &stdout,
		Stderr:   &stderr,
		WorkDir:  tmp,
	})
	if code != domain.ExitFindings || !strings.Contains(stdout.String(), issue.RuleTitleForbiddenPrefix) {
		t.Fatalf("expected forbidden prefix finding, code=%d stdout=%s", code, stdout.String())
	}
}

func TestIssueCreateFailsFastBeforeCallingStore(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, sampleIssueContractJSON)
	store := newFakeStore()
	var stdout, stderr bytes.Buffer

	code := issue.RunCLI(context.Background(), []string{
		"create", "-R", "acme/widget", "--contract", contractPath,
		"--type", "task", "--title", "feat: invalid prefix",
		"--body", "## Context\n\nMissing acceptance criteria.",
		"--artifact", "plan=" + filepath.Join(tmp, "missing.md"),
	}, issue.CommandDeps{
		Describer: staticDescriber{cfg: domain.PreflightConfig{}},
		Store:     store,
		Renderer:  renderer.New(),
		Stdin:     strings.NewReader(""),
		Stdout:    &stdout,
		Stderr:    &stderr,
		WorkDir:   tmp,
	})
	if code != domain.ExitFindings {
		t.Fatalf("expected ExitFindings, got %d; stderr=%s", code, stderr.String())
	}
	if len(store.created) != 0 {
		t.Fatalf("WorkItemStore.CreateIssue MUST NOT be called when preflight fails")
	}
	for _, want := range []string{issue.RuleTitleConventionalPrefix, issue.RuleSectionMissing, issue.RuleArtifactMissing} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("expected %q in stderr:\n%s", want, stderr.String())
		}
	}
}

func TestIssueCreateDryRunAndLiveExecution(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, sampleIssueContractJSON)
	artifactPath := filepath.Join(tmp, "design.md")
	if err := os.WriteFile(artifactPath, []byte("# Design\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := newFakeStore()
	store.orgFields = []domain.OrgIssueField{
		{
			ID:       501,
			Name:     "Priority",
			DataType: "single_select",
			Options: []domain.OrgIssueFieldOption{
				{ID: 601, Name: "High"},
				{ID: 602, Name: "Low"},
			},
		},
	}

	validBody := "## Context\n\nNeed atomic validation.\n\n## Acceptance criteria\n\n- [ ] Unit tests pass\n"

	// Dry-run must not mutate store.
	var stdout, stderr bytes.Buffer
	code := issue.RunCLI(context.Background(), []string{
		"create", "-R", "acme/widget", "--contract", contractPath,
		"--type", "task", "--title", "Add issue preflight command",
		"--body", validBody,
		"--parent", "12",
		"--blocked-by", "5,6",
		"--artifact", "design=" + artifactPath,
		"--dry-run", "--json",
	}, issue.CommandDeps{
		Describer: staticDescriber{cfg: domain.PreflightConfig{}},
		Store:     store,
		Renderer:  renderer.New(),
		Stdin:     strings.NewReader(""),
		Stdout:    &stdout,
		Stderr:    &stderr,
		WorkDir:   tmp,
	})
	if code != domain.ExitOK {
		t.Fatalf("dry-run exit=%d stderr=%s", code, stderr.String())
	}
	if len(store.created) != 0 {
		t.Fatalf("dry-run must not call CreateIssue")
	}

	// Live create executes all ports in order.
	stdout.Reset()
	stderr.Reset()
	code = issue.RunCLI(context.Background(), []string{
		"create", "-R", "acme/widget", "--contract", contractPath,
		"--type", "task", "--title", "Add issue preflight command",
		"--body", validBody,
		"--field", "Priority=high",
		"--parent", "12",
		"--blocked-by", "5,6",
		"--artifact", "design=" + artifactPath,
		"--json",
	}, issue.CommandDeps{
		Describer: staticDescriber{cfg: domain.PreflightConfig{}},
		Store:     store,
		Renderer:  renderer.New(),
		Stdin:     strings.NewReader(""),
		Stdout:    &stdout,
		Stderr:    &stderr,
		WorkDir:   tmp,
	})
	if code != domain.ExitOK {
		t.Fatalf("live create exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	assertCreatedIssue(t, store, artifactPath)

	var rep domain.IssueCreateReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("invalid create JSON: %v", err)
	}
	if !rep.OK || rep.Number != 101 || rep.URL != "https://github.com/acme/widget/issues/101" {
		t.Fatalf("unexpected create report: %+v", rep)
	}
}

func assertCreatedIssue(t *testing.T, store *fakeWorkItemStore, artifactPath string) {
	t.Helper()
	if len(store.created) != 1 || store.created[0].NativeType != "Task" {
		t.Fatalf("unexpected created issues: %+v", store.created)
	}
	if len(store.subIssueLinks) != 1 || store.subIssueLinks[0] != [2]int64{12, 10001} {
		t.Fatalf("unexpected subIssueLinks: %+v", store.subIssueLinks)
	}
	if len(store.blockedByLinks) != 2 || store.blockedByLinks[0] != [2]int64{101, 5000} || store.blockedByLinks[1] != [2]int64{101, 6000} {
		t.Fatalf("unexpected blockedByLinks: %+v", store.blockedByLinks)
	}
	if got := store.fieldSets[101]; len(got) != 1 || got[0].FieldID != 501 || got[0].Value != "High" || got[0].OptionID != 601 {
		t.Fatalf("unexpected fieldSets: %+v", got)
	}
	if got := store.artifacts[101]; len(got) != 1 || got[0].Name != "design" || got[0].Path != artifactPath {
		t.Fatalf("unexpected artifacts: %+v", got)
	}
}

func TestIssueTreeTopologicalOrderAndExecution(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, sampleIssueContractJSON)
	specFile := filepath.Join(tmp, "spec.md")
	if err := os.WriteFile(specFile, []byte("# Spec\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Intentionally list child BEFORE parent and blocked BEFORE blocker to prove topological sort.
	planYAML := `items:
  - id: child-b
    type: task
    title: Implement consumer adapter
    parent: epic-root
    blocked_by: [child-a, "#42"]
    sections:
      context: Depends on child-a and external #42.
      acceptance: "- [ ] Adapter tests pass"
    fields:
      Priority: High
    artifacts:
      spec: spec.md
  - id: child-a
    type: task
    title: Define core interface
    parent: epic-root
    sections:
      Context: Core port interface.
      Acceptance criteria: "- [ ] Builds cleanly"
  - id: epic-root
    type: task
    title: Deliver modular pipeline
    body: |
      ## Context

      Top-level tracking issue.

      ## Acceptance criteria

      - [ ] All slices complete
`
	planPath := filepath.Join(tmp, "plan.yaml")
	if err := os.WriteFile(planPath, []byte(planYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	store := newFakeStore()
	store.orgFields = []domain.OrgIssueField{
		{
			ID:       501,
			Name:     "Priority",
			DataType: "single_select",
			Options:  []domain.OrgIssueFieldOption{{ID: 601, Name: "High"}},
		},
	}

	var stdout, stderr bytes.Buffer
	code := issue.RunCLI(context.Background(), []string{
		"tree", "-R", "acme/widget", "-f", planPath, "--contract", contractPath, "--json",
	}, issue.CommandDeps{
		Describer: staticDescriber{cfg: domain.PreflightConfig{}},
		Store:     store,
		Renderer:  renderer.New(),
		Stdin:     strings.NewReader(""),
		Stdout:    &stdout,
		Stderr:    &stderr,
		WorkDir:   tmp,
	})
	if code != domain.ExitOK {
		t.Fatalf("issue tree exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}

	var rep domain.IssueTreeReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("invalid tree JSON: %v", err)
	}
	wantOrder := []string{"epic-root", "child-a", "child-b"}
	if !reflect.DeepEqual(rep.Order, wantOrder) {
		t.Fatalf("Order = %v, want %v", rep.Order, wantOrder)
	}
	if rep.Items["epic-root"].Number != 101 || rep.Items["child-a"].Number != 102 || rep.Items["child-b"].Number != 103 {
		t.Fatalf("unexpected Items map: %+v", rep.Items)
	}
	// Verify sub-issue links: child-a (10002) and child-b (10003) under epic-root (#101).
	wantSubLinks := [][2]int64{{101, 10002}, {101, 10003}}
	if !reflect.DeepEqual(store.subIssueLinks, wantSubLinks) {
		t.Fatalf("subIssueLinks = %v, want %v", store.subIssueLinks, wantSubLinks)
	}
	// Verify blocked_by links on child-b (#103): child-a (10002) and external #42 (42000).
	wantBlocked := [][2]int64{{103, 10002}, {103, 42000}}
	if !reflect.DeepEqual(store.blockedByLinks, wantBlocked) {
		t.Fatalf("blockedByLinks = %v, want %v", store.blockedByLinks, wantBlocked)
	}
	if len(store.artifacts[103]) != 1 || store.artifacts[103][0].Path != specFile {
		t.Fatalf("expected artifact resolved relative to plan file, got %+v", store.artifacts[103])
	}
}

func TestIssueTreeRejectsCyclesAndContractViolationsAtomically(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, sampleIssueContractJSON)

	tests := []struct {
		name     string
		plan     string
		wantRule string
	}{
		{
			name: "blocked_by cycle rejected",
			plan: `items:
  - id: a
    type: task
    title: First task
    blocked_by: [b]
    sections: { context: "x", acceptance: "y" }
  - id: b
    type: task
    title: Second task
    blocked_by: [a]
    sections: { context: "x", acceptance: "y" }
`,
			wantRule: issue.RuleDependencyCycle,
		},
		{
			name: "parent cycle rejected",
			plan: `items:
  - id: a
    type: task
    title: First task
    parent: b
    sections: { context: "x", acceptance: "y" }
  - id: b
    type: task
    title: Second task
    parent: a
    sections: { context: "x", acceptance: "y" }
`,
			wantRule: issue.RuleDependencyCycle,
		},
		{
			name: "self-reference rejected",
			plan: `items:
  - id: a
    type: task
    title: Self task
    parent: a
    sections: { context: "x", acceptance: "y" }
`,
			wantRule: issue.RuleSelfReference,
		},
		{
			name: "unknown parent ref rejected",
			plan: `items:
  - id: a
    type: task
    title: Orphan task
    parent: does-not-exist
    sections: { context: "x", acceptance: "y" }
`,
			wantRule: issue.RuleUnknownReference,
		},
		{
			name: "single bad item aborts entire tree atomically",
			plan: `{
  "items": [
    { "id": "good", "type": "task", "title": "Valid item", "sections": { "context": "ok", "acceptance": "ok" } },
    { "id": "bad", "type": "task", "title": "Valid title", "sections": { "context": "missing acceptance" } }
  ]
}`,
			wantRule: issue.RuleSectionMissing,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			planPath := filepath.Join(tmp, strings.ReplaceAll(tc.name, " ", "_")+".yaml")
			if err := os.WriteFile(planPath, []byte(tc.plan), 0o600); err != nil {
				t.Fatal(err)
			}
			store := newFakeStore()
			var stdout, stderr bytes.Buffer
			code := issue.RunCLI(context.Background(), []string{
				"tree", "-R", "acme/widget", "-f", planPath, "--contract", contractPath, "--json",
			}, issue.CommandDeps{
				Describer:    staticDescriber{cfg: domain.PreflightConfig{}},
				SlugResolver: fakeSlugResolver{slug: "acme/widget"},
				Store:        store,
				Renderer:     renderer.New(),
				Stdin:        strings.NewReader(""),
				Stdout:       &stdout,
				Stderr:       &stderr,
				WorkDir:      tmp,
			})
			if code != domain.ExitFindings {
				t.Fatalf("exit=%d, want ExitFindings; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			if len(store.created) != 0 {
				t.Fatalf("expected ZERO issues created on validation failure, got %d", len(store.created))
			}
			if !strings.Contains(stdout.String(), tc.wantRule) {
				t.Fatalf("expected rule %q in JSON output:\n%s", tc.wantRule, stdout.String())
			}
		})
	}
}

func TestIssueCreatePreservesExplicitHostAndPreflightsArtifactSupport(t *testing.T) {
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, sampleIssueContractJSON)
	artFile := filepath.Join(tmp, "spec.md")
	if err := os.WriteFile(artFile, []byte("# Spec\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	validBody := "## Context\n\nDetails.\n\n## Acceptance criteria\n\n- [ ] Works\n"

	// 1. Explicit enterprise host is preserved end-to-end.
	store := newFakeStore()
	store.orgFields = []domain.OrgIssueField{
		{ID: 501, Name: "Priority", Options: []domain.OrgIssueFieldOption{{ID: 601, Name: "High"}}},
	}
	var stdout, stderr bytes.Buffer
	code := issue.RunCLI(context.Background(), []string{
		"create", "-R", "ghe.example/team/project", "--contract", contractPath,
		"--type", "task", "--title", "Add enterprise host support",
		"--body", validBody, "--field", "Priority=High", "--json",
	}, issue.CommandDeps{
		Describer: staticDescriber{cfg: domain.PreflightConfig{}},
		Store:     store,
		Renderer:  renderer.New(),
		Stdin:     strings.NewReader(""),
		Stdout:    &stdout,
		Stderr:    &stderr,
		WorkDir:   tmp,
	})
	if code != domain.ExitOK {
		t.Fatalf("enterprise host create exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	if len(store.created) != 1 || store.created[0].Repo != "ghe.example/team/project" {
		t.Fatalf("expected preserved host in CreateIssueRequest.Repo, got %+v", store.created)
	}
	if store.lastOrgHost != "ghe.example" || store.lastOrgName != "team" {
		t.Fatalf("expected ListOrgIssueFields(ghe.example, team), got (%q, %q)", store.lastOrgHost, store.lastOrgName)
	}

	// 2. Unsupported `gh issue artifact create` fails fast BEFORE creating any issue.
	storeFail := newFakeStore()
	storeFail.artifactSupportErr = errors.New("gh does not support issue artifact create")
	stdout.Reset()
	stderr.Reset()
	code = issue.RunCLI(context.Background(), []string{
		"create", "-R", "acme/widget", "--contract", contractPath,
		"--type", "task", "--title", "Attach artifact safely",
		"--body", validBody, "--artifact", "spec=" + artFile, "--json",
	}, issue.CommandDeps{
		Describer: staticDescriber{cfg: domain.PreflightConfig{}},
		Store:     storeFail,
		Renderer:  renderer.New(),
		Stdin:     strings.NewReader(""),
		Stdout:    &stdout,
		Stderr:    &stderr,
		WorkDir:   tmp,
	})
	if code != domain.ExitFindings {
		t.Fatalf("expected ExitFindings on unsupported artifact CLI, got %d stderr=%s", code, stderr.String())
	}
	if len(storeFail.created) != 0 {
		t.Fatalf("CreateIssue MUST NOT be called when artifact support check fails")
	}
	if !strings.Contains(stdout.String(), issue.RuleArtifactUnsupported) {
		t.Fatalf("expected %q in output:\n%s", issue.RuleArtifactUnsupported, stdout.String())
	}

	// 3. Same fail-fast check in `issue tree` prevents partial remote issues.
	planYAML := `items:
  - id: root
    type: task
    title: Parent task
    sections: { context: "x", acceptance: "y" }
  - id: child
    type: task
    title: Child with artifact
    parent: root
    sections: { context: "x", acceptance: "y" }
    artifacts:
      spec: spec.md
`
	planPath := filepath.Join(tmp, "art-tree.yaml")
	if err := os.WriteFile(planPath, []byte(planYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = issue.RunCLI(context.Background(), []string{
		"tree", "-R", "acme/widget", "-f", planPath, "--contract", contractPath, "--json",
	}, issue.CommandDeps{
		Describer: staticDescriber{cfg: domain.PreflightConfig{}},
		Store:     storeFail,
		Renderer:  renderer.New(),
		Stdin:     strings.NewReader(""),
		Stdout:    &stdout,
		Stderr:    &stderr,
		WorkDir:   tmp,
	})
	if code != domain.ExitFindings || len(storeFail.created) != 0 {
		t.Fatalf("expected tree fail-fast with 0 issues created, code=%d created=%d", code, len(storeFail.created))
	}
	if !strings.Contains(stdout.String(), issue.RuleArtifactUnsupported) {
		t.Fatalf("expected %q in tree JSON output:\n%s", issue.RuleArtifactUnsupported, stdout.String())
	}
}
