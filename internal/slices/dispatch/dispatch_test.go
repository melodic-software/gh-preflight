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
	remoteFiles map[string]string
	dispatched  []domain.WorkflowDispatchRequest
	runURL      string
}

func (f *fakeDispatcher) ReadRepoFile(_ context.Context, _ string, filePath string, _ string) ([]byte, bool, error) {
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
