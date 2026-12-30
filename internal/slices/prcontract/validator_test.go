package prcontract_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/prcontract"
)

type staticDescriber struct {
	cfg domain.PreflightConfig
}

func (s staticDescriber) Load(_ string) (domain.PreflightConfig, error) {
	return s.cfg, nil
}

func TestPRContractCLI(t *testing.T) {
	tmpDir := t.TempDir()
	titlePath := filepath.Join(tmpDir, "title.txt")
	bodyPath := filepath.Join(tmpDir, "body.md")
	if err := os.WriteFile(titlePath, []byte("feat(cli): add validator\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bodyPath, []byte("Closes #42\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := domain.PreflightConfig{
		RepoRoot: tmpDir,
		Contract: domain.DefaultPullRequestContract(),
	}

	runPR := func(t *testing.T, wantCode int, stdin string, args ...string) (string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := prcontract.RunCLI(
			args,
			prcontract.CommandDeps{
				Describer: staticDescriber{cfg: cfg},
				Renderer:  renderer.New(),
				Stdin:     strings.NewReader(stdin),
				Stdout:    &stdout,
				Stderr:    &stderr,
				WorkDir:   tmpDir,
			},
		)
		if code != wantCode {
			t.Fatalf("exit code = %d, want %d; stdout=%s stderr=%s", code, wantCode, stdout.String(), stderr.String())
		}
		return stdout.String(), stderr.String()
	}

	t.Run("title-file and body-file JSON pass", func(t *testing.T) {
		stdout, _ := runPR(t, domain.ExitOK, "", "--title-file", titlePath, "--body-file", bodyPath, "--json")
		if !strings.Contains(stdout, `"ok": true`) {
			t.Fatalf("expected JSON ok=true, got %s", stdout)
		}
	})

	t.Run("stdin body fails negated closer", func(t *testing.T) {
		stdout, _ := runPR(t, domain.ExitFindings, "This does not close #99\n", "--title", "feat: test", "--stdin")
		if !strings.Contains(stdout, domain.RuleNegatedClosingKeyword) {
			t.Fatalf("expected negated closer diagnostic, got %s", stdout)
		}
	})

	t.Run("single-dash flags work via FlagSet.Visit", func(t *testing.T) {
		runPR(t, domain.ExitOK, "", "-title", "feat: ok", "-body", "Closes #7")
	})

	t.Run("flag-like value in --title does not falsely mark --body-file as set", func(t *testing.T) {
		stdout, stderr := runPR(t, domain.ExitFindings, "", "--title", "--body-file", "--body", "Closes #7")
		if strings.Contains(stderr, "pass at most one of") {
			t.Fatalf("flag value '--body-file' must not trigger body-file mutual exclusion: stderr=%s", stderr)
		}
		if !strings.Contains(stdout, domain.RuleTitleNotConventional) {
			t.Fatalf("expected title-not-conventional diagnostic, got stdout=%s", stdout)
		}
	})

	for name, args := range map[string][]string{
		"both title and title-file":    {"--title", "feat: a", "--title-file", titlePath, "--body", "Closes #1"},
		"neither title nor title-file": {"--body", "Closes #1"},
		"both body and body-file":      {"--title", "feat: a", "--body", "Closes #1", "--body-file", bodyPath},
		"both body and stdin":          {"--title", "feat: a", "--body", "Closes #1", "--stdin"},
		"both body-file and stdin":     {"--title", "feat: a", "--body-file", bodyPath, "--stdin"},
	} {
		t.Run("mutual exclusion enforced for title and body flags/"+name, func(t *testing.T) {
			runPR(t, domain.ExitConfigError, "Closes #1\n", args...)
		})
	}
}
