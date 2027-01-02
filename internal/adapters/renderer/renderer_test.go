package renderer_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestRenderDescribeTextAndJSON(t *testing.T) {
	r := renderer.New()
	enabledTrue := true
	enabledFalse := false
	lowWater := 1
	highWater := 3

	report := domain.DescribeReport{
		SchemaVersion: domain.SchemaVersionOutput,
		RepoRoot:      "/workspace/demo",
		ConfigSources: []string{"automation.json", ".github/PULL_REQUEST_TEMPLATE.md"},
		Contract: domain.PullRequestContract{
			Title: domain.TitleContract{
				Mode:          domain.TitleModeEnforce,
				AllowedTypes:  []string{"feat", "fix"},
				RequireScope:  true,
				AcceptsRevert: false,
				Source:        "automation.json",
			},
			Body: domain.BodyContract{
				RequiredSections:  []string{"Summary", "Verification"},
				OptionalSections:  []string{"Follow-ups"},
				BriefingMaxLines:  40,
				ClosingKeywords:   []string{"Closes"},
				NonClosingMarkers: []string{"Refs"},
				NoIssueMarkers:    []string{"No related issue"},
				IssueRefPattern:   "#\\d+",
				LinkageMode:       domain.LinkModeEnforce,
				TemplateSource:    ".github/PULL_REQUEST_TEMPLATE.md",
			},
			Lifecycle: domain.LifecycleContract{
				Draft:            domain.DraftPolicyRefuse,
				HoldLabel:        "needs-human",
				EnforceHoldLabel: true,
				DoNotMergeLabel:  "do-not-merge",
			},
		},
		Automation: &domain.AutomationConfig{
			Present: true,
			Source:  "automation.json",
			Checks: &domain.AutomationChecksPolicy{
				PrePrCommand:        "go test ./...",
				AffectedTestCommand: "go test ./internal/...",
				Languages:           []string{"go", "yaml"},
			},
			WorkTracking: &domain.WorkTrackingPolicy{
				Provider:    "github-issues",
				StatusField: "Work status",
				Project:     "org/1",
			},
			WorkAdmission: &domain.WorkAdmissionPolicy{
				LowWater:   &lowWater,
				HighWater:  &highWater,
				BypassTags: []string{"urgent"},
			},
			Stages: map[string]domain.StagePolicy{
				"checks":      {Enabled: &enabledTrue},
				"spec-verify": {Enabled: &enabledFalse, Mode: "off"},
			},
			Capabilities: map[string]domain.CapabilityPolicy{
				"run-checks": {Enabled: &enabledTrue, AllowedEffects: []string{"read-only"}},
				"disabled":   {Enabled: &enabledFalse},
			},
		},
		PRContractPolicy:    "/policy/pr.json",
		CheckPolicies:       map[string]string{"zizmor": "/policy/zizmor.yaml"},
		IssueBodyContract:   "/policy/issue-body.json",
		IssueFieldsContract: "/policy/issue-fields.json",
		Providers: []domain.ProviderDescriptor{
			{
				ID:       "actionlint",
				Summary:  "Lints workflows",
				Profiles: []domain.Profile{domain.ProfileFast, domain.ProfileFull},
				Commands: []string{"describe", "check"},
				Surfaces: []string{"workflows"},
			},
			{
				ID:       "ext-trusted",
				Summary:  "Trusted ext",
				Profiles: []domain.Profile{domain.ProfileFull},
				External: true,
				Trusted:  true,
			},
			{
				ID:       "ext-untrusted",
				Summary:  "Untrusted ext",
				Profiles: []domain.Profile{domain.ProfileFull},
				External: true,
				Trusted:  false,
			},
		},
	}

	var buf bytes.Buffer
	if err := r.RenderDescribe(&buf, report, false); err != nil {
		t.Fatalf("RenderDescribe(text) error: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"Repository: /workspace/demo",
		"Config sources: automation.json, .github/PULL_REQUEST_TEMPLATE.md",
		`types: feat, fix (scope: required, Revert "..." disallowed)`,
		"required sections: ## Summary, ## Verification",
		"optional sections: ## Follow-ups",
		"briefing target: <=40 lines",
		"Automation (source: automation.json):",
		"prePrCommand: go test ./...",
		"workTracking: provider=github-issues, statusField=Work status, project=org/1",
		"workAdmission: enabled=true, lowWater=1, highWater=3, bypassTags=urgent",
		"- checks: enabled",
		"- spec-verify: disabled (mode=off)",
		"- run-checks: enabled (effects: read-only)",
		"- disabled: disabled (effects: automation's default)",
		"PR contract policy: /policy/pr.json",
		"zizmor: /policy/zizmor.yaml",
		"body: /policy/issue-body.json",
		"fields: /policy/issue-fields.json",
		"- actionlint [profiles: fast,full]: Lints workflows",
		"- ext-trusted [profiles: full, external/trusted]: Trusted ext",
		"- ext-untrusted [profiles: full, external/UNTRUSTED]: Untrusted ext",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("RenderDescribe(text) missing %q in:\n%s", want, out)
		}
	}

	var jsonBuf bytes.Buffer
	if err := r.RenderDescribe(&jsonBuf, report, true); err != nil {
		t.Fatalf("RenderDescribe(json) error: %v", err)
	}
	var decoded domain.DescribeReport
	if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil {
		t.Fatalf("RenderDescribe(json) invalid JSON: %v", err)
	}
	if decoded.RepoRoot != report.RepoRoot || len(decoded.Providers) != 3 {
		t.Fatalf("unexpected decoded DescribeReport: %+v", decoded)
	}
}

