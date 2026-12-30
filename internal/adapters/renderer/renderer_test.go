package renderer_test

import (
	"bytes"
	"encoding/json"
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
		DispatchBindings: map[string]domain.DispatchBinding{
			"audit": {Workflow: "on-ad-hoc-agent.yml", Provider: "actions"},
		},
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
		"- audit -> on-ad-hoc-agent.yml (provider: actions)",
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
	r := renderer.New()
	summary := domain.RunSummary{
		SchemaVersion: domain.SchemaVersionOutput,
		OK:            false,
		Profile:       domain.ProfileFull,
		ChangedOnly:   true,
		BaseRef:       "origin/main",
		FileCount:     3,
		DurationMs:    420,
		BudgetMs:      3000,
		Results: []domain.CheckResult{
			{CheckID: "actionlint", Status: domain.StatusPassed, MatchedFiles: 1, DurationMs: 50},
			{CheckID: "typos", Status: domain.StatusFailed, DurationMs: 90, Diagnostics: []domain.Diagnostic{{CheckID: "typos", Severity: domain.SeverityError, File: "README.md", Line: 4, Message: "bad spelling"}}},
			{CheckID: "shellcheck", Status: domain.StatusSkipped, Reason: "no matching files"},
		},
		Diagnostics: []domain.Diagnostic{
			{CheckID: "typos", Severity: domain.SeverityError, File: "README.md", Line: 4, Message: "bad spelling"},
			{CheckID: "json-syntax", Severity: domain.SeverityError, File: "a.json", Line: 2, Column: 5, Message: "bad value"},
		},
	}

	var buf bytes.Buffer
	if err := r.RenderCheckSummary(&buf, summary, false); err != nil {
		t.Fatalf("RenderCheckSummary(text) error: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"gh-preflight check: failed (profile=full, changed files (base: origin/main), files=3, total=420ms/3000ms)",
		"  [pass] actionlint (1 files, 50ms)",
		"  [fail] typos (1 finding(s), 90ms)",
		"  [skip] shellcheck (no matching files)",
		"\nDiagnostics:\n",
		"  [error] README.md:4 typos: bad spelling",
		"  [error] a.json:2:5 json-syntax: bad value",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("RenderCheckSummary missing %q in:\n%s", want, out)
		}
	}

	buf.Reset()
	if err := r.RenderCheckSummary(&buf, summary, true); err != nil {
		t.Fatalf("RenderCheckSummary(json) error: %v", err)
	}
	if !strings.Contains(buf.String(), `"baseRef": "origin/main"`) {
		t.Fatalf("unexpected summary JSON: %s", buf.String())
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

func TestRenderDispatchAndPeers(t *testing.T) {
	r := renderer.New()

	var buf bytes.Buffer
	dispatchReport := domain.DispatchReport{
		OK:           true,
		DryRun:       true,
		Workflow:     "on-ad-hoc-agent.yml",
		Repo:         "owner/repo",
		Ref:          "main",
		Mode:         "readonly",
		Inputs:       map[string]string{"b": "2", "a": "1"},
		Watch:        true,
		WatchTimeout: "15m",
	}
	if err := r.RenderDispatch(&buf, dispatchReport, false); err != nil {
		t.Fatalf("RenderDispatch(dry-run) error: %v", err)
	}
	out := buf.String()
	idxA := strings.Index(out, "  input a=1\n")
	idxB := strings.Index(out, "  input b=2\n")
	if idxA == -1 || idxB == -1 || idxA >= idxB {
		t.Fatalf("expected deterministic sorted inputs in RenderDispatch:\n%s", out)
	}
	if !strings.Contains(out, "  watch: enabled (timeout=15m)") {
		t.Fatalf("missing watch timeout in:\n%s", out)
	}

	buf.Reset()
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

func TestRenderDispatchText(t *testing.T) {
	for name, tc := range map[string]struct {
		report domain.DispatchReport
		want   string
	}{
		"dry run with an interval": {
			domain.DispatchReport{OK: true, DryRun: true, Workflow: "worker.yml", Watch: true, WatchTimeout: "15m0s", WatchInterval: "1m30s"},
			"gh-preflight dispatch: dry-run ok (workflow=worker.yml)\n  watch: enabled (timeout=15m0s, interval=1m30s)\n",
		},
		"completed run": {
			domain.DispatchReport{OK: true, Workflow: "worker.yml", Repo: "o/one", Ref: "main", Mode: "readonly", Inputs: map[string]string{"empty": ""}, RunURL: "https://example.invalid/1", Watch: true, WatchStatus: "completed", WatchConclusion: "success", DurationMs: 5},
			"gh-preflight dispatch: dispatched (workflow=worker.yml, repo=o/one, ref=main, mode=readonly)\n  input empty=\n  run: https://example.invalid/1\n  watch: status=completed, conclusion=success, duration=5ms\n",
		},
		"failed run": {
			domain.DispatchReport{Workflow: "worker.yml", RunURL: "https://example.invalid/1", Watch: true, WatchStatus: "completed", WatchConclusion: "failure", Diagnostics: []domain.Diagnostic{{CheckID: "dispatch-preflight", Rule: "watch-run-failed", Severity: domain.SeverityError, Message: "failed"}}},
			"gh-preflight dispatch: 1 finding(s)\n  run: https://example.invalid/1\n  watch: status=completed, conclusion=failure\n  [error] dispatch-preflight/watch-run-failed: failed\n",
		},
		"refused": {
			domain.DispatchReport{Workflow: "worker.yml", Diagnostics: []domain.Diagnostic{{CheckID: "dispatch-preflight", Severity: domain.SeverityError, Message: "refused"}}},
			"gh-preflight dispatch: 1 finding(s)\n  [error] dispatch-preflight: refused\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := renderer.New().RenderDispatch(&buf, tc.report, false); err != nil {
				t.Fatal(err)
			}
			if got := buf.String(); got != tc.want {
				t.Errorf("text:\n%s\nwant:\n%s", got, tc.want)
			}
		})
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
