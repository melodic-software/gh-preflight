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

	runPR := func(args []string, stdin string) (int, string, string) {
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
		return code, stdout.String(), stderr.String()
	}

	t.Run("title-file and body-file JSON pass", func(t *testing.T) {
		code, stdout, stderr := runPR([]string{"--title-file", titlePath, "--body-file", bodyPath, "--json"}, "")
		if code != domain.ExitOK {
			t.Fatalf("expected ExitOK, got %d; stdout=%s stderr=%s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, `"ok": true`) {
			t.Fatalf("expected JSON ok=true, got %s", stdout)
		}
	})

	t.Run("stdin body fails negated closer", func(t *testing.T) {
		code, stdout, stderr := runPR([]string{"--title", "feat: test", "--stdin"}, "This does not close #99\n")
		if code != domain.ExitFindings {
			t.Fatalf("expected ExitFindings, got %d; stdout=%s stderr=%s", code, stdout, stderr)
		}
		if !strings.Contains(stdout, domain.RuleNegatedClosingKeyword) {
			t.Fatalf("expected negated closer diagnostic, got %s", stdout)
		}
	})

	t.Run("single-dash flags work via FlagSet.Visit", func(t *testing.T) {
		code, stdout, stderr := runPR([]string{"-title", "feat: ok", "-body", "Closes #7"}, "")
		if code != domain.ExitOK {
			t.Fatalf("expected ExitOK for single-dash -title/-body, got %d; stdout=%s stderr=%s", code, stdout, stderr)
		}
	})

	t.Run("flag-like value in --title does not falsely mark --body-file as set", func(t *testing.T) {
		code, stdout, stderr := runPR([]string{"--title", "--body-file", "--body", "Closes #7"}, "")
		if code != domain.ExitFindings {
			t.Fatalf("expected ExitFindings (invalid conventional title, NOT body-file conflict), got %d; stdout=%s stderr=%s", code, stdout, stderr)
		}
		if strings.Contains(stderr, "pass at most one of") {
			t.Fatalf("flag value '--body-file' must not trigger body-file mutual exclusion: stderr=%s", stderr)
		}
		if !strings.Contains(stdout, domain.RuleTitleNotConventional) {
			t.Fatalf("expected title-not-conventional diagnostic, got stdout=%s", stdout)
		}
	})

	t.Run("mutual exclusion enforced for title and body flags", func(t *testing.T) {
		cases := []struct {
			name string
			args []string
		}{
			{"both title and title-file", []string{"--title", "feat: a", "--title-file", titlePath, "--body", "Closes #1"}},
			{"neither title nor title-file", []string{"--body", "Closes #1"}},
			{"both body and body-file", []string{"--title", "feat: a", "--body", "Closes #1", "--body-file", bodyPath}},
			{"both body and stdin", []string{"--title", "feat: a", "--body", "Closes #1", "--stdin"}},
			{"both body-file and stdin", []string{"--title", "feat: a", "--body-file", bodyPath, "--stdin"}},
		}
		for _, tc := range cases {
			code, _, stderr := runPR(tc.args, "Closes #1\n")
			if code != domain.ExitConfigError {
				t.Fatalf("%s: expected ExitConfigError, got %d (stderr=%s)", tc.name, code, stderr)
			}
		}
	})
}
