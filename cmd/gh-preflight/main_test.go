package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestRootRouterCommands(t *testing.T) {
	tmp := t.TempDir()
	runCmd := func(args []string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), args, cliEnv{
			workDir: tmp,
			stdin:   strings.NewReader(""),
			stdout:  &out,
			stderr:  &errBuf,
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
}
