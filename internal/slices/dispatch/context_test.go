package dispatch_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/dispatch"
)

func setupDispatchFixture(t *testing.T, userCfg string) (repoDir string, loader *configloader.Loader) {
	t.Helper()
	repoDir = t.TempDir()
	userDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoDir, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".github", "workflows", "worker.yml"), []byte(sampleWorkflowYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	auto := `{"schemaVersion":1,"capabilities":{"code-audit":{"enabled":true,"allowedEffects":["read-only"]}}}`
	if err := os.WriteFile(filepath.Join(repoDir, "automation.json"), []byte(auto), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(userDir, "nonexistent.json")
	if userCfg != "" {
		cfgPath = filepath.Join(userDir, "config.json")
		if err := os.WriteFile(cfgPath, []byte(userCfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return repoDir, &configloader.Loader{
		UserConfigPath: cfgPath,
		EnvLookup:      func(string) string { return "" },
	}
}

func TestDispatchContextRepoResolutionAndVisibilityGuard(t *testing.T) {
	userCfg := `{
  "dispatchBindings": {
    "audit": {
      "workflow": "worker.yml",
      "capability": "code-audit",
      "defaultInputs": { "capability": "code-audit" },
      "inputMap": {
        "context_repos": "context_repos",
        "context_repo_ids": "context_repo_ids",
        "prefetch_urls": "prefetch_urls",
        "instructions": "task_instructions"
      }
    }
  }
}`
	repoDir, loader := setupDispatchFixture(t, userCfg)

	t.Run("private target with private sibling resolves context_repo_ids", func(t *testing.T) {
		disp := &fakeDispatcher{
			repoMeta: map[string]domain.RepositoryMetadata{
				"acme/app":        {ID: 100, Visibility: "private", Private: true},
				"acme/shared-lib": {ID: 200, Visibility: "private", Private: true},
			},
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--capability", "audit",
			"--context-repo", "acme/shared-lib",
			"--dry-run", "--json",
		}, dispatch.CommandDeps{
			Describer:    loader,
			SlugResolver: fakeSlugResolver{slug: "acme/app"},
			Dispatcher:   disp,
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		if code != domain.ExitOK {
			t.Fatalf("exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if rep.Inputs["context_repos"] != "acme/shared-lib" || rep.Inputs["context_repo_ids"] != "200" {
			t.Fatalf("unexpected context inputs: %+v", rep.Inputs)
		}
	})

	t.Run("private target with public sibling resolves context_repo_ids", func(t *testing.T) {
		disp := &fakeDispatcher{
			repoMeta: map[string]domain.RepositoryMetadata{
				"acme/app":         {ID: 100, Visibility: "private", Private: true},
				"acme/public-docs": {ID: 300, Visibility: "public", Private: false},
			},
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--capability", "audit",
			"--context-repo", "acme/public-docs",
			"--dry-run", "--json",
		}, dispatch.CommandDeps{
			Describer:    loader,
			SlugResolver: fakeSlugResolver{slug: "acme/app"},
			Dispatcher:   disp,
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		if code != domain.ExitOK {
			t.Fatalf("exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if rep.Inputs["context_repos"] != "acme/public-docs" || rep.Inputs["context_repo_ids"] != "300" {
			t.Fatalf("unexpected context inputs: %+v", rep.Inputs)
		}
	})

	t.Run("public target with public sibling succeeds and omits context_repo_ids", func(t *testing.T) {
		disp := &fakeDispatcher{
			repoMeta: map[string]domain.RepositoryMetadata{
				"acme/public-app":  {ID: 101, Visibility: "public", Private: false},
				"acme/public-docs": {ID: 300, Visibility: "public", Private: false},
			},
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--capability", "audit",
			"--context-repo", "acme/public-docs",
			"--dry-run", "--json",
		}, dispatch.CommandDeps{
			Describer:    loader,
			SlugResolver: fakeSlugResolver{slug: "acme/public-app"},
			Dispatcher:   disp,
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		if code != domain.ExitOK {
			t.Fatalf("exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if rep.Inputs["context_repos"] != "acme/public-docs" {
			t.Fatalf("unexpected context_repos: %+v", rep.Inputs)
		}
		if _, hasIDs := rep.Inputs["context_repo_ids"]; hasIDs {
			t.Fatalf("public target must not emit context_repo_ids: %+v", rep.Inputs)
		}
	})

	t.Run("public target with private sibling fails closed before dispatch", func(t *testing.T) {
		disp := &fakeDispatcher{
			repoMeta: map[string]domain.RepositoryMetadata{
				"acme/public-app": {ID: 101, Visibility: "public", Private: false},
				"acme/secret-lib": {ID: 999, Visibility: "private", Private: true},
			},
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--capability", "audit",
			"--context-repo", "acme/secret-lib",
		}, dispatch.CommandDeps{
			Describer:    loader,
			SlugResolver: fakeSlugResolver{slug: "acme/public-app"},
			Dispatcher:   disp,
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		if code != domain.ExitConfigError {
			t.Fatalf("expected ExitConfigError for public->private, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if len(disp.dispatched) != 0 {
			t.Fatalf("DispatchWorkflow must not be called on visibility refusal")
		}
		if !strings.Contains(stderr.String(), "refusing to attach private context repository") {
			t.Fatalf("expected clear visibility refusal in stderr, got: %s", stderr.String())
		}
	})

	t.Run("public target with internal sibling fails closed before dispatch", func(t *testing.T) {
		disp := &fakeDispatcher{
			repoMeta: map[string]domain.RepositoryMetadata{
				"acme/public-app": {ID: 101, Visibility: "public", Private: false},
				"acme/corp-lib":   {ID: 888, Visibility: "internal", Private: true},
			},
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--capability", "audit",
			"--context-repo", "acme/corp-lib",
		}, dispatch.CommandDeps{
			Describer:    loader,
			SlugResolver: fakeSlugResolver{slug: "acme/public-app"},
			Dispatcher:   disp,
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		if code != domain.ExitConfigError {
			t.Fatalf("expected ExitConfigError for public->internal, got %d; stderr=%s", code, stderr.String())
		}
		if len(disp.dispatched) != 0 {
			t.Fatalf("DispatchWorkflow must not be called on visibility refusal")
		}
	})

	t.Run("raw --input context_repo_ids is always rejected to prevent ID spoofing", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args []string
		}{
			{
				name: "standalone raw context_repo_ids without context_repos",
				args: []string{"--capability", "audit", "--input", "context_repo_ids=99999"},
			},
			{
				name: "raw context_repo_ids paired with raw context_repos",
				args: []string{"--capability", "audit", "--input", "context_repos=acme/public-docs", "--input", "context_repo_ids=99999"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				disp := &fakeDispatcher{
					repoMeta: map[string]domain.RepositoryMetadata{
						"acme/app":         {ID: 100, Visibility: "private", Private: true},
						"acme/public-docs": {ID: 300, Visibility: "public", Private: false},
					},
				}
				var stdout, stderr bytes.Buffer
				code := dispatch.RunCLI(context.Background(), tc.args, dispatch.CommandDeps{
					Describer:    loader,
					SlugResolver: fakeSlugResolver{slug: "acme/app"},
					Dispatcher:   disp,
					Renderer:     renderer.New(),
					Stdin:        strings.NewReader(""),
					Stdout:       &stdout,
					Stderr:       &stderr,
					WorkDir:      repoDir,
				})
				if code != domain.ExitConfigError {
					t.Fatalf("expected ExitConfigError for %s, got %d; stderr=%s", tc.name, code, stderr.String())
				}
				if !strings.Contains(stderr.String(), "cannot be set via --input") {
					t.Fatalf("expected clear refusal message, got: %s", stderr.String())
				}
				if len(disp.dispatched) != 0 {
					t.Fatalf("DispatchWorkflow must not be called on spoofed context_repo_ids")
				}
			})
		}
	})

	t.Run("raw --input context_repos supports JSON arrays, deduplicates names to match IDs, and strips self-references", func(t *testing.T) {
		disp := &fakeDispatcher{
			repoMeta: map[string]domain.RepositoryMetadata{
				"acme/app":        {ID: 100, Visibility: "private", Private: true},
				"acme/shared-lib": {ID: 200, Visibility: "private", Private: true},
			},
		}
		for _, tc := range []struct {
			name      string
			rawInput  string
			wantRepos string
			wantIDs   string
		}{
			{
				name:      "JSON array with duplicate and self-reference",
				rawInput:  `context_repos=["acme/shared-lib","acme/app","acme/shared-lib"]`,
				wantRepos: "acme/shared-lib",
				wantIDs:   "200",
			},
			{
				name:      "comma list with duplicate",
				rawInput:  "context_repos=acme/shared-lib,acme/shared-lib",
				wantRepos: "acme/shared-lib",
				wantIDs:   "200",
			},
			{
				name:      "self-only raw list clears context_repos and context_repo_ids",
				rawInput:  "context_repos=acme/app",
				wantRepos: "",
				wantIDs:   "",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				code := dispatch.RunCLI(context.Background(), []string{
					"--capability", "audit",
					"--input", tc.rawInput,
					"--dry-run", "--json",
				}, dispatch.CommandDeps{
					Describer:    loader,
					SlugResolver: fakeSlugResolver{slug: "acme/app"},
					Dispatcher:   disp,
					Renderer:     renderer.New(),
					Stdin:        strings.NewReader(""),
					Stdout:       &stdout,
					Stderr:       &stderr,
					WorkDir:      repoDir,
				})
				if code != domain.ExitOK {
					t.Fatalf("exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
				}
				var rep domain.DispatchReport
				if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
					t.Fatalf("invalid JSON: %v", err)
				}
				if rep.Inputs["context_repos"] != tc.wantRepos || rep.Inputs["context_repo_ids"] != tc.wantIDs {
					t.Fatalf("got repos=%q ids=%q, want repos=%q ids=%q (all=%+v)",
						rep.Inputs["context_repos"], rep.Inputs["context_repo_ids"], tc.wantRepos, tc.wantIDs, rep.Inputs)
				}
			})
		}
	})

	t.Run("raw --input context_repos cannot bypass public->private guard", func(t *testing.T) {
		disp := &fakeDispatcher{
			repoMeta: map[string]domain.RepositoryMetadata{
				"acme/public-app": {ID: 101, Visibility: "public", Private: false},
				"acme/secret-lib": {ID: 999, Visibility: "private", Private: true},
			},
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--capability", "audit",
			"--input", "context_repos=acme/secret-lib",
		}, dispatch.CommandDeps{
			Describer:    loader,
			SlugResolver: fakeSlugResolver{slug: "acme/public-app"},
			Dispatcher:   disp,
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		if code != domain.ExitConfigError {
			t.Fatalf("expected ExitConfigError for raw --input public->private, got %d; stderr=%s", code, stderr.String())
		}
	})

	t.Run("missing or invalid context repo fails closed", func(t *testing.T) {
		cases := []struct {
			name    string
			arg     string
			metaErr error
			wantErr string
		}{
			{
				name:    "invalid slug format",
				arg:     "not-a-slug",
				wantErr: "invalid --context-repo",
			},
			{
				name:    "cross-owner context repo rejected",
				arg:     "other-org/repo",
				wantErr: "must belong to target owner",
			},
			{
				name:    "GitHub lookup failure fails closed",
				arg:     "acme/missing-repo",
				metaErr: errors.New("HTTP 404: Not Found"),
				wantErr: "query context repository",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				disp := &fakeDispatcher{
					repoMeta: map[string]domain.RepositoryMetadata{
						"acme/app": {ID: 100, Visibility: "private", Private: true},
					},
					repoMetaErr: map[string]error{},
				}
				if tc.metaErr != nil {
					disp.repoMetaErr[tc.arg] = tc.metaErr
				}
				var stdout, stderr bytes.Buffer
				code := dispatch.RunCLI(context.Background(), []string{
					"--capability", "audit",
					"--context-repo", tc.arg,
				}, dispatch.CommandDeps{
					Describer:    loader,
					SlugResolver: fakeSlugResolver{slug: "acme/app"},
					Dispatcher:   disp,
					Renderer:     renderer.New(),
					Stdin:        strings.NewReader(""),
					Stdout:       &stdout,
					Stderr:       &stderr,
					WorkDir:      repoDir,
				})
				if code != domain.ExitConfigError {
					t.Fatalf("expected ExitConfigError, got %d; stderr=%s", code, stderr.String())
				}
				if !strings.Contains(stderr.String(), tc.wantErr) {
					t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.wantErr)
				}
			})
		}
	})

	t.Run("preserves custom GitHub Enterprise host on metadata lookups", func(t *testing.T) {
		disp := &fakeDispatcher{
			remoteFiles: map[string]string{
				"automation.json":              `{"schemaVersion":1,"capabilities":{"code-audit":{"enabled":true,"allowedEffects":["read-only"]}}}`,
				".github/workflows/worker.yml": sampleWorkflowYAML,
			},
			repoMeta: map[string]domain.RepositoryMetadata{
				"ghe.example/acme/app": {ID: 400, Visibility: "private", Private: true},
				"ghe.example/acme/lib": {ID: 401, Visibility: "private", Private: true},
			},
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"-R", "ghe.example/acme/app",
			"--capability", "audit",
			"--context-repo", "acme/lib",
			"--dry-run", "--json",
		}, dispatch.CommandDeps{
			Describer:       loader,
			RemoteDescriber: loader,
			SlugResolver:    fakeSlugResolver{slug: "acme/local"},
			Dispatcher:      disp,
			Renderer:        renderer.New(),
			Stdin:           strings.NewReader(""),
			Stdout:          &stdout,
			Stderr:          &stderr,
			WorkDir:         repoDir,
		})
		if code != domain.ExitOK {
			t.Fatalf("exit=%d stderr=%s stdout=%s", code, stderr.String(), stdout.String())
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if rep.Inputs["context_repo_ids"] != "401" {
			t.Fatalf("unexpected inputs: %+v", rep.Inputs)
		}
	})
}

func TestDispatchPromptLengthAndPrefetchURLContract(t *testing.T) {
	repoDir, loader := setupDispatchFixture(t, "")

	t.Run("accepts 4000-character prompt and rejects 4001-character prompt", func(t *testing.T) {
		exact := strings.Repeat("a", dispatch.MaxInstructionsLen)
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml",
			"--capability", "code-audit",
			"--instructions", exact,
			"--dry-run", "--json",
		}, dispatch.CommandDeps{
			Describer:    loader,
			SlugResolver: fakeSlugResolver{slug: "acme/app"},
			Dispatcher:   &fakeDispatcher{},
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		if code != domain.ExitOK {
			t.Fatalf("4000-char prompt failed: exit=%d stderr=%s", code, stderr.String())
		}

		tooLong := strings.Repeat("a", dispatch.MaxInstructionsLen+1)
		stdout.Reset()
		stderr.Reset()
		code = dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml",
			"--capability", "code-audit",
			"--instructions", tooLong,
			"--dry-run",
		}, dispatch.CommandDeps{
			Describer:    loader,
			SlugResolver: fakeSlugResolver{slug: "acme/app"},
			Dispatcher:   &fakeDispatcher{},
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		if code != domain.ExitConfigError {
			t.Fatalf("4001-char prompt exit=%d, want ExitConfigError", code)
		}
		if !strings.Contains(stderr.String(), "exceed maximum length of 4000") {
			t.Fatalf("expected 4000-char cap error, got: %s", stderr.String())
		}

		// Also enforced via raw --input task_instructions=...
		stdout.Reset()
		stderr.Reset()
		code = dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml",
			"--capability", "code-audit",
			"--input", "task_instructions=" + tooLong,
			"--dry-run",
		}, dispatch.CommandDeps{
			Describer:    loader,
			SlugResolver: fakeSlugResolver{slug: "acme/app"},
			Dispatcher:   &fakeDispatcher{},
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		if code != domain.ExitConfigError {
			t.Fatalf("raw --input 4001-char prompt exit=%d, want ExitConfigError", code)
		}
	})

	t.Run("serializes multiple prefetch URLs with newline and rejects invalid or comma-delimited URLs", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml",
			"--capability", "code-audit",
			"--prefetch-url", "https://docs.github.com/en/actions",
			"--prefetch-url", "https://developer.mozilla.org/en-US/docs/Web",
			"--dry-run", "--json",
		}, dispatch.CommandDeps{
			Describer:    loader,
			SlugResolver: fakeSlugResolver{slug: "acme/app"},
			Dispatcher:   &fakeDispatcher{},
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		if code != domain.ExitOK {
			t.Fatalf("multi prefetch-url exit=%d stderr=%s", code, stderr.String())
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		want := "https://docs.github.com/en/actions\nhttps://developer.mozilla.org/en-US/docs/Web"
		if rep.Inputs["prefetch_urls"] != want {
			t.Fatalf("prefetch_urls = %q, want %q", rep.Inputs["prefetch_urls"], want)
		}

		badURLs := []string{
			"http://docs.github.com/en/actions",
			"https://docs.github.com/a,https://docs.github.com/b",
			"https://user:pass@docs.github.com/en",
			"https://docs.github.com/en\tactions",
			"https://docs.github.com/en actions",
			"https:opaque.example/path",
			"not-a-url",
		}
		for _, bad := range badURLs {
			stdout.Reset()
			stderr.Reset()
			code = dispatch.RunCLI(context.Background(), []string{
				"--workflow", "worker.yml",
				"--capability", "code-audit",
				"--prefetch-url", bad,
				"--dry-run",
			}, dispatch.CommandDeps{
				Describer:    loader,
				SlugResolver: fakeSlugResolver{slug: "acme/app"},
				Dispatcher:   &fakeDispatcher{},
				Renderer:     renderer.New(),
				Stdin:        strings.NewReader(""),
				Stdout:       &stdout,
				Stderr:       &stderr,
				WorkDir:      repoDir,
			})
			if code != domain.ExitConfigError {
				t.Fatalf("bad prefetch URL %q exit=%d, want ExitConfigError", bad, code)
			}
		}

		// Raw --input prefetch_urls is validated and normalized to clean \n.
		stdout.Reset()
		stderr.Reset()
		code = dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml",
			"--capability", "code-audit",
			"--input", "prefetch_urls=  https://docs.github.com/en/actions \r\n https://developer.mozilla.org/en-US/docs/Web  ",
			"--dry-run", "--json",
		}, dispatch.CommandDeps{
			Describer:    loader,
			SlugResolver: fakeSlugResolver{slug: "acme/app"},
			Dispatcher:   &fakeDispatcher{},
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		if code != domain.ExitOK {
			t.Fatalf("raw --input prefetch_urls normalization exit=%d stderr=%s", code, stderr.String())
		}
		var rawRep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rawRep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if rawRep.Inputs["prefetch_urls"] != want {
			t.Fatalf("normalized raw prefetch_urls = %q, want %q", rawRep.Inputs["prefetch_urls"], want)
		}

		// Raw --input JSON array prefetch_urls is decoded, validated, and normalized to \n.
		stdout.Reset()
		stderr.Reset()
		code = dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml",
			"--capability", "code-audit",
			"--input", `prefetch_urls=["https://docs.github.com/en/actions","https://developer.mozilla.org/en-US/docs/Web"]`,
			"--dry-run", "--json",
		}, dispatch.CommandDeps{
			Describer:    loader,
			SlugResolver: fakeSlugResolver{slug: "acme/app"},
			Dispatcher:   &fakeDispatcher{},
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      repoDir,
		})
		if code != domain.ExitOK {
			t.Fatalf("raw JSON prefetch_urls exit=%d stderr=%s", code, stderr.String())
		}
		var jsonArrRep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &jsonArrRep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if jsonArrRep.Inputs["prefetch_urls"] != want {
			t.Fatalf("normalized JSON array prefetch_urls = %q, want %q", jsonArrRep.Inputs["prefetch_urls"], want)
		}
	})
}
