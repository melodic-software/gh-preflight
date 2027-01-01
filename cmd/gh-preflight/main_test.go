package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/servicerules"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

type rootRun struct {
	code           int
	stdout, stderr string
}

func runRoot(t *testing.T, workDir string, env map[string]string, args ...string) rootRun {
	t.Helper()
	emptyConfigHome := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, cliEnv{
		workDir: workDir,
		stdin:   strings.NewReader(""),
		stdout:  &stdout,
		stderr:  &stderr,
		envLookup: func(key string) string {
			if value, ok := env[key]; ok || key != "XDG_CONFIG_HOME" {
				return value
			}
			return emptyConfigHome
		},
	})
	return rootRun{code, stdout.String(), stderr.String()}
}

func TestRootRouterCommands(t *testing.T) {
	tmp := t.TempDir()
	for name, tc := range map[string]struct {
		args     []string
		wantExit int
		wantText string
	}{
		"help":       {[]string{"--help"}, domain.ExitOK, "gh preflight"},
		"version":    {[]string{"--version"}, domain.ExitOK, "gh-preflight "},
		"describe":   {[]string{"describe", "--repo", tmp, "--json"}, domain.ExitOK, `"schemaVersion": "gh-preflight.v1"`},
		"pr":         {[]string{"pr", "--repo", tmp, "--title", "feat: demo", "--body", "Closes #1"}, domain.ExitOK, ""},
		"issue help": {[]string{"issue", "--help"}, domain.ExitOK, "gh preflight issue"},
		"peers help": {[]string{"peers", "--help"}, domain.ExitOK, "gh preflight peers"},
	} {
		t.Run(name, func(t *testing.T) {
			got := runRoot(t, tmp, nil, tc.args...)
			if got.code != tc.wantExit || !strings.Contains(got.stdout, tc.wantText) {
				t.Fatalf("got %+v, want exit code %d and %q", got, tc.wantExit, tc.wantText)
			}
		})
	}
}

