package prcontract_test

import (
	"bytes"
	"context"
	"errors"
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

type noRemote struct{}

func (noRemote) ResolveSlug(context.Context, string) (string, error) {
	return "", errors.New("no remote")
}

func runPR(t *testing.T, wantCode int, stdin string, args ...string) (string, string) {
	t.Helper()
	workDir := t.TempDir()
	cfg := domain.PreflightConfig{
		RepoRoot: workDir,
		Contract: domain.DefaultPullRequestContract(),
		Evidence: domain.EvidenceContract{
			PullRequestGuidance: "Publish it.",
			WrongPlaces:         []domain.WrongPlace{{Rule: "No storage.", Patterns: []string{"{repository}/releases/download/\\S+"}}},
		},
	}
	var stdout, stderr bytes.Buffer
	code := prcontract.RunCLI(
		context.Background(),
		args,
		prcontract.CommandDeps{
			Describer:    staticDescriber{cfg: cfg},
			SlugResolver: noRemote{},
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(stdin),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      workDir,
			EnvLookup:    func(name string) string { return map[string]string{"GITHUB_REPOSITORY": "acme/widget"}[name] },
		},
	)
	if code != wantCode {
		t.Fatalf("exit code = %d, want %d; stdout=%s stderr=%s", code, wantCode, stdout.String(), stderr.String())
	}
	return stdout.String(), stderr.String()
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPRContractCLIReadsTitleAndBody(t *testing.T) {
	t.Run("title-file and body-file JSON pass", func(t *testing.T) {
		titlePath := writeFile(t, "title.txt", "feat(cli): add validator\n")
		bodyPath := writeFile(t, "body.md", "Closes #42\n")
		stdout, _ := runPR(t, domain.ExitOK, "", "--title-file", titlePath, "--body-file", bodyPath, "--json")
		if !strings.Contains(stdout, `"ok": true`) {
			t.Fatalf("expected JSON ok=true, got %s", stdout)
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
}

func TestPRContractCLIReportsFindingsInTheBody(t *testing.T) {
	t.Run("stdin body fails negated closer", func(t *testing.T) {
		stdout, _ := runPR(t, domain.ExitFindings, "This does not close #99\n", "--title", "feat: test", "--stdin")
		if !strings.Contains(stdout, domain.RuleNegatedClosingKeyword) {
			t.Fatalf("expected negated closer diagnostic, got %s", stdout)
		}
	})

	t.Run("evidence in a release of the repository named by the environment fails", func(t *testing.T) {
		stdout, _ := runPR(t, domain.ExitFindings, "Closes #1\n\nhttps://github.com/acme/widget/releases/download/v1/film.webm\n", "--title", "feat: test", "--stdin")
		if !strings.Contains(stdout, domain.RuleEvidenceMisplaced) || !strings.Contains(stdout, "fix: Publish it.") {
			t.Fatalf("expected the place for evidence, got %s", stdout)
		}
	})
}

func TestPRContractCLIRejectsConflictingOrMissingSources(t *testing.T) {
	titlePath := writeFile(t, "title.txt", "feat(cli): add validator\n")
	bodyPath := writeFile(t, "body.md", "Closes #42\n")
	const oneTitle = "pass at most one of --title or --title-file"
	const oneBody = "pass at most one of --body, --body-file, or --stdin"
	for name, tc := range map[string]struct {
		want string
		args []string
	}{
		"both title and title-file":    {oneTitle, []string{"--title", "feat: a", "--title-file", titlePath, "--body", "Closes #1"}},
		"neither title nor title-file": {"--title or --title-file is required", []string{"--body", "Closes #1"}},
		"both body and body-file":      {oneBody, []string{"--title", "feat: a", "--body", "Closes #1", "--body-file", bodyPath}},
		"both body and stdin":          {oneBody, []string{"--title", "feat: a", "--body", "Closes #1", "--stdin"}},
		"both body-file and stdin":     {oneBody, []string{"--title", "feat: a", "--body-file", bodyPath, "--stdin"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, stderr := runPR(t, domain.ExitConfigError, "Closes #1\n", tc.args...)
			if !strings.Contains(stderr, tc.want) {
				t.Fatalf("stderr = %s, want %q", stderr, tc.want)
			}
		})
	}
}