func TestRenderPRCheckAndScaffold(t *testing.T) {
	r := renderer.New()

	var okBuf bytes.Buffer
	if err := r.RenderPRCheck(&okBuf, domain.PullRequestCheckReport{OK: true}, false); err != nil {
		t.Fatalf("RenderPRCheck(ok) error: %v", err)
	}
	if okBuf.String() != "gh-preflight pr: ok (0 findings)\n" {
		t.Fatalf("unexpected ok output: %q", okBuf.String())
	}

	report := domain.PullRequestCheckReport{
		SchemaVersion: domain.SchemaVersionOutput,
		OK:            false,
		Diagnostics: []domain.Diagnostic{
			{
				CheckID:     "pr-title",
				Rule:        "conventional-commits",
				Severity:    domain.SeverityError,
				File:        "TITLE",
				Line:        1,
				Message:     "invalid title",
				Remediation: "use feat: ...",
			},
		},
	}
	var failBuf bytes.Buffer
	if err := r.RenderPRCheck(&failBuf, report, false); err != nil {
		t.Fatalf("RenderPRCheck(fail) error: %v", err)
	}
	if !strings.Contains(failBuf.String(), "[error] TITLE:1 pr-title/conventional-commits: invalid title") ||
		!strings.Contains(failBuf.String(), "    fix: use feat: ...") {
		t.Fatalf("unexpected fail output:\n%s", failBuf.String())
	}

	var scaffoldBuf bytes.Buffer
	scaffold := domain.PullRequestScaffoldReport{Body: "## Summary\n\n"}
	if err := r.RenderPRScaffold(&scaffoldBuf, scaffold, false); err != nil {
		t.Fatalf("RenderPRScaffold(text) error: %v", err)
	}
	if scaffoldBuf.String() != scaffold.Body {
		t.Fatalf("unexpected scaffold output: %q", scaffoldBuf.String())
	}
	scaffoldBuf.Reset()
	if err := r.RenderPRScaffold(&scaffoldBuf, scaffold, true); err != nil {
		t.Fatalf("RenderPRScaffold(json) error: %v", err)
	}
	if !strings.Contains(scaffoldBuf.String(), `"body": "## Summary\n\n"`) {
		t.Fatalf("unexpected scaffold JSON: %s", scaffoldBuf.String())
	}
}