func TestUnknownCommandIsRefusedWithTheHelp(t *testing.T) {
	got := runRoot(t, t.TempDir(), nil, "unknown-cmd", "--help")
	want := rootRun{domain.ExitConfigError, "", "gh-preflight: unknown command \"unknown-cmd\"\n\n" + rootUsage}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestDescribeListsTheStaticAnalysisProviders(t *testing.T) {
	tmp := t.TempDir()
	got := runRoot(t, tmp, nil, "describe", "--repo", tmp, "--json")
	for _, id := range []string{"yamllint", "tombi", "json-syntax", "hadolint"} {
		if !strings.Contains(got.stdout, `"id": "`+id+`"`) {
			t.Errorf("describe missing built-in %s", id)
		}
	}
}

func TestRepositoryProvidersAreTrustedByEnvironment(t *testing.T) {
	repoDir := t.TempDir()
	preflight := `{"schemaVersion":"preflight.provider.v1","providers":[{"id":"repo-demo","command":["true"],"matchGlobs":["**/*"]}]}`
	if err := os.WriteFile(filepath.Join(repoDir, ".preflight.json"), []byte(preflight), 0o600); err != nil {
		t.Fatal(err)
	}

	got := runRoot(t, repoDir, nil, "describe", "--repo", repoDir, "--json")
	if got.code != domain.ExitOK || !strings.Contains(got.stdout, `"trusted": false`) {
		t.Fatalf("got %+v, want repo-demo with trusted=false", got)
	}
	got = runRoot(t, repoDir, map[string]string{"GH_PREFLIGHT_TRUST_REPO_PROVIDERS": "1"}, "describe", "--repo", repoDir, "--json")
	if got.code != domain.ExitOK || !strings.Contains(got.stdout, "repo-demo") || strings.Contains(got.stdout, `"trusted": false`) {
		t.Fatalf("got %+v, want repo-demo with trusted=true", got)
	}
}

func TestJobsFlagOverridesTheEnvironment(t *testing.T) {
	tmp := t.TempDir()
	invalidJobs := map[string]string{"GH_PREFLIGHT_JOBS": "invalid"}

	got := runRoot(t, tmp, invalidJobs, "check", "--repo", tmp)
	if got.code != domain.ExitConfigError || !strings.Contains(got.stderr, "GH_PREFLIGHT_JOBS") {
		t.Fatalf("got %+v, want a refusal that names GH_PREFLIGHT_JOBS", got)
	}
	got = runRoot(t, tmp, invalidJobs, "check", "--repo", tmp, "--jobs", "2")
	if strings.Contains(got.stderr, "GH_PREFLIGHT_JOBS") || strings.Contains(got.stderr, "--jobs") {
		t.Fatalf("got %+v, want --jobs 2 to override GH_PREFLIGHT_JOBS", got)
	}
}

func TestRootWorkDirFlag(t *testing.T) {
	tmp := t.TempDir()
	wt := filepath.Join(tmp, "nested", "worktree")
	if err := os.MkdirAll(filepath.Join(wt, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".github", "PULL_REQUEST_TEMPLATE.md"), []byte("## Summary\n\n## Fix\n\n## Related\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := runRoot(t, tmp, nil, "-C", "nested", "-C=worktree", "describe", "--json")
	if got.code != domain.ExitOK || !strings.Contains(got.stdout, `"Fix"`) || !strings.Contains(got.stdout, `"Related"`) {
		t.Fatalf("got %+v, want the sections of the worktree template", got)
	}
	got = runRoot(t, tmp, nil, "-C"+wt, "pr", "scaffold")
	if got.code != domain.ExitOK || !strings.Contains(got.stdout, "## Fix") || !strings.Contains(got.stdout, "## Related") {
		t.Fatalf("got %+v, want the sections of the worktree template", got)
	}
	got = runRoot(t, tmp, nil, "-C", filepath.Join(tmp, "does-not-exist"), "describe")
	if got.code != domain.ExitConfigError {
		t.Fatalf("got %+v, want exit code %d", got, domain.ExitConfigError)
	}
}

func cloneOfTopic(t *testing.T, cloneArgs ...string) string {
	t.Helper()
	root := t.TempDir()
	origin, clone := filepath.Join(root, "origin"), filepath.Join(root, "clone")
	for key, value := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "Test", "GIT_AUTHOR_EMAIL": "test@example.com",
		"GIT_COMMITTER_NAME": "Test", "GIT_COMMITTER_EMAIL": "test@example.com",
	} {
		t.Setenv(key, value)
	}
	gitIn(t, root, "init", "--quiet", "--initial-branch", "trunk", origin)
	gitIn(t, origin, "commit", "--quiet", "--allow-empty", "--message", "initial")
	gitIn(t, origin, "switch", "--quiet", "--create", "topic")
	if err := os.WriteFile(filepath.Join(origin, "changed.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, origin, "add", ".")
	gitIn(t, origin, "commit", "--quiet", "--message", "change")
	gitIn(t, root, append(append([]string{"clone", "--quiet", "--branch", "topic"}, cloneArgs...), origin, clone)...)
	return clone
}

func followGitAdvice(t *testing.T, dir, advice string) {
	t.Helper()
	advised := 0
	for line := range strings.Lines(advice) {
		if command, ok := strings.CutPrefix(strings.TrimSpace(line), "git "); ok {
			gitIn(t, dir, strings.Fields(strings.ReplaceAll(command, "<branch>", "trunk"))...)
			advised++
		}
	}
	if advised == 0 {
		t.Fatalf("no command to run in %q", advice)
	}
}

func TestCheckChangedStopsWithoutABaseUntilItsAdviceIsFollowed(t *testing.T) {
	for name, tc := range map[string]struct {
		baseArgs []string
		wantErr  string
	}{
		"no base named":      {wantErr: "this clone has none of origin/HEAD"},
		"named base missing": {baseArgs: []string{"--base", "trunk"}, wantErr: "this clone has no trunk or origin/trunk"},
	} {
		t.Run(name, func(t *testing.T) {
			clone := cloneOfTopic(t, "--single-branch")
			check := func() rootRun {
				return runRoot(t, clone, nil, append([]string{"check", "--changed", "--only", "line-endings"}, tc.baseArgs...)...)
			}

			got := check()
			if got.code != domain.ExitConfigError || got.stdout != "" || !strings.Contains(got.stderr, tc.wantErr) || !strings.Contains(got.stderr, "--base <ref>") {
				t.Fatalf("got %+v, want exit code %d and %q", got, domain.ExitConfigError, tc.wantErr)
			}

			followGitAdvice(t, clone, got.stderr)
			if got := check(); got.code != domain.ExitOK || !strings.Contains(got.stdout, "base: origin/trunk), files=1") {
				t.Errorf("after the advised commands got %+v, want one changed file", got)
			}
		})
	}
}

func TestCheckChangedComparesWithABaseThatOnlyOriginHas(t *testing.T) {
	got := runRoot(t, cloneOfTopic(t), nil, "check", "--changed", "--only", "line-endings", "--base", "trunk")
	if got.code != domain.ExitOK || !strings.Contains(got.stdout, "base: origin/trunk), files=1") {
		t.Errorf("got %+v, want one changed file compared with origin/trunk", got)
	}
}

func TestCheckChangedHandsNewFilesToAnExternalCheckUnlessIgnored(t *testing.T) {
	clone := cloneOfTopic(t)
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(t.TempDir(), "manifest.json")
	for path, content := range map[string]string{
		manifest: fmt.Sprintf(`{"schemaVersion":"preflight.provider.v1","providers":[{"id":"echo","matchGlobs":["**/*"],"command":[%q,%q,%q]}]}`, program, fakeProvider, echoesInput),
		filepath.Join(clone, ".git", "info", "exclude"): "ignored.txt\n",
		filepath.Join(clone, "ignored.txt"):             "ignored\n",
		filepath.Join(clone, "new.txt"):                 "new\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, state := range []string{"untracked", "staged"} {
		if state == "staged" {
			gitIn(t, clone, "add", "new.txt")
		}
		got := runRoot(t, clone, map[string]string{"GH_PREFLIGHT_PROVIDERS": manifest}, "check", "--changed", "--base", "trunk", "--only", "echo", "--json")
		var summary domain.RunSummary
		if err := json.Unmarshal([]byte(got.stdout), &summary); err != nil || len(summary.Diagnostics) != 1 {
			t.Fatalf("with a new file that is %s got %+v (%v), want one diagnostic", state, got, err)
		}
		if handed, want := summary.Diagnostics[0].Message, "changed.txt\nnew.txt\n"; handed != want {
			t.Errorf("with a new file that is %s the check got %q, want %q", state, handed, want)
		}
	}
}

func TestRunningServiceRulesAreCheckedOnlyWhenConfigured(t *testing.T) {
	const configured = `{"runningServiceRules":{"address":"https://service.example","file":"service.json","schemaRepository":"acme/rules","schemaPath":"service.schema.json"}}`
	for userConfig, want := range map[string]bool{configured: true, `{}`: false} {
		configHome := t.TempDir()
		configPath := filepath.Join(configHome, "gh-preflight", "config.json")
		if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(configPath, []byte(userConfig), 0o600); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		code := run(context.Background(), []string{"describe", "--json"}, cliEnv{
			workDir: t.TempDir(),
			stdout:  &out,
			stderr:  &errOut,
			envLookup: func(key string) string {
				if key == "XDG_CONFIG_HOME" {
					return configHome
				}
				return ""
			},
		})
		if code != domain.ExitOK {
			t.Fatalf("describe exit = %d stderr=%s", code, errOut.String())
		}
		if got := strings.Contains(out.String(), servicerules.CheckID); got != want {
			t.Fatalf("with user config %s: check listed = %t, want %t", userConfig, got, want)
		}
	}
}
