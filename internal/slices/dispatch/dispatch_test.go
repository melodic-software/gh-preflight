package dispatch_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

func TestDispatchFailsFastOnPolicyAndInputViolations(t *testing.T) {
	repoDir := t.TempDir()
	userDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoDir, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".github", "workflows", "worker.yml"), []byte(sampleWorkflowYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		automation string
		args       []string
		wantRules  []string
	}{
		{
			name: "disabled capability rejected",
			automation: `{
  "schemaVersion": 1,
  "capabilities": {
    "task-worker": { "enabled": false, "allowedEffects": ["read-only"] }
  }
}`,
			args:      []string{"--workflow", "worker.yml", "--capability", "task-worker", "--mode", "readonly", "--json"},
			wantRules: []string{dispatch.RuleCapabilityDisabled},
		},
		{
			name: "missing branch-push and pull-request-write for draft-pr",
			automation: `{
  "schemaVersion": 1,
  "capabilities": {
    "task-worker": { "enabled": true, "allowedEffects": ["read-only"] }
  }
}`,
			args:      []string{"--workflow", "worker.yml", "--capability", "task-worker", "--mode", "draft-pr", "--json"},
			wantRules: []string{dispatch.RuleEffectNotAllowed},
		},
		{
			name: "hold without label effect rejected",
			automation: `{
  "schemaVersion": 1,
  "capabilities": {
    "task-worker": { "enabled": true, "allowedEffects": ["read-only", "branch-push", "pull-request-write"] }
  }
}`,
			args:      []string{"--workflow", "worker.yml", "--capability", "task-worker", "--mode", "pr", "--hold", "--json"},
			wantRules: []string{dispatch.RuleEffectNotAllowed},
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
			args:      []string{"--workflow", "worker.yml", "--capability", "task-worker", "--stage", "nightly-audit", "--mode", "readonly", "--json"},
			wantRules: []string{dispatch.RuleStageDisabled},
		},
		{
			name: "unsupported workflow input rejected",
			automation: `{
  "schemaVersion": 1,
  "capabilities": {
    "task-worker": { "enabled": true, "allowedEffects": ["read-only"] }
  }
}`,
			args:      []string{"--workflow", "worker.yml", "--capability", "task-worker", "--input", "unknown_flag=1", "--json"},
			wantRules: []string{dispatch.RuleUnsupportedWorkflowInput},
		},
		{
			name: "invalid choice option rejected",
			automation: `{
  "schemaVersion": 1,
  "capabilities": {
    "code-audit": { "enabled": true, "allowedEffects": ["read-only"] }
  }
}`,
			args:      []string{"--workflow", "worker.yml", "--capability", "code-audit", "--input", "capability=not-an-option", "--json"},
			wantRules: []string{dispatch.RuleInvalidInputChoice},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(repoDir, "automation.json"), []byte(tc.automation), 0o600); err != nil {
				t.Fatal(err)
			}
			loader := &configloader.Loader{
				UserConfigPath: filepath.Join(userDir, "nonexistent.json"),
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
				t.Fatalf("DispatchWorkflow MUST NOT be called when validation fails")
			}
			var rep domain.DispatchReport
			if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
				t.Fatalf("invalid JSON: %v\nraw=%s", err, stdout.String())
			}
			found := make(map[string]bool)
			for _, d := range rep.Diagnostics {
				found[d.Rule] = true
			}
			for _, want := range tc.wantRules {
				if !found[want] {
					t.Fatalf("expected rule %q in diagnostics: %+v", want, rep.Diagnostics)
				}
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

	// User config binds alias "audit" -> workflow "worker.yml" + capability "task-worker" with zero Go hardcoding.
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

	// Dry run.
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

	// Live dispatch.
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
	// Local checkout has capability ENABLED, whereas remote ref release/v2 has it DISABLED.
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
	repoDir := t.TempDir()
	userDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoDir, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	auto := `{"schemaVersion":1,"capabilities":{"code-audit":{"enabled":true,"allowedEffects":["read-only"]}}}`
	if err := os.WriteFile(filepath.Join(repoDir, "automation.json"), []byte(auto), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".github", "workflows", "worker.yml"), []byte(sampleWorkflowYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	newLoader := func() *configloader.Loader {
		return &configloader.Loader{
			UserConfigPath: filepath.Join(userDir, "nonexistent.json"),
			EnvLookup:      func(string) string { return "" },
		}
	}

	t.Run("dry-run with --watch records watch=true without invoking WatchRun", func(t *testing.T) {
		disp := &fakeDispatcher{}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml", "--capability", "code-audit",
			"--watch", "--watch-timeout", "5m", "--dry-run", "--json",
		}, dispatch.CommandDeps{
			Describer:       newLoader(),
			RemoteDescriber: newLoader(),
			SlugResolver:    fakeSlugResolver{slug: "acme/widget"},
			Dispatcher:      disp,
			Renderer:        renderer.New(),
			Stdin:           strings.NewReader(""),
			Stdout:          &stdout,
			Stderr:          &stderr,
			WorkDir:         repoDir,
		})
		if code != domain.ExitOK {
			t.Fatalf("dry-run --watch exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
		}
		if len(disp.dispatched) != 0 || len(disp.watched) != 0 {
			t.Fatalf("dry-run must not dispatch or watch, dispatched=%d watched=%d", len(disp.dispatched), len(disp.watched))
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if !rep.OK || !rep.DryRun || !rep.Watch || rep.WatchTimeout != "5m0s" {
			t.Fatalf("unexpected dry-run report: %+v", rep)
		}
	})

	t.Run("invalid --watch-timeout rejected even with --dry-run", func(t *testing.T) {
		for _, bad := range []string{"0s", "-5m", "not-a-duration"} {
			var stdout, stderr bytes.Buffer
			code := dispatch.RunCLI(context.Background(), []string{
				"--workflow", "worker.yml", "--capability", "code-audit",
				"--watch", "--watch-timeout", bad, "--dry-run",
			}, dispatch.CommandDeps{
				Describer:  newLoader(),
				Dispatcher: &fakeDispatcher{},
				Renderer:   renderer.New(),
				Stdin:      strings.NewReader(""),
				Stdout:     &stdout,
				Stderr:     &stderr,
				WorkDir:    repoDir,
			})
			if code != domain.ExitConfigError {
				t.Fatalf("bad timeout %q exit=%d, want ExitConfigError", bad, code)
			}
			if !strings.Contains(stderr.String(), "--watch-timeout") {
				t.Fatalf("expected --watch-timeout error for %q, got %q", bad, stderr.String())
			}
		}
	})

	t.Run("watch happy path succeeds and populates watch fields", func(t *testing.T) {
		disp := &fakeDispatcher{
			runURL: "https://github.com/acme/widget/actions/runs/556677",
			watchResult: domain.WatchRunResult{
				Status:     "completed",
				Conclusion: "success",
				ExitCode:   0,
			},
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml", "--capability", "code-audit",
			"--watch", "--watch-timeout", "2m", "--json",
		}, dispatch.CommandDeps{
			Describer:       newLoader(),
			RemoteDescriber: newLoader(),
			SlugResolver:    fakeSlugResolver{slug: "acme/widget"},
			Dispatcher:      disp,
			Renderer:        renderer.New(),
			Stdin:           strings.NewReader(""),
			Stdout:          &stdout,
			Stderr:          &stderr,
			WorkDir:         repoDir,
		})
		if code != domain.ExitOK {
			t.Fatalf("watch success exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
		}
		if len(disp.watched) != 1 || disp.watched[0].RunID != "556677" || disp.watched[0].Repo != "acme/widget" {
			t.Fatalf("unexpected WatchRun calls: %+v", disp.watched)
		}
		if !disp.watchHadDeadline {
			t.Fatalf("expected WatchRun context to carry timeout deadline")
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if !rep.OK || !rep.Watch || rep.RunID != "556677" || rep.WatchStatus != "completed" || rep.WatchConclusion != "success" {
			t.Fatalf("unexpected report: %+v", rep)
		}
	})

	t.Run("watch failed run returns ExitFindings and ok=false", func(t *testing.T) {
		disp := &fakeDispatcher{
			runURL: "https://github.com/acme/widget/actions/runs/556678",
			watchResult: domain.WatchRunResult{
				Status:     "completed",
				Conclusion: "failure",
				ExitCode:   1,
			},
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml", "--capability", "code-audit",
			"--watch", "--json",
		}, dispatch.CommandDeps{
			Describer:       newLoader(),
			RemoteDescriber: newLoader(),
			SlugResolver:    fakeSlugResolver{slug: "acme/widget"},
			Dispatcher:      disp,
			Renderer:        renderer.New(),
			Stdin:           strings.NewReader(""),
			Stdout:          &stdout,
			Stderr:          &stderr,
			WorkDir:         repoDir,
		})
		if code != domain.ExitFindings {
			t.Fatalf("watch failure exit=%d, want ExitFindings", code)
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if rep.OK || rep.WatchConclusion != "failure" || len(rep.Diagnostics) != 1 || rep.Diagnostics[0].Rule != dispatch.RuleWatchRunFailed {
			t.Fatalf("unexpected failed watch report: %+v", rep)
		}
	})

	t.Run("watch timeout returns ExitFindings with watch-timeout diagnostic", func(t *testing.T) {
		disp := &fakeDispatcher{
			runURL:   "https://github.com/acme/widget/actions/runs/556679",
			watchErr: context.DeadlineExceeded,
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml", "--capability", "code-audit",
			"--watch", "--watch-timeout", "10s", "--json",
		}, dispatch.CommandDeps{
			Describer:       newLoader(),
			RemoteDescriber: newLoader(),
			SlugResolver:    fakeSlugResolver{slug: "acme/widget"},
			Dispatcher:      disp,
			Renderer:        renderer.New(),
			Stdin:           strings.NewReader(""),
			Stdout:          &stdout,
			Stderr:          &stderr,
			WorkDir:         repoDir,
		})
		if code != domain.ExitFindings {
			t.Fatalf("watch timeout exit=%d, want ExitFindings", code)
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if rep.OK || rep.WatchStatus != "timed_out" || len(rep.Diagnostics) != 1 || rep.Diagnostics[0].Rule != dispatch.RuleWatchTimeout {
			t.Fatalf("unexpected timeout report: %+v", rep)
		}
	})

	t.Run("watch with missing or unparsable runUrl fails closed without silently succeeding", func(t *testing.T) {
		disp := &fakeDispatcher{
			runURL: "",
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml", "--capability", "code-audit",
			"--watch", "--json",
		}, dispatch.CommandDeps{
			Describer:       newLoader(),
			RemoteDescriber: newLoader(),
			SlugResolver:    fakeSlugResolver{slug: "acme/widget"},
			Dispatcher:      disp,
			Renderer:        renderer.New(),
			Stdin:           strings.NewReader(""),
			Stdout:          &stdout,
			Stderr:          &stderr,
			WorkDir:         repoDir,
		})
		if code != domain.ExitFindings {
			t.Fatalf("missing runUrl exit=%d, want ExitFindings", code)
		}
		if len(disp.watched) != 0 {
			t.Fatalf("WatchRun must not be called when runID cannot be parsed")
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if rep.OK || len(rep.Diagnostics) != 1 || rep.Diagnostics[0].Rule != dispatch.RuleWatchRunIDMissing {
			t.Fatalf("unexpected missing-run-id report: %+v", rep)
		}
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
		if code != domain.ExitOK {
			t.Fatalf("default binding exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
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
		if code != domain.ExitOK {
			t.Fatalf("explicit workflow exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if !rep.OK || rep.Workflow != "other.yml" || rep.Capability != "" {
			t.Fatalf("expected explicit workflow without default binding inheritance, got %+v", rep)
		}
		if _, leaked := rep.Inputs["capability"]; leaked {
			t.Fatalf("default binding defaultInputs leaked into explicit --workflow run: %+v", rep.Inputs)
		}
	})
}
