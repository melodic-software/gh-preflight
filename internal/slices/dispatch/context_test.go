package dispatch_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

	for _, tc := range []struct {
		name, sibling string
		metadata      domain.RepositoryMetadata
		wantID        string
	}{
		{
			name:     "private target with private sibling resolves context_repo_ids",
			sibling:  "acme/shared-lib",
			metadata: domain.RepositoryMetadata{ID: 200, Visibility: "private", Private: true},
			wantID:   "200",
		},
		{
			name:     "private target with public sibling resolves context_repo_ids",
			sibling:  "acme/public-docs",
			metadata: domain.RepositoryMetadata{ID: 300, Visibility: "public", Private: false},
			wantID:   "300",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			disp := &fakeDispatcher{
				repoMeta: map[string]domain.RepositoryMetadata{
					"acme/app": {ID: 100, Visibility: "private", Private: true},
					tc.sibling: tc.metadata,
				},
			}
			var stdout, stderr bytes.Buffer
			code := dispatch.RunCLI(context.Background(), []string{
				"--capability", "audit",
				"--context-repo", tc.sibling,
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
			rep := requireSuccessfulDispatch(t, code, &stdout, &stderr)
			if rep.Inputs["context_repos"] != tc.sibling || rep.Inputs["context_repo_ids"] != tc.wantID {
				t.Fatalf("unexpected context inputs: %+v", rep.Inputs)
			}
		})
	}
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
		rep := requireSuccessfulDispatch(t, code, &stdout, &stderr)
		if rep.Inputs["context_repos"] != "acme/public-docs" {
			t.Fatalf("unexpected context_repos: %+v", rep.Inputs)
		}
		if _, hasIDs := rep.Inputs["context_repo_ids"]; hasIDs {
			t.Fatalf("public target must not emit context_repo_ids: %+v", rep.Inputs)
		}
	})

	testContextVisibilityRefusals(t, repoDir, loader)
	testRawContextInputs(t, repoDir, loader)
	testInvalidContextRepos(t, repoDir, loader)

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
		rep := requireSuccessfulDispatch(t, code, &stdout, &stderr)
		if rep.Inputs["context_repo_ids"] != "401" {
			t.Fatalf("unexpected inputs: %+v", rep.Inputs)
		}
	})
}

func testInvalidContextRepos(t *testing.T, repoDir string, loader *configloader.Loader) {
	t.Helper()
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
}

