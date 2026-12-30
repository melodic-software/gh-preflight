package dispatch_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/dispatch"
)

const sampleWorkflowYAML = `name: Run Task Worker

on:
  workflow_dispatch:
    inputs:
      capability:
        description: Capability to execute
        required: false
        type: choice
        options:
          - code-audit
          - doc-check
          - custom
      mode:
        description: Execution mode
        required: false
        type: choice
        options: [readonly, draft-pr, pr]
        default: readonly
      hold:
        description: Apply hold label
        required: false
        type: boolean
        default: false
      task_instructions:
        description: Task instructions
        required: false
        type: string
        default: ""
      issue_artifact_ref:
        description: Issue artifact reference
        required: false
        type: string
        default: ""
      context_repos:
        description: Context repositories
        required: false
        type: string
        default: ""
      context_repo_ids:
        description: Context repository numeric IDs
        required: false
        type: string
        default: ""
      prefetch_urls:
        description: Prefetch URLs
        required: false
        type: string
        default: ""
      exclude_paths:
        description: Excluded globs
        required: false
        type: string
        default: ""
      base_branch:
        description: Target base branch
        required: false
        type: string
        default: main

jobs:
  run:
    runs-on: ubuntu-latest
    steps: []
`

type fakeDispatcher struct {
	remoteFiles      map[string]string
	repoMeta         map[string]domain.RepositoryMetadata
	repoMetaErr      map[string]error
	repoMetaCalls    []string
	readCalls        []string
	readRefs         []string
	readRepos        []string
	dispatched       []domain.WorkflowDispatchRequest
	watched          []domain.WatchRunRequest
	watchHadDeadline bool
	watchResult      domain.WatchRunResult
	watchErr         error
	runURL           string
}

func (f *fakeDispatcher) GetRepositoryMetadata(_ context.Context, repo string) (domain.RepositoryMetadata, error) {
	f.repoMetaCalls = append(f.repoMetaCalls, repo)
	if err, ok := f.repoMetaErr[repo]; ok {
		return domain.RepositoryMetadata{}, err
	}
	if meta, ok := f.repoMeta[repo]; ok {
		return meta, nil
	}
	return domain.RepositoryMetadata{}, os.ErrNotExist
}

func (f *fakeDispatcher) ReadRepoFile(_ context.Context, repo string, filePath string, ref string) ([]byte, bool, error) {
	f.readRepos = append(f.readRepos, repo)
	f.readCalls = append(f.readCalls, filePath)
	f.readRefs = append(f.readRefs, ref)
	if raw, ok := f.remoteFiles[filePath]; ok {
		return []byte(raw), true, nil
	}
	return nil, false, nil
}

func (f *fakeDispatcher) DispatchWorkflow(_ context.Context, req domain.WorkflowDispatchRequest) (domain.WorkflowDispatchResult, error) {
	f.dispatched = append(f.dispatched, req)
	return domain.WorkflowDispatchResult{
		Workflow: req.Workflow,
		Repo:     req.Repo,
		Ref:      req.Ref,
		RunURL:   f.runURL,
	}, nil
}

func (f *fakeDispatcher) WatchRun(ctx context.Context, req domain.WatchRunRequest) (domain.WatchRunResult, error) {
	_, f.watchHadDeadline = ctx.Deadline()
	f.watched = append(f.watched, req)
	if f.watchErr != nil {
		return f.watchResult, f.watchErr
	}
	res := f.watchResult
	if res.RunID == "" {
		res.RunID = req.RunID
	}
	if res.RunURL == "" {
		res.RunURL = req.RunURL
	}
	return res, nil
}

type fakeSlugResolver struct {
	slug string
}

func (f fakeSlugResolver) ResolveSlug(_ context.Context, _ string) (string, error) {
	return f.slug, nil
}

