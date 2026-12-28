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

func TestGitChangeDetectorAndLineEndings(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}

	repo := t.TempDir()
	gitdiff.RunTestGit(t, repo, "init", "-b", "main")
	gitdiff.RunTestGit(t, repo, "config", "core.autocrlf", "false")

	writeRepoFile(t, repo, "clean.txt", "line1\nline2\n")
	writeRepoFile(t, repo, "crlf.txt", "line1\r\nline2\r\n")
	gitdiff.RunTestGit(t, repo, "add", ".")
	gitdiff.RunTestGit(t, repo, "commit", "-m", "initial")

	// Create feature branch with committed, staged, unstaged, and untracked changes.
	gitdiff.RunTestGit(t, repo, "checkout", "-b", "feat/test")
	writeRepoFile(t, repo, "committed.txt", "ok\n")
	gitdiff.RunTestGit(t, repo, "add", "committed.txt")
	gitdiff.RunTestGit(t, repo, "commit", "-m", "feat: add committed file")

	writeRepoFile(t, repo, "staged.txt", "staged\n")
	gitdiff.RunTestGit(t, repo, "add", "staged.txt")

	writeRepoFile(t, repo, "clean.txt", "line1\nmodified\n")
	writeRepoFile(t, repo, "untracked.txt", "new\n")
	writeRepoFile(t, repo, "untracked-crlf.txt", "bad\r\nline\r\n")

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

func writeRepoFile(t *testing.T, repo, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
