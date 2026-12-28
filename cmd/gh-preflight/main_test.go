package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/servicerules"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestRootRouterCommands(t *testing.T) {
	tmp := t.TempDir()
	isolatedXDG := filepath.Join(tmp, "empty-xdg")
	isolatedEnv := func(overrides map[string]string) func(string) string {
		return func(key string) string {
			if v, ok := overrides[key]; ok {
				return v
			}
			if key == "XDG_CONFIG_HOME" {
				return isolatedXDG
			}
			return ""
		}
	}
	runCmd := func(args []string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), args, cliEnv{
			workDir:   tmp,
			stdin:     strings.NewReader(""),
			stdout:    &out,
			stderr:    &errBuf,
			envLookup: isolatedEnv(nil),
		})
		return code, out.String(), errBuf.String()
	}

	t.Run("help and version", func(t *testing.T) {
		code, out, _ := runCmd([]string{"--help"})
		if code != domain.ExitOK {
			t.Fatalf("help exit = %d", code)
		}
		if !strings.Contains(out, "gh preflight") {
			t.Fatalf("unexpected help output: %s", out)
		}

		code, out, _ = runCmd([]string{"--version"})
		if code != domain.ExitOK {
			t.Fatalf("version exit = %d", code)
		}
		if !strings.Contains(out, "gh-preflight ") {
			t.Fatalf("unexpected version output: %s", out)
		}
	})

	t.Run("describe on clean repo", func(t *testing.T) {
		code, out, errOut := runCmd([]string{"describe", "--repo", tmp, "--json"})
		if code != domain.ExitOK {
			t.Fatalf("describe exit = %d stderr=%s", code, errOut)
		}
		if !strings.Contains(out, `"schemaVersion": "gh-preflight.v1"`) {
			t.Fatalf("unexpected describe output: %s", out)
		}
		assertStaticAnalysisProviders(t, out)
	})

	t.Run("pr validation via root router", func(t *testing.T) {
		code, out, errOut := runCmd([]string{"pr", "--repo", tmp, "--title", "feat: demo", "--body", "Closes #1"})
		if code != domain.ExitOK {
			t.Fatalf("pr exit = %d stdout=%s stderr=%s", code, out, errOut)
		}
	})

	t.Run("unknown command exits 2", func(t *testing.T) {
		code, _, _ := runCmd([]string{"unknown-cmd"})
		if code != domain.ExitConfigError {
			t.Fatalf("unknown exit = %d, want %d", code, domain.ExitConfigError)
		}
	})

	t.Run("issue and dispatch help via root router", func(t *testing.T) {
		code, out, errOut := runCmd([]string{"issue", "--help"})
		if code != domain.ExitOK {
			t.Fatalf("issue --help exit = %d stderr=%s", code, errOut)
		}
		if !strings.Contains(out, "gh preflight issue") {
			t.Fatalf("unexpected issue help: %s", out)
		}

		code, out, errOut = runCmd([]string{"dispatch", "--help"})
		if code != domain.ExitOK {
			t.Fatalf("dispatch --help exit = %d stderr=%s", code, errOut)
		}
		if !strings.Contains(out, "gh preflight dispatch") {
			t.Fatalf("unexpected dispatch help: %s", out)
		}

		code, out, errOut = runCmd([]string{"peers", "--help"})
		if code != domain.ExitOK {
			t.Fatalf("peers --help exit = %d stderr=%s", code, errOut)
		}
		if !strings.Contains(out, "gh preflight peers") {
			t.Fatalf("unexpected peers help: %s", out)
		}
	})

	t.Run("root -C flag changes working directory for describe, pr scaffold, and rejects invalid dir", func(t *testing.T) {
		wt := filepath.Join(tmp, "nested", "worktree")
		if err := os.MkdirAll(filepath.Join(wt, ".github"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wt, ".github", "PULL_REQUEST_TEMPLATE.md"), []byte("## Summary\n\n## Fix\n\n## Related\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Chained -C (matching git -C semantics) with describe.
		code, out, errOut := runCmd([]string{"-C", "nested", "-C=worktree", "describe", "--json"})
		if code != domain.ExitOK {
			t.Fatalf("-C describe exit = %d stderr=%s", code, errOut)
		}
		if !strings.Contains(out, `"Fix"`) || !strings.Contains(out, `"Related"`) {
			t.Fatalf("expected worktree template sections in describe output:\n%s", out)
		}

		// Attached -C<dir> with pr scaffold.
		code, out, errOut = runCmd([]string{"-C" + wt, "pr", "scaffold"})
		if code != domain.ExitOK {
			t.Fatalf("-C pr scaffold exit = %d stderr=%s", code, errOut)
		}
		if !strings.Contains(out, "## Fix") || !strings.Contains(out, "## Related") {
			t.Fatalf("expected scaffold sections, got:\n%s", out)
		}

		// Nonexistent -C directory fails fast with ExitConfigError.
		code, _, errOut = runCmd([]string{"-C", filepath.Join(tmp, "does-not-exist"), "describe"})
		if code != domain.ExitConfigError {
			t.Fatalf("invalid -C exit = %d, want %d (stderr=%s)", code, domain.ExitConfigError, errOut)
		}
	})

	t.Run("GH_PREFLIGHT_TRUST_REPO_PROVIDERS env honored consistently in describe", func(t *testing.T) {
		repoDir := t.TempDir()
		preflight := `{"schemaVersion":"preflight.provider.v1","providers":[{"id":"repo-demo","command":["true"],"matchGlobs":["**/*"]}]}`
		if err := os.WriteFile(filepath.Join(repoDir, ".preflight.json"), []byte(preflight), 0o600); err != nil {
			t.Fatal(err)
		}

		// Without env var: repo-demo is untrusted.
		var outUntrusted, errUntrusted bytes.Buffer
		code := run(context.Background(), []string{"describe", "--repo", repoDir, "--json"}, cliEnv{
			workDir:   repoDir,
			stdin:     strings.NewReader(""),
			stdout:    &outUntrusted,
			stderr:    &errUntrusted,
			envLookup: isolatedEnv(nil),
		})
		if code != domain.ExitOK {
			t.Fatalf("describe untrusted exit=%d stderr=%s", code, errUntrusted.String())
		}
		if !strings.Contains(outUntrusted.String(), `"trusted": false`) {
			t.Fatalf("expected repo-demo trusted=false without env var:\n%s", outUntrusted.String())
		}

		// With GH_PREFLIGHT_TRUST_REPO_PROVIDERS=1: repo-demo is trusted.
		var outTrusted, errTrusted bytes.Buffer
		code = run(context.Background(), []string{"describe", "--repo", repoDir, "--json"}, cliEnv{
			workDir:   repoDir,
			stdin:     strings.NewReader(""),
			stdout:    &outTrusted,
			stderr:    &errTrusted,
			envLookup: isolatedEnv(map[string]string{"GH_PREFLIGHT_TRUST_REPO_PROVIDERS": "1"}),
		})
		if code != domain.ExitOK {
			t.Fatalf("describe trusted exit=%d stderr=%s", code, errTrusted.String())
		}
		if strings.Contains(outTrusted.String(), `"trusted": false`) {
			t.Fatalf("expected repo-demo trusted=true with GH_PREFLIGHT_TRUST_REPO_PROVIDERS=1:\n%s", outTrusted.String())
		}
	})

	t.Run("GH_PREFLIGHT_JOBS env wired through root router and overridden by --jobs", func(t *testing.T) {
		var outBad, errBad bytes.Buffer
		code := run(context.Background(), []string{"check", "--repo", tmp}, cliEnv{
			workDir:   tmp,
			stdin:     strings.NewReader(""),
			stdout:    &outBad,
			stderr:    &errBad,
			envLookup: isolatedEnv(map[string]string{"GH_PREFLIGHT_JOBS": "invalid"}),
		})
		if code != domain.ExitConfigError {
			t.Fatalf("check with invalid GH_PREFLIGHT_JOBS exit=%d, want %d; stderr=%s", code, domain.ExitConfigError, errBad.String())
		}
		if !strings.Contains(errBad.String(), "GH_PREFLIGHT_JOBS") {
			t.Fatalf("expected GH_PREFLIGHT_JOBS in stderr, got: %s", errBad.String())
		}

		// Explicit --jobs overrides invalid GH_PREFLIGHT_JOBS (passes flag/env validation).
		var outOverride, errOverride bytes.Buffer
		code = run(context.Background(), []string{"check", "--repo", tmp, "--jobs", "2"}, cliEnv{
			workDir:   tmp,
			stdin:     strings.NewReader(""),
			stdout:    &outOverride,
			stderr:    &errOverride,
			envLookup: isolatedEnv(map[string]string{"GH_PREFLIGHT_JOBS": "invalid"}),
		})
		if strings.Contains(errOverride.String(), "GH_PREFLIGHT_JOBS") || strings.Contains(errOverride.String(), "--jobs") {
			t.Fatalf("expected explicit --jobs 2 to override GH_PREFLIGHT_JOBS, got exit=%d stderr=%s", code, errOverride.String())
		}
	})
}

func assertStaticAnalysisProviders(t *testing.T, output string) {
	t.Helper()
	for _, id := range []string{"yamllint", "tombi", "hadolint"} {
		if !strings.Contains(output, `"id": "`+id+`"`) {
			t.Errorf("describe missing built-in %s", id)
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