func TestParseWorkflowSchema(t *testing.T) {
	schema, err := dispatch.ParseWorkflowSchema([]byte(sampleWorkflowYAML), ".github/workflows/worker.yml")
	if err != nil {
		t.Fatalf("ParseWorkflowSchema error: %v", err)
	}
	if !schema.Dispatchable {
		t.Fatalf("expected Dispatchable=true")
	}
	if schema.Name != "Run Task Worker" {
		t.Fatalf("Name = %q", schema.Name)
	}
	modeSpec, ok := schema.Inputs["mode"]
	if !ok || modeSpec.Type != "choice" || len(modeSpec.Options) != 3 || !modeSpec.HasDefault || modeSpec.Default != "readonly" {
		t.Fatalf("unexpected mode input spec: %+v", modeSpec)
	}

	nonDispatch := `name: CI
on: [push, pull_request]
jobs: {}
`
	s2, err := dispatch.ParseWorkflowSchema([]byte(nonDispatch), ".github/workflows/ci.yml")
	if err != nil || s2.Dispatchable {
		t.Fatalf("expected non-dispatchable workflow, got (%+v, %v)", s2, err)
	}
}

func TestWorkflowIsDispatchableInEveryTriggerForm(t *testing.T) {
	for _, workflow := range []string{
		"on: workflow_dispatch",
		"on: [push, workflow_dispatch]",
		"on:\n  push:\n  workflow_dispatch:",
		"on:\n  workflow_dispatch:\n    inputs:",
	} {
		schema, err := dispatch.ParseWorkflowSchema([]byte(workflow), "worker.yml")
		if err != nil || !schema.Dispatchable || len(schema.Inputs) != 0 {
			t.Errorf("%q: got (%+v, %v), want a dispatchable workflow without inputs", workflow, schema, err)
		}
	}
	for _, workflow := range []string{"on: push", "on: [push, [workflow_dispatch]]", "name: none"} {
		if schema, err := dispatch.ParseWorkflowSchema([]byte(workflow), "worker.yml"); err != nil || schema.Dispatchable {
			t.Errorf("%q: got (%+v, %v), want a workflow that is not dispatchable", workflow, schema, err)
		}
	}
}

func TestValidateDispatchReportsEveryInvalidInput(t *testing.T) {
	enabled := true
	in := dispatch.ValidationInput{
		PolicyCapability: "worker",
		Automation: domain.AutomationConfig{Present: true, Capabilities: map[string]domain.CapabilityPolicy{
			"worker": {Enabled: &enabled, AllowedEffects: []string{domain.EffectReadOnly}},
		}},
		Mode:          "readonly",
		WorkflowFound: true,
		WorkflowPath:  "worker.yml",
		WorkflowSchema: domain.WorkflowSchema{Dispatchable: true, Inputs: map[string]domain.WorkflowInputSpec{
			"blank":     {Type: "string", Required: true},
			"defaulted": {Type: "string", Required: true, HasDefault: true},
			"flag":      {Type: "boolean"},
			"kind":      {Type: "choice", Options: []string{"a", "b"}},
			"missing":   {Type: "string", Required: true},
		}},
		RequestedInputs: map[string]string{"blank": " ", "flag": "yes", "kind": "c", "other": "1"},
	}
	var got []string
	for _, d := range dispatch.ValidateDispatch(in) {
		got = append(got, d.Message)
	}
	want := []string{
		`Boolean input "flag" received "yes" (expected "true" or "false").`,
		`Input "kind" value "c" is not allowed by workflow "worker.yml" (options: a, b).`,
		`Workflow "worker.yml" requires input "blank", which was not provided.`,
		`Workflow "worker.yml" requires input "missing", which was not provided.`,
		`Input "other" is not supported by workflow "worker.yml" (supported inputs: blank, defaulted, flag, kind, missing).`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("messages = %q, want %q", got, want)
	}

	in.PolicyCapability = "unknown"
	in.WorkflowSchema.Inputs = nil
	in.RequestedInputs = map[string]string{"other": "1"}
	got = nil
	for _, d := range dispatch.ValidateDispatch(in) {
		got = append(got, d.Message)
	}
	want = []string{
		`Capability "unknown" is not enabled in automation.json.`,
		`Input "other" is not supported by workflow "worker.yml" (supported inputs: (none)).`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("messages = %q, want %q", got, want)
	}
}