func TestRenderCheckSummary(t *testing.T) {
	warnings := []domain.Diagnostic{
		{CheckID: "zizmor", Rule: "unpinned", Severity: domain.SeverityWarning, File: "ci.yml", Line: 7, Message: "pin the action", Remediation: "use a full commit"},
		{CheckID: "yamllint", Severity: domain.SeverityWarning, File: "ci.yml", Line: 9, Message: "line too long"},
		{CheckID: "code-style", Severity: domain.SeverityInfo, Message: "consider a shorter name"},
	}
	const header = "(profile=full, changed files (base: origin/main), files=3, total=420ms/3000ms)\n"
	const warningLines = "  [warning] ci.yml:7 zizmor/unpinned: pin the action\n" +
		"    fix: use a full commit\n" +
		"  [warning] ci.yml:9 yamllint: line too long\n" +
		"  [info] code-style: consider a shorter name\n"
	passed := domain.CheckResult{CheckID: "actionlint", Status: domain.StatusPassed, MatchedFiles: 1, DurationMs: 50}
	failed := domain.CheckResult{CheckID: "typos", Status: domain.StatusFailed, DurationMs: 90}
	skipped := domain.CheckResult{CheckID: "shellcheck", Status: domain.StatusSkipped, Reason: "no matching files"}
	unverified := domain.CheckResult{CheckID: "slow", Status: domain.StatusUnverified, Reason: "timed out", Remediation: "run again"}

	for _, tc := range []struct {
		name    string
		results []domain.CheckResult
		errors  []domain.Diagnostic
		want    string
	}{
		{
			name:    "a failed check prints its errors last",
			results: []domain.CheckResult{passed, skipped, unverified, failed},
			errors: []domain.Diagnostic{
				{CheckID: "typos", Rule: "spelling", Severity: domain.SeverityError, File: "a.md", Line: 4, Column: 2, Message: "bad spelling", Remediation: "correct the word"},
			},
			want: "gh-preflight check: 1 passed, 1 skipped, 2 warning(s), 1 info (for the full list, repeat the command with --json)\n" +
				"  [unverified] slow (timed out)\n" +
				"    fix: run again\n" +
				"\nErrors:\n" +
				"  [error] a.md:4:2 typos/spelling: bad spelling\n" +
				"    fix: correct the word\n" +
				"gh-preflight check: failed " + header,
		},
		{
			name:    "a passed check prints its warnings",
			results: []domain.CheckResult{passed, skipped},
			want: "gh-preflight check: ok " + header +
				"  [pass] actionlint (1 files, 50ms)\n" +
				"  [skip] shellcheck (no matching files)\n" +
				"\nDiagnostics:\n" + warningLines,
		},
		{
			name:    "an unverified check without errors prints its warnings",
			results: []domain.CheckResult{passed, unverified},
			want: "gh-preflight check: unverified " + header +
				"  [pass] actionlint (1 files, 50ms)\n" +
				"  [unverified] slow (timed out)\n" +
				"    fix: run again\n" +
				"\nDiagnostics:\n" + warningLines,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			summary := domain.RunSummary{
				Profile:     domain.ProfileFull,
				ChangedOnly: true,
				BaseRef:     "origin/main",
				FileCount:   3,
				DurationMs:  420,
				BudgetMs:    3000,
				Results:     tc.results,
				Diagnostics: slices.Concat(tc.errors, warnings),
			}
			r := renderer.New()

			var text bytes.Buffer
			if err := r.RenderCheckSummary(&text, summary, false); err != nil {
				t.Fatalf("RenderCheckSummary(text) error: %v", err)
			}
			if text.String() != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", text.String(), tc.want)
			}

			requireSameJSON(t, r, summary)
		})
	}
}

func requireSameJSON(t *testing.T, r *renderer.Renderer, summary domain.RunSummary) {
	t.Helper()
	var raw bytes.Buffer
	if err := r.RenderCheckSummary(&raw, summary, true); err != nil {
		t.Fatalf("RenderCheckSummary(json) error: %v", err)
	}
	var decoded domain.RunSummary
	if err := json.Unmarshal(raw.Bytes(), &decoded); err != nil {
		t.Fatalf("RenderCheckSummary(json) invalid JSON: %v", err)
	}
	if !reflect.DeepEqual(decoded, summary) {
		t.Errorf("JSON changed the summary:\n got %+v\nwant %+v", decoded, summary)
	}
}

func TestRenderIssueCommands(t *testing.T) {
	r := renderer.New()

	var buf bytes.Buffer
	if err := r.RenderIssueValidate(&buf, domain.IssueValidateReport{Type: "Task"}, false); err != nil {
		t.Fatalf("RenderIssueValidate(ok) error: %v", err)
	}
	if buf.String() != "gh-preflight issue validate: ok (Task, 0 findings)\n" {
		t.Fatalf("unexpected validate output: %q", buf.String())
	}

	buf.Reset()
	createDryRun := domain.IssueCreateReport{
		OK:         true,
		DryRun:     true,
		Repo:       "owner/repo",
		Type:       "Task",
		NativeType: "Task",
		Title:      "Add renderer tests",
		Parent:     10,
		BlockedBy:  []int{11, 12},
		RelatesTo:  []domain.IssueRef{{Repo: "owner/repo", Number: 13}, {Repo: "other/repo", Number: 14}},
		Fields:     []domain.IssueFieldValue{{FieldName: "Work status", Value: "ready"}},
		Artifacts:  []domain.IssueArtifactSpec{{Name: "plan", Path: "docs/plan.md"}},
	}
	if err := r.RenderIssueCreate(&buf, createDryRun, false); err != nil {
		t.Fatalf("RenderIssueCreate(dry-run) error: %v", err)
	}
	for _, want := range []string{
		"gh-preflight issue create: dry-run ok (owner/repo, type=Task, nativeType=Task)",
		"  parent: #10",
		"  blocked-by: #11, #12",
		"  relates-to: owner/repo#13, other/repo#14",
		"  field: Work status=ready",
		"  artifact: plan=docs/plan.md",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("RenderIssueCreate missing %q in:\n%s", want, buf.String())
		}
	}

	buf.Reset()
	treeLive := domain.IssueTreeReport{
		OK:    true,
		Order: []string{"root", "child"},
		Items: map[string]domain.IssueTreeNodeResult{
			"root":  {Number: 1, URL: "https://example.invalid/1"},
			"child": {Number: 2, URL: "https://example.invalid/2"},
		},
	}
	if err := r.RenderIssueTree(&buf, treeLive, false); err != nil {
		t.Fatalf("RenderIssueTree(live) error: %v", err)
	}
	if !strings.Contains(buf.String(), "- root -> #1 (https://example.invalid/1)") ||
		!strings.Contains(buf.String(), "- child -> #2 (https://example.invalid/2)") {
		t.Fatalf("unexpected RenderIssueTree output:\n%s", buf.String())
	}
}

