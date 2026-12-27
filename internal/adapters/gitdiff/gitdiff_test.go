package gitdiff_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/gitdiff"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func runGitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.invalid",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestGitChangeDetectorAndLineEndings(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}

	repo := t.TempDir()
	runGitCmd(t, repo, "init", "-b", "main")
	runGitCmd(t, repo, "config", "core.autocrlf", "false")

	if err := os.WriteFile(filepath.Join(repo, "clean.txt"), []byte("line1\nline2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "crlf.txt"), []byte("line1\r\nline2\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "add", ".")
	runGitCmd(t, repo, "commit", "-m", "initial")

	// Create feature branch with committed, staged, unstaged, and untracked changes.
	runGitCmd(t, repo, "checkout", "-b", "feat/test")
	if err := os.WriteFile(filepath.Join(repo, "committed.txt"), []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "add", "committed.txt")
	runGitCmd(t, repo, "commit", "-m", "feat: add committed file")

	if err := os.WriteFile(filepath.Join(repo, "staged.txt"), []byte("staged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "add", "staged.txt")

	if err := os.WriteFile(filepath.Join(repo, "clean.txt"), []byte("line1\nmodified\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked-crlf.txt"), []byte("bad\r\nline\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	detector := gitdiff.NewGitChangeDetector()
	changed, base, err := detector.ChangedFiles(context.Background(), repo, "main")
	if err != nil {
		t.Fatalf("ChangedFiles() error: %v", err)
	}
	if base != "main" {
		t.Fatalf("resolved base = %q, want main", base)
	}
	wantChanged := []string{"clean.txt", "committed.txt", "staged.txt", "untracked-crlf.txt", "untracked.txt"}
	if !reflect.DeepEqual(changed, wantChanged) {
		t.Fatalf("ChangedFiles() = %v, want %v", changed, wantChanged)
	}

	// Verify line-endings catches tracked crlf.txt AND untracked-crlf.txt while ignoring clean.txt.
	eolProvider := gitdiff.NewLineEndingsProvider()
	repoCtx := domain.RepoContext{RepoRoot: repo}
	if probe := eolProvider.Probe(context.Background(), repoCtx); !probe.Available {
		t.Fatalf("expected git line-endings probe available, got %+v", probe)
	}
	diags, err := eolProvider.Run(context.Background(), []string{"clean.txt", "crlf.txt", "untracked-crlf.txt"}, repoCtx)
	if err != nil {
		t.Fatalf("LineEndingsProvider.Run() error: %v", err)
	}
	domain.SortDiagnostics(diags)
	if len(diags) != 2 || diags[0].File != "crlf.txt" || diags[1].File != "untracked-crlf.txt" {
		t.Fatalf("expected 2 CRLF diagnostics (crlf.txt + untracked-crlf.txt), got %+v", diags)
	}
}

func TestParseGitEOLOutputRespectsAttributes(t *testing.T) {
	sample := "" +
		"i/lf    w/lf    attr/                  \tok.go\x00" +
		"i/crlf  w/crlf  attr/text eol=crlf     \twin.cmd\x00" +
		"i/-text w/-text attr/binary            \timg.png\x00" +
		"i/mixed w/lf    attr/                  \tbad.sh\x00" +
		"i/      w/crlf  attr/                  \tuntracked.txt\x00"
	diags := gitdiff.ParseGitEOLOutput(sample)
	if len(diags) != 2 || diags[0].File != "bad.sh" || diags[1].File != "untracked.txt" {
		t.Fatalf("expected bad.sh and untracked.txt flagged, got %+v", diags)
	}
}