func TestDispatchFailsFastOnPolicyAndInputViolations(t *testing.T) {
	repoDir, loader := setupDispatchFixture(t, "")
	cli := dispatchCLI{loader: loader, repoDir: repoDir, slug: "acme/widget"}

	tests := []struct {
		name       string
		automation string
		args       []string
		wantRule   string
	}{
		{
			name: "disabled capability rejected",
			automation: `{
  "schemaVersion": 1,
  "capabilities": {
    "task-worker": { "enabled": false, "allowedEffects": ["read-only"] }
  }
}`,
			args:     []string{"--workflow", "worker.yml", "--capability", "task-worker", "--mode", "readonly", "--json"},
			wantRule: dispatch.RuleCapabilityDisabled,
		},
		{
			name: "missing branch-push and pull-request-write for draft-pr",
			automation: `{
  "schemaVersion": 1,
  "capabilities": {
    "task-worker": { "enabled": true, "allowedEffects": ["read-only"] }
  }
}`,
			args:     []string{"--workflow", "worker.yml", "--capability", "task-worker", "--mode", "draft-pr", "--json"},
			wantRule: dispatch.RuleEffectNotAllowed,
		},
		{
			name: "hold without label effect rejected",
			automation: `{
  "schemaVersion": 1,
  "capabilities": {
    "task-worker": { "enabled": true, "allowedEffects": ["read-only", "branch-push", "pull-request-write"] }
  }
}`,
			args:     []string{"--workflow", "worker.yml", "--capability", "task-worker", "--mode", "pr", "--hold", "--json"},
			wantRule: dispatch.RuleEffectNotAllowed,
		},
		{
			name: "disabled stage rejected",
			automation: `{
  "schemaVersion": 1,
  "stages": {
    "nightly-audit": { "enabled": false, "mode": "off" }
  },
  "capabilities": {
    "task-worker": { "enabled": true, "allowedEffects": ["read-only"] }
  }
}`,
			args:     []string{"--workflow", "worker.yml", "--capability", "task-worker", "--stage", "nightly-audit", "--mode", "readonly", "--json"},
			wantRule: dispatch.RuleStageDisabled,
		},
		{
			name: "unsupported workflow input rejected",
			automation: `{
  "schemaVersion": 1,
  "capabilities": {
    "task-worker": { "enabled": true, "allowedEffects": ["read-only"] }
  }
}`,
			args:     []string{"--workflow", "worker.yml", "--capability", "task-worker", "--input", "unknown_flag=1", "--json"},
			wantRule: dispatch.RuleUnsupportedWorkflowInput,
		},
		{
			name: "invalid choice option rejected",
			automation: `{
  "schemaVersion": 1,
  "capabilities": {
    "code-audit": { "enabled": true, "allowedEffects": ["read-only"] }
  }
}`,
			args:     []string{"--workflow", "worker.yml", "--capability", "code-audit", "--input", "capability=not-an-option", "--json"},
			wantRule: dispatch.RuleInvalidInputChoice,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(repoDir, "automation.json"), []byte(tc.automation), 0o600); err != nil {
				t.Fatal(err)
			}
			disp := &fakeDispatcher{}
			rep := cli.run(disp, tc.args...).report(t, domain.ExitFindings)
			if len(disp.dispatched) != 0 {
				t.Fatalf("DispatchWorkflow MUST NOT be called when validation fails")
			}
			if !slices.ContainsFunc(rep.Diagnostics, func(d domain.Diagnostic) bool { return d.Rule == tc.wantRule }) {
				t.Fatalf("expected rule %q in diagnostics: %+v", tc.wantRule, rep.Diagnostics)
			}
		})
	}
}