func TestRenderPeers(t *testing.T) {
	r := renderer.New()

	var buf bytes.Buffer
	peersReport := domain.PeersReport{
		SummaryLine:         "Peer overlap: FOUND (1 open PR)",
		ClaimLabel:          "session-owned",
		RecentWindowMinutes: 60,
		Workspaces: []domain.WorkspaceEntry{
			{Host: "local", Path: "/wt/a", Branch: "feat/x", DirtyCount: 1, Ahead: 2, Behind: 0, CurrentTarget: true},
		},
		OpenPRs: []domain.PeerPR{
			{Repo: "owner/repo", Number: 42, Title: "feat: demo", HeadRefName: "feat/demo", IsDraft: true, URL: "https://example.invalid/pr/42"},
		},
		ClaimedIssues: []domain.PeerIssue{
			{Repo: "owner/repo", Number: 9, Title: "Track work", URL: "https://example.invalid/issues/9"},
		},
		RecentBranches: []domain.RecentBranch{
			{Repo: "owner/repo", Name: "fix/bug", Author: "alice", CommittedDate: "2026-12-27T00:00:00Z"},
		},
		Unverified:   []domain.ProbeFailure{{Source: "remote", Reason: "timeout"}},
		Remediations: []string{"re-run with --no-remote"},
	}
	if err := r.RenderPeers(&buf, peersReport, false); err != nil {
		t.Fatalf("RenderPeers(text) error: %v", err)
	}
	peersOut := buf.String()
	for _, want := range []string{
		"Peer overlap: FOUND (1 open PR)\n",
		"  - [local] /wt/a (current) (branch=feat/x, dirty=1, ahead=2, behind=0)",
		"  - owner/repo#42 [draft] feat: demo (branch: feat/demo) https://example.invalid/pr/42",
		"Claimed Issues (session-owned):",
		"Recent Branches (<60m):",
		"  - remote: timeout",
		"  - fix: re-run with --no-remote",
	} {
		if !strings.Contains(peersOut, want) {
			t.Errorf("RenderPeers missing %q in:\n%s", want, peersOut)
		}
	}
}

func TestRenderDescribePrintsOnlyWhatIsSet(t *testing.T) {
	limit := 0
	disabled := false
	for name, tc := range map[string]struct {
		automation domain.AutomationConfig
		want       string
	}{
		"nothing set": {domain.AutomationConfig{}, ""},
		"empty policies": {
			domain.AutomationConfig{Checks: &domain.AutomationChecksPolicy{}, WorkTracking: &domain.WorkTrackingPolicy{}, WorkAdmission: &domain.WorkAdmissionPolicy{}},
			"  workAdmission: enabled=true\n",
		},
		"limits, stages and capabilities": {
			domain.AutomationConfig{
				WorkAdmission: &domain.WorkAdmissionPolicy{LowWater: &limit, HighWater: &limit, BypassTags: []string{"a", "b"}},
				Stages:        map[string]domain.StagePolicy{"b": {Enabled: &disabled, Mode: "off"}, "a": {}},
				Capabilities:  map[string]domain.CapabilityPolicy{"y": {AllowedEffects: []string{}}, "x": {}},
			},
			"  workAdmission: enabled=true, lowWater=0, highWater=0, bypassTags=a,b\n" +
				"  stages:\n    - a: default\n    - b: disabled (mode=off)\n" +
				"  capabilities:\n    - x: disabled (effects: automation's default)\n    - y: disabled (effects: (none))\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			tc.automation.Present, tc.automation.Source = true, "automation.json"
			var buf bytes.Buffer
			if err := renderer.New().RenderDescribe(&buf, domain.DescribeReport{Automation: &tc.automation}, false); err != nil {
				t.Fatal(err)
			}
			_, got, _ := strings.Cut(buf.String(), "Automation (source: automation.json):\n")
			if got != tc.want {
				t.Errorf("text:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestRenderPeersSkipsEmptySections(t *testing.T) {
	var buf bytes.Buffer
	report := domain.PeersReport{SummaryLine: "Peer overlap: none", Workspaces: []domain.WorkspaceEntry{{Host: "local", Path: "/wt", Branch: "main", Error: "gone"}}}
	if err := renderer.New().RenderPeers(&buf, report, false); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "Peer overlap: none\nWorktrees:\n  - [local] /wt (branch=main, dirty=0, error=gone)\n"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
}