func testContextVisibilityRefusals(t *testing.T, repoDir string, loader *configloader.Loader) {
	t.Helper()
	for _, tc := range []struct {
		name, sibling string
		metadata      domain.RepositoryMetadata
		wantError     string
	}{
		{
			name:      "public target with private sibling fails closed before dispatch",
			sibling:   "acme/secret-lib",
			metadata:  domain.RepositoryMetadata{ID: 999, Visibility: "private", Private: true},
			wantError: "refusing to attach private context repository",
		},
		{
			name:     "public target with internal sibling fails closed before dispatch",
			sibling:  "acme/corp-lib",
			metadata: domain.RepositoryMetadata{ID: 888, Visibility: "internal", Private: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			disp := &fakeDispatcher{
				repoMeta: map[string]domain.RepositoryMetadata{
					"acme/public-app": {ID: 101, Visibility: "public", Private: false},
					tc.sibling:        tc.metadata,
				},
			}
			var stdout, stderr bytes.Buffer
			code := dispatch.RunCLI(context.Background(), []string{
				"--capability", "audit",
				"--context-repo", tc.sibling,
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
				t.Fatalf("expected ExitConfigError for visibility refusal, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			if len(disp.dispatched) != 0 {
				t.Fatalf("DispatchWorkflow must not be called on visibility refusal")
			}
			if tc.wantError != "" && !strings.Contains(stderr.String(), tc.wantError) {
				t.Fatalf("expected clear visibility refusal in stderr, got: %s", stderr.String())
			}
		})
	}
}

func testRawContextInputs(t *testing.T, repoDir string, loader *configloader.Loader) {
	t.Helper()
	cli := dispatchCLI{loader: loader, repoDir: repoDir, slug: "acme/app"}
	repoMeta := map[string]domain.RepositoryMetadata{
		"acme/app":         {ID: 100, Visibility: "private", Private: true},
		"acme/shared-lib":  {ID: 200, Visibility: "private", Private: true},
		"acme/public-docs": {ID: 300, Visibility: "public", Private: false},
	}

	for name, args := range map[string][]string{
		"standalone raw context_repo_ids without context_repos":  {"--capability", "audit", "--input", "context_repo_ids=99999"},
		"raw context_repo_ids paired with raw context_repos":     {"--capability", "audit", "--input", "context_repos=acme/public-docs", "--input", "context_repo_ids=99999"},
		"raw context_repo_ids paired with a --context-repo flag": {"--capability", "audit", "--context-repo", "acme/public-docs", "--input", "context_repo_ids=99999"},
	} {
		t.Run("spoofed IDs are rejected/"+name, func(t *testing.T) {
			disp := &fakeDispatcher{repoMeta: repoMeta}
			if run := cli.run(disp, args...); !run.refusedWith("cannot be set via --input") {
				t.Fatalf("got %+v, want a refusal with %q", run, "cannot be set via --input")
			}
			if len(disp.dispatched) != 0 {
				t.Fatalf("DispatchWorkflow must not be called on spoofed context_repo_ids")
			}
		})
	}

	for name, tc := range map[string]struct {
		rawInput  string
		wantRepos string
		wantIDs   string
	}{
		"JSON array with duplicate and self-reference": {
			rawInput:  `context_repos=["acme/shared-lib","acme/app","acme/shared-lib"]`,
			wantRepos: "acme/shared-lib",
			wantIDs:   "200",
		},
		"comma list with duplicate": {
			rawInput:  "context_repos=acme/shared-lib,acme/shared-lib",
			wantRepos: "acme/shared-lib",
			wantIDs:   "200",
		},
		"self-only raw list clears context_repos and context_repo_ids": {
			rawInput: "context_repos=acme/app",
		},
	} {
		t.Run("raw context_repos/"+name, func(t *testing.T) {
			disp := &fakeDispatcher{repoMeta: repoMeta}
			rep := cli.run(disp, "--capability", "audit", "--input", tc.rawInput, "--dry-run", "--json").report(t, domain.ExitOK)
			if rep.Inputs["context_repos"] != tc.wantRepos || rep.Inputs["context_repo_ids"] != tc.wantIDs {
				t.Fatalf("inputs = %+v, want repos=%q ids=%q", rep.Inputs, tc.wantRepos, tc.wantIDs)
			}
		})
	}

	t.Run("raw --input context_repos cannot bypass public->private guard", func(t *testing.T) {
		disp := &fakeDispatcher{
			repoMeta: map[string]domain.RepositoryMetadata{
				"acme/public-app": {ID: 101, Visibility: "public", Private: false},
				"acme/secret-lib": {ID: 999, Visibility: "private", Private: true},
			},
		}
		publicCLI := dispatchCLI{loader: loader, repoDir: repoDir, slug: "acme/public-app"}
		if run := publicCLI.run(disp, "--capability", "audit", "--input", "context_repos=acme/secret-lib"); !run.refusedWith("refusing to attach private context repository") {
			t.Fatalf("got %+v, want a refusal with %q", run, "refusing to attach private context repository")
		}
	})
}

func codeAuditDryRun(t *testing.T) func(args ...string) dispatchRun {
	t.Helper()
	repoDir, loader := setupDispatchFixture(t, "")
	cli := dispatchCLI{loader: loader, repoDir: repoDir, slug: "acme/app"}
	return func(args ...string) dispatchRun {
		return cli.run(&fakeDispatcher{}, append([]string{"--workflow", "worker.yml", "--capability", "code-audit", "--dry-run", "--json"}, args...)...)
	}
}

func TestDispatchLimitsThePromptLength(t *testing.T) {
	dryRun := codeAuditDryRun(t)
	longest := strings.Repeat("a", dispatch.MaxInstructionsLen)

	rep := dryRun("--instructions", longest).report(t, domain.ExitOK)
	if got := rep.Inputs["task_instructions"]; got != longest {
		t.Fatalf("task_instructions has %d characters, want %d unchanged", len(got), len(longest))
	}
	if run := dryRun("--instructions", longest+"a"); !run.refusedWith("exceed maximum length of 4000") {
		t.Fatalf("got %+v, want a refusal with %q", run, "exceed maximum length of 4000")
	}
	if run := dryRun("--input", "task_instructions="+longest+"a"); !run.refusedWith("exceed maximum length of 4000") {
		t.Fatalf("got %+v, want a refusal with %q", run, "exceed maximum length of 4000")
	}
}

func TestDispatchSerializesPrefetchURLsWithNewlines(t *testing.T) {
	dryRun := codeAuditDryRun(t)
	const want = "https://docs.github.com/en/actions\nhttps://developer.mozilla.org/en-US/docs/Web"

	for name, args := range map[string][]string{
		"one flag per URL": {"--prefetch-url", "https://docs.github.com/en/actions", "--prefetch-url", "https://developer.mozilla.org/en-US/docs/Web"},
		"raw lines":        {"--input", "prefetch_urls=  https://docs.github.com/en/actions \r\n https://developer.mozilla.org/en-US/docs/Web  "},
		"raw JSON array":   {"--input", `prefetch_urls=["https://docs.github.com/en/actions","https://developer.mozilla.org/en-US/docs/Web"]`},
	} {
		t.Run(name, func(t *testing.T) {
			rep := dryRun(args...).report(t, domain.ExitOK)
			if got := rep.Inputs["prefetch_urls"]; got != want {
				t.Fatalf("prefetch_urls = %q, want %q", got, want)
			}
		})
	}
}

func TestDispatchRefusesInvalidPrefetchURLs(t *testing.T) {
	dryRun := codeAuditDryRun(t)
	var tooMany []string
	for i := range dispatch.MaxPrefetchURLs + 1 {
		tooMany = append(tooMany, fmt.Sprintf("https://docs.github.com/%d", i))
	}

	for url, want := range map[string]string{
		"http://docs.github.com/en/actions":                    "only https: URLs are permitted",
		"https://docs.github.com/a,https://docs.github.com/b":  "commas are not allowed",
		"https://user:pass@docs.github.com/en":                 "embedded credentials are not permitted",
		"https://docs.github.com/en\tactions":                  "must not contain control characters or whitespace",
		"https://docs.github.com/en actions":                   "must not contain control characters or whitespace",
		"https:opaque.example/path":                            "expected an HTTPS URL",
		"not-a-url":                                            "expected an HTTPS URL",
		"https://docs.github.com/\x00":                         "must not contain control characters",
		`["https://docs.github.com/en"`:                        "invalid --prefetch-url JSON array",
		strings.Join(tooMany, "\n"):                            "too many --prefetch-url entries (11): maximum is 10",
		"https://docs.github.com/" + strings.Repeat("a", 4096): "serialized prefetch URLs exceed maximum length of 4096 characters",
	} {
		if run := dryRun("--prefetch-url", url); !run.refusedWith(want) {
			t.Errorf("got %+v, want a refusal with %q", run, want)
		}
	}
}

func TestDispatchRefusesAFlagTogetherWithItsRawInput(t *testing.T) {
	dryRun := codeAuditDryRun(t)
	for want, args := range map[string][]string{
		"pass --context-repo OR --input context_repos=..., not both": {"--context-repo", "acme/docs", "--input", "context_repos=acme/docs"},
		"pass --prefetch-url OR --input prefetch_urls=..., not both": {"--prefetch-url", "https://docs.github.com", "--input", "prefetch_urls=https://docs.github.com"},
	} {
		if run := dryRun(args...); !run.refusedWith(want) {
			t.Errorf("got %+v, want a refusal with %q", run, want)
		}
	}
}

func TestDispatchRefusesUnusableContextRepos(t *testing.T) {
	repoDir, loader := setupDispatchFixture(t, "")
	cli := dispatchCLI{loader: loader, repoDir: repoDir, slug: "acme/app"}
	known := domain.RepositoryMetadata{ID: 1, Visibility: "public"}

	for name, tc := range map[string]struct {
		flag            string
		target, context domain.RepositoryMetadata
		want            string
	}{
		"too many":                   {"acme/a,acme/b,acme/c,acme/d,acme/e,acme/f", known, known, "too many --context-repo entries (6): maximum is 5"},
		"invalid JSON array":         {`["acme/docs"`, known, known, "invalid --context-repo JSON array"},
		"current directory as name":  {"acme/.", known, known, `invalid --context-repo "acme/." (expected owner/repo without path traversal)`},
		"parent directory in name":   {"acme/a..b", known, known, `invalid --context-repo "acme/a..b"`},
		"target without ID":          {"acme/docs", domain.RepositoryMetadata{Visibility: "public"}, known, `target repository "acme/app" returned invalid numeric id 0`},
		"target without visibility":  {"acme/docs", domain.RepositoryMetadata{ID: 1}, known, `target repository "acme/app" returned unknown visibility (failing closed)`},
		"context without ID":         {"acme/docs", known, domain.RepositoryMetadata{Visibility: "public"}, `context repository "acme/docs" returned invalid numeric id 0`},
		"context without visibility": {"acme/docs", known, domain.RepositoryMetadata{ID: 1}, `context repository "acme/docs" returned unknown visibility (failing closed)`},
	} {
		t.Run(name, func(t *testing.T) {
			disp := &fakeDispatcher{repoMeta: map[string]domain.RepositoryMetadata{"acme/app": tc.target, "acme/docs": tc.context}}
			run := cli.run(disp, "--workflow", "worker.yml", "--capability", "code-audit", "--context-repo", tc.flag)
			if !run.refusedWith(tc.want) {
				t.Errorf("got %+v, want a refusal with %q", run, tc.want)
			}
		})
	}
}