func TestDispatchRemoteTargetWithBindingsDryRunAndLive(t *testing.T) {
	cwdDir := t.TempDir()
	userDir := t.TempDir()
	instructionsPath := filepath.Join(cwdDir, "brief.txt")
	if err := os.WriteFile(instructionsPath, []byte("Audit error handling paths.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	userCfgPath := filepath.Join(userDir, "config.json")
	userCfg := `{
  "dispatchBindings": {
    "audit": {
      "provider": "actions",
      "workflow": "worker.yml",
      "capability": "task-worker",
      "defaultInputs": {
        "capability": "code-audit"
      },
      "inputMap": {
        "instructions": "task_instructions",
        "issue_artifact": "issue_artifact_ref"
      }
    }
  }
}`
	if err := os.WriteFile(userCfgPath, []byte(userCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := &configloader.Loader{
		UserConfigPath: userCfgPath,
		EnvLookup:      func(string) string { return "" },
	}
	disp := &fakeDispatcher{
		remoteFiles: map[string]string{
			"automation.json": `{
  "schemaVersion": 1,
  "capabilities": {
    "task-worker": {
      "enabled": true,
      "allowedEffects": ["read-only", "branch-push", "pull-request-write", "label"]
    }
  }
}`,
			".github/workflows/worker.yml": sampleWorkflowYAML,
		},
		repoMeta: map[string]domain.RepositoryMetadata{
			"acme/remote-service": {ID: 1001, Visibility: "private", Private: true},
			"acme/lib-a":          {ID: 2002, Visibility: "private", Private: true},
			"acme/lib-b":          {ID: 3003, Visibility: "public", Private: false},
		},
		runURL: "https://github.com/acme/remote-service/actions/runs/998877",
	}

	commonArgs := []string{
		"-R", "acme/remote-service",
		"--capability", "audit",
		"--mode", "draft-pr",
		"--hold",
		"--instructions-file", instructionsPath,
		"--issue-artifact", "#14:spec",
		"--context-repo", "acme/lib-a",
		"--context-repo", "acme/lib-b",
		"--prefetch-url", "https://example.com/docs",
		"--exclude-paths", "vendor/**",
		"--base-branch", "main",
		"--json",
	}

	var stdout, stderr bytes.Buffer
	code := dispatch.RunCLI(context.Background(), append(append([]string(nil), commonArgs...), "--dry-run"), dispatch.CommandDeps{
		Describer:       loader,
		RemoteDescriber: loader,
		SlugResolver:    fakeSlugResolver{slug: "acme/local-hub"},
		Dispatcher:      disp,
		Renderer:        renderer.New(),
		Stdin:           strings.NewReader(""),
		Stdout:          &stdout,
		Stderr:          &stderr,
		WorkDir:         cwdDir,
	})
	if code != domain.ExitOK {
		t.Fatalf("dry-run exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	if len(disp.dispatched) != 0 {
		t.Fatalf("dry-run must not call DispatchWorkflow")
	}

	stdout.Reset()
	stderr.Reset()
	code = dispatch.RunCLI(context.Background(), commonArgs, dispatch.CommandDeps{
		Describer:       loader,
		RemoteDescriber: loader,
		SlugResolver:    fakeSlugResolver{slug: "acme/local-hub"},
		Dispatcher:      disp,
		Renderer:        renderer.New(),
		Stdin:           strings.NewReader(""),
		Stdout:          &stdout,
		Stderr:          &stderr,
		WorkDir:         cwdDir,
	})
	if code != domain.ExitOK {
		t.Fatalf("live dispatch exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	if len(disp.dispatched) != 1 {
		t.Fatalf("expected 1 dispatch call, got %d", len(disp.dispatched))
	}
	req := disp.dispatched[0]
	if req.Repo != "acme/remote-service" || req.Workflow != "worker.yml" {
		t.Fatalf("unexpected dispatch target: %+v", req)
	}
	wantInputs := map[string]string{
		"capability":         "code-audit",
		"mode":               "draft-pr",
		"hold":               "true",
		"task_instructions":  "Audit error handling paths.",
		"issue_artifact_ref": "#14:spec",
		"context_repos":      "acme/lib-a,acme/lib-b",
		"context_repo_ids":   "2002,3003",
		"prefetch_urls":      "https://example.com/docs",
		"exclude_paths":      "vendor/**",
		"base_branch":        "main",
	}
	for k, wantV := range wantInputs {
		if req.Inputs[k] != wantV {
			t.Fatalf("input[%q] = %q, want %q (all=%+v)", k, req.Inputs[k], wantV, req.Inputs)
		}
	}

	var rep domain.DispatchReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("invalid dispatch JSON: %v", err)
	}
	if !rep.OK || rep.RunURL != "https://github.com/acme/remote-service/actions/runs/998877" {
		t.Fatalf("unexpected dispatch report: %+v", rep)
	}
}

func TestDispatchCannotBypassEffectsViaInputOverridesOrDefaultInputs(t *testing.T) {
	repoDir := t.TempDir()
	userDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoDir, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".github", "workflows", "worker.yml"), []byte(sampleWorkflowYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	automation := `{
  "schemaVersion": 1,
  "capabilities": {
    "task-worker": {
      "enabled": true,
      "allowedEffects": ["read-only"]
    },
    "disabled-worker": {
      "enabled": false,
      "allowedEffects": ["read-only", "branch-push", "pull-request-write", "label"]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(repoDir, "automation.json"), []byte(automation), 0o600); err != nil {
		t.Fatal(err)
	}

	userCfgPath := filepath.Join(userDir, "config.json")
	userCfg := `{
  "dispatchBindings": {
    "elevated-default": {
      "workflow": "worker.yml",
      "capability": "task-worker",
      "defaultInputs": {
        "mode": "draft-pr",
        "hold": "true"
      }
    }
  }
}`
	if err := os.WriteFile(userCfgPath, []byte(userCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		args     []string
		wantRule string
	}{
		{
			name:     "--input mode=draft-pr cannot bypass readonly effect check",
			args:     []string{"--workflow", "worker.yml", "--capability", "task-worker", "--mode", "readonly", "--input", "mode=draft-pr", "--json"},
			wantRule: dispatch.RuleEffectNotAllowed,
		},
		{
			name:     "--input hold=true cannot bypass label effect check",
			args:     []string{"--workflow", "worker.yml", "--capability", "task-worker", "--mode", "readonly", "--input", "hold=true", "--json"},
			wantRule: dispatch.RuleEffectNotAllowed,
		},
		{
			name:     "dispatchBindings.defaultInputs mode=draft-pr and hold=true enforced",
			args:     []string{"--capability", "elevated-default", "--json"},
			wantRule: dispatch.RuleEffectNotAllowed,
		},
		{
			name:     "--input capability=disabled-worker without --capability enforced",
			args:     []string{"--workflow", "worker.yml", "--input", "capability=disabled-worker", "--json"},
			wantRule: dispatch.RuleCapabilityDisabled,
		},
		{
			name:     "--input capability=disabled-worker overriding enabled --capability enforced",
			args:     []string{"--workflow", "worker.yml", "--capability", "task-worker", "--input", "capability=disabled-worker", "--json"},
			wantRule: dispatch.RuleCapabilityDisabled,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			loader := &configloader.Loader{
				UserConfigPath: userCfgPath,
				EnvLookup:      func(string) string { return "" },
			}
			disp := &fakeDispatcher{}
			var stdout, stderr bytes.Buffer
			code := dispatch.RunCLI(context.Background(), tc.args, dispatch.CommandDeps{
				Describer:       loader,
				RemoteDescriber: loader,
				SlugResolver:    fakeSlugResolver{slug: "acme/widget"},
				Dispatcher:      disp,
				Renderer:        renderer.New(),
				Stdin:           strings.NewReader(""),
				Stdout:          &stdout,
				Stderr:          &stderr,
				WorkDir:         repoDir,
			})
			if code != domain.ExitFindings {
				t.Fatalf("exit=%d, want ExitFindings; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			if len(disp.dispatched) != 0 {
				t.Fatalf("DispatchWorkflow MUST NOT be called when override violates policy")
			}
			if !strings.Contains(stdout.String(), tc.wantRule) {
				t.Fatalf("expected rule %q in JSON output:\n%s", tc.wantRule, stdout.String())
			}
		})
	}
}

func TestDispatchExplicitRefWithoutRepoReadsRemotelyAndPreservesHost(t *testing.T) {
	localDir := t.TempDir()
	userDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(localDir, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	localAuto := `{"schemaVersion":1,"capabilities":{"task-worker":{"enabled":true,"allowedEffects":["read-only"]}}}`
	if err := os.WriteFile(filepath.Join(localDir, "automation.json"), []byte(localAuto), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, ".github", "workflows", "worker.yml"), []byte(sampleWorkflowYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := &configloader.Loader{
		UserConfigPath: filepath.Join(userDir, "nonexistent.json"),
		EnvLookup:      func(string) string { return "" },
	}
	disp := &fakeDispatcher{
		remoteFiles: map[string]string{
			"automation.json":              `{"schemaVersion":1,"capabilities":{"task-worker":{"enabled":false,"allowedEffects":["read-only"]}}}`,
			".github/workflows/worker.yml": sampleWorkflowYAML,
		},
	}

	var stdout, stderr bytes.Buffer
	code := dispatch.RunCLI(context.Background(), []string{
		"--workflow", "worker.yml", "--capability", "task-worker", "--ref", "release/v2", "--json",
	}, dispatch.CommandDeps{
		Describer:       loader,
		RemoteDescriber: loader,
		SlugResolver:    fakeSlugResolver{slug: "ghe.example/team/project"},
		Dispatcher:      disp,
		Renderer:        renderer.New(),
		Stdin:           strings.NewReader(""),
		Stdout:          &stdout,
		Stderr:          &stderr,
		WorkDir:         localDir,
	})
	if code != domain.ExitFindings {
		t.Fatalf("expected ExitFindings from remote ref policy, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if len(disp.readCalls) == 0 {
		t.Fatalf("expected remote ReadRepoFile calls when --ref is explicitly set without -R")
	}
	for i, ref := range disp.readRefs {
		if ref != "release/v2" {
			t.Fatalf("readRefs[%d] = %q, want release/v2", i, ref)
		}
		if disp.readRepos[i] != "ghe.example/team/project" {
			t.Fatalf("readRepos[%d] = %q, want ghe.example/team/project", i, disp.readRepos[i])
		}
	}
	if !strings.Contains(stdout.String(), dispatch.RuleCapabilityDisabled) {
		t.Fatalf("expected capability-disabled from remote ref:\n%s", stdout.String())
	}
}

func TestDispatchWatchLifecycle(t *testing.T) {
	repoDir, loader := setupDispatchFixture(t, "")
	cli := dispatchCLI{loader: loader, repoDir: repoDir, slug: "acme/widget"}
	watchArgs := []string{"--workflow", "worker.yml", "--capability", "code-audit", "--watch"}

	runWatch := func(t *testing.T, disp *fakeDispatcher, wantExit int, flags ...string) domain.DispatchReport {
		t.Helper()
		return cli.run(disp, slices.Concat(watchArgs, flags, []string{"--json"})...).report(t, wantExit)
	}

	t.Run("dry-run with --watch records watch=true without invoking WatchRun", func(t *testing.T) {
		disp := &fakeDispatcher{}
		rep := runWatch(t, disp, domain.ExitOK, "--watch-timeout", "5m", "--dry-run")
		if len(disp.dispatched) != 0 || len(disp.watched) != 0 {
			t.Fatalf("dry-run must not dispatch or watch, dispatched=%d watched=%d", len(disp.dispatched), len(disp.watched))
		}
		if !rep.OK || !rep.DryRun || !rep.Watch || rep.WatchTimeout != "5m0s" {
			t.Fatalf("unexpected dry-run report: %+v", rep)
		}
	})

	t.Run("invalid --watch-timeout rejected even with --dry-run", func(t *testing.T) {
		for _, bad := range []string{"0s", "-5m", "not-a-duration"} {
			run := cli.run(&fakeDispatcher{}, slices.Concat(watchArgs, []string{"--watch-timeout", bad, "--dry-run"})...)
			if !run.refusedWith("--watch-timeout") {
				t.Fatalf("got %+v, want a refusal with %q", run, "--watch-timeout")
			}
		}
	})

	testWatchSuccess(t, runWatch)
	testWatchFailures(t, runWatch)
}

type watchCommand func(t *testing.T, disp *fakeDispatcher, wantExit int, flags ...string) domain.DispatchReport

func testWatchSuccess(t *testing.T, runWatch watchCommand) {
	t.Helper()
	t.Run("watch happy path succeeds and populates watch fields", func(t *testing.T) {
		disp := &fakeDispatcher{
			runURL: "https://github.com/acme/widget/actions/runs/556677",
			watchResult: domain.WatchRunResult{
				Status:     "completed",
				Conclusion: "success",
				ExitCode:   0,
			},
		}
		rep := runWatch(t, disp, domain.ExitOK, "--watch-timeout", "2m")
		if len(disp.watched) != 1 || disp.watched[0].RunID != "556677" || disp.watched[0].Repo != "acme/widget" {
			t.Fatalf("unexpected WatchRun calls: %+v", disp.watched)
		}
		if !disp.watchHadDeadline {
			t.Fatalf("expected WatchRun context to carry timeout deadline")
		}
		if !rep.OK || !rep.Watch || rep.RunID != "556677" || rep.WatchStatus != "completed" || rep.WatchConclusion != "success" {
			t.Fatalf("unexpected report: %+v", rep)
		}
	})
}

func testWatchFailures(t *testing.T, runWatch watchCommand) {
	t.Helper()
	t.Run("watch failed run returns ExitFindings and ok=false", func(t *testing.T) {
		disp := &fakeDispatcher{
			runURL: "https://github.com/acme/widget/actions/runs/556678",
			watchResult: domain.WatchRunResult{
				Status:     "completed",
				Conclusion: "failure",
				ExitCode:   1,
			},
		}
		rep := runWatch(t, disp, domain.ExitFindings)
		requireWatchFailure(t, rep, dispatch.RuleWatchRunFailed)
		if rep.WatchConclusion != "failure" {
			t.Fatalf("unexpected failed watch report: %+v", rep)
		}
	})

	t.Run("watch timeout returns ExitFindings with watch-timeout diagnostic", func(t *testing.T) {
		disp := &fakeDispatcher{
			runURL:   "https://github.com/acme/widget/actions/runs/556679",
			watchErr: context.DeadlineExceeded,
		}
		rep := runWatch(t, disp, domain.ExitFindings, "--watch-timeout", "10s")
		requireWatchFailure(t, rep, dispatch.RuleWatchTimeout)
		if rep.WatchStatus != "timed_out" {
			t.Fatalf("unexpected timeout report: %+v", rep)
		}
	})

	t.Run("watch with missing or unparsable runUrl fails closed without silently succeeding", func(t *testing.T) {
		disp := &fakeDispatcher{
			runURL: "",
		}
		rep := runWatch(t, disp, domain.ExitFindings)
		if len(disp.watched) != 0 {
			t.Fatalf("WatchRun must not be called when runID cannot be parsed")
		}
		requireWatchFailure(t, rep, dispatch.RuleWatchRunIDMissing)
	})
}

func TestDispatchDefaultBindingFallback(t *testing.T) {
	repoDir := t.TempDir()
	userDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoDir, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".github", "workflows", "worker.yml"), []byte(sampleWorkflowYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".github", "workflows", "other.yml"), []byte(sampleWorkflowYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "automation.json"), []byte(`{
  "schemaVersion": 1,
  "stages": {
    "ad-hoc": { "enabled": true }
  },
  "capabilities": {
    "task-worker": { "enabled": true, "allowedEffects": ["read-only"] }
  }
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userDir, "config.json"), []byte(`{
  "dispatchBindings": {
    "default": {
      "workflow": "worker.yml",
      "capability": "task-worker",
      "stage": "ad-hoc",
      "defaultInputs": { "capability": "custom" },
      "inputMap": { "instructions": "task_instructions" }
    }
  }
}`), 0o600); err != nil {
		t.Fatal(err)
	}

	newLoader := func() *configloader.Loader {
		return &configloader.Loader{
			UserConfigPath: filepath.Join(userDir, "config.json"),
			EnvLookup:      func(string) string { return "" },
		}
	}

	t.Run("omitting workflow and capability resolves dispatchBindings.default", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--mode", "readonly", "--instructions", "audit repo", "--dry-run", "--json",
		}, dispatch.CommandDeps{
			Describer:    newLoader(),
			SlugResolver: fakeSlugResolver{slug: "acme/widget"},
			Dispatcher:   &fakeDispatcher{},
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		rep := requireSuccessfulDispatch(t, code, &stdout, &stderr)
		if !rep.OK || !rep.DryRun || rep.Workflow != "worker.yml" || rep.Capability != "custom" || rep.Inputs["task_instructions"] != "audit repo" {
			t.Fatalf("unexpected default-binding report: %+v", rep)
		}
	})

	t.Run("explicit workflow without capability does not inherit dispatchBindings.default", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--workflow", "other.yml", "--mode", "readonly", "--instructions", "custom run", "--dry-run", "--json",
		}, dispatch.CommandDeps{
			Describer:    newLoader(),
			SlugResolver: fakeSlugResolver{slug: "acme/widget"},
			Dispatcher:   &fakeDispatcher{},
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		rep := requireSuccessfulDispatch(t, code, &stdout, &stderr)
		if !rep.OK || rep.Workflow != "other.yml" || rep.Capability != "" {
			t.Fatalf("expected explicit workflow without default binding inheritance, got %+v", rep)
		}
		if _, leaked := rep.Inputs["capability"]; leaked {
			t.Fatalf("default binding defaultInputs leaked into explicit --workflow run: %+v", rep.Inputs)
		}
	})
}

func requireWatchFailure(t *testing.T, rep domain.DispatchReport, rule string) {
	t.Helper()
	if rep.OK || len(rep.Diagnostics) != 1 || rep.Diagnostics[0].Rule != rule {
		t.Fatalf("expected failure with %s, got %+v", rule, rep)
	}
}

type dispatchCLI struct {
	loader  *configloader.Loader
	repoDir string
	slug    string
	now     func() time.Time
}

type dispatchRun struct {
	code           int
	stdout, stderr string
}

func (c dispatchCLI) run(disp *fakeDispatcher, args ...string) dispatchRun {
	var stdout, stderr bytes.Buffer
	code := dispatch.RunCLI(context.Background(), args, dispatch.CommandDeps{
		Describer:       c.loader,
		RemoteDescriber: c.loader,
		SlugResolver:    fakeSlugResolver{slug: c.slug},
		Dispatcher:      disp,
		Renderer:        renderer.New(),
		Stdin:           strings.NewReader(""),
		Stdout:          &stdout,
		Stderr:          &stderr,
		WorkDir:         c.repoDir,
		Now:             c.now,
	})
	return dispatchRun{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func (r dispatchRun) report(t *testing.T, wantExit int) domain.DispatchReport {
	t.Helper()
	if r.code != wantExit {
		t.Fatalf("exit=%d, want %d; stderr=%s stdout=%s", r.code, wantExit, r.stderr, r.stdout)
	}
	return decodeDispatchReport(t, []byte(r.stdout))
}

func (r dispatchRun) refusedWith(message string) bool {
	return r.code == domain.ExitConfigError && strings.Contains(r.stderr, message)
}

func requireSuccessfulDispatch(t *testing.T, code int, stdout, stderr *bytes.Buffer) domain.DispatchReport {
	t.Helper()
	return dispatchRun{code: code, stdout: stdout.String(), stderr: stderr.String()}.report(t, domain.ExitOK)
}

func decodeDispatchReport(t *testing.T, data []byte) domain.DispatchReport {
	t.Helper()
	var rep domain.DispatchReport
	if err := json.Unmarshal(data, &rep); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	return rep
}
