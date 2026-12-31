package gitdiff_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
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

func TestChangedFilesNamesEachKindOfWorktreeChange(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) { gitdiff.RunTestGit(t, repo, args...) }
	git("init", "-b", "main")
	writeRepoFile(t, repo, ".gitignore", "ignored.txt\n")
	for _, name := range []string{"kept.txt", "deleted.txt", "removed.txt", "renamed from.txt", "staged then restored.txt"} {
		writeRepoFile(t, repo, name, "content of "+name+"\n")
	}
	git("add", ".")
	git("commit", "-m", "initial")

	if err := os.Remove(filepath.Join(repo, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	git("rm", "-q", "removed.txt")
	git("mv", "renamed from.txt", "renamed to.txt")
	writeRepoFile(t, repo, "staged then restored.txt", "other\n")
	git("add", "staged then restored.txt")
	writeRepoFile(t, repo, "staged then restored.txt", "content of staged then restored.txt\n")
	writeRepoFile(t, repo, "ignored.txt", "ignored\n")
	if err := os.MkdirAll(filepath.Join(repo, "new folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, repo, "new folder/é.txt", "new\n")

	changed, _, err := gitdiff.NewGitChangeDetector().ChangedFiles(context.Background(), repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"deleted.txt", "new folder/é.txt", "removed.txt", "renamed to.txt", "staged then restored.txt"}
	if !reflect.DeepEqual(changed, want) {
		t.Errorf("ChangedFiles() = %q, want %q", changed, want)
	}
}

func TestChangedFilesOnABranchWithoutACommit(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) { gitdiff.RunTestGit(t, repo, args...) }
	git("init", "-b", "main")
	writeRepoFile(t, repo, "of main.txt", "main\n")
	git("add", ".")
	git("commit", "-m", "initial")
	git("switch", "--orphan", "new")
	writeRepoFile(t, repo, "staged.txt", "staged\n")
	git("add", "staged.txt")
	writeRepoFile(t, repo, "untracked.txt", "untracked\n")

	changed, _, err := gitdiff.NewGitChangeDetector().ChangedFiles(context.Background(), repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"staged.txt", "untracked.txt"}; !reflect.DeepEqual(changed, want) {
		t.Errorf("ChangedFiles() = %q, want %q", changed, want)
	}
}

func TestChangedFilesFindsABaseOrSaysThatNoneExists(t *testing.T) {
	origin := t.TempDir()
	git := func(args ...string) { gitdiff.RunTestGit(t, origin, args...) }
	git("init", "-b", "main")
	git("commit", "--allow-empty", "-m", "initial")
	git("switch", "-c", "topic")
	writeRepoFile(t, origin, "changed.txt", "changed\n")
	git("add", ".")
	git("commit", "-m", "change")
	git("switch", "main")

	clone := func(args ...string) string {
		dir := t.TempDir()
		gitdiff.RunTestGit(t, dir, append(append([]string{"clone", "--branch", "topic"}, args...), origin, ".")...)
		return dir
	}
	withoutCommit := t.TempDir()
	gitdiff.RunTestGit(t, withoutCommit, "init", "-b", "topic")
	writeRepoFile(t, withoutCommit, "new.txt", "new\n")

	for name, tc := range map[string]struct {
		repo, base string
		wantFiles  []string
		wantBase   string
		wantErr    string
	}{
		"no default branch":              {repo: clone("--single-branch"), wantErr: "no base to compare with"},
		"no default branch, with a base": {repo: clone("--single-branch"), base: "HEAD~1", wantFiles: []string{"changed.txt"}, wantBase: "HEAD~1"},
		"default branch":                 {repo: clone(), wantFiles: []string{"changed.txt"}, wantBase: "origin/main"},
		"base only on origin":            {repo: clone(), base: "main", wantFiles: []string{"changed.txt"}, wantBase: "origin/main"},
		"base named with its remote":     {repo: clone(), base: "origin/main", wantFiles: []string{"changed.txt"}, wantBase: "origin/main"},
		"base that exists nowhere":       {repo: clone(), base: "nosuch", wantErr: "this clone has no nosuch or origin/nosuch\n"},
		"remote base that is missing":    {repo: clone(), base: "origin/nosuch", wantErr: "this clone has no origin/nosuch\nIf nosuch is a branch of origin"},
		"missing base and no commit":     {repo: withoutCommit, base: "nosuch", wantErr: "this clone has no nosuch"},
		"no commit":                      {repo: withoutCommit, wantFiles: []string{"new.txt"}},
	} {
		t.Run(name, func(t *testing.T) {
			files, base, err := gitdiff.NewGitChangeDetector().ChangedFiles(t.Context(), tc.repo, tc.base)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ChangedFiles() = %q, base %q, error %v; want an error with %q", files, base, err, tc.wantErr)
				}
				return
			}
			if err != nil || base != tc.wantBase || !reflect.DeepEqual(files, tc.wantFiles) {
				t.Errorf("ChangedFiles() = %q, base %q, error %v; want %q, base %q", files, base, err, tc.wantFiles, tc.wantBase)
			}
		})
	}
}

func TestChangedFilesReportsAFailureOfGit(t *testing.T) {
	for _, base := range []string{"", "main"} {
		_, _, err := gitdiff.NewGitChangeDetector().ChangedFiles(context.Background(), t.TempDir(), base)
		if err == nil || errors.Is(err, domain.ErrNoBase) {
			t.Errorf("ChangedFiles() with base %q outside a repository gives error %v, want the failure of git", base, err)
		}
	}
}

func TestLineEndingsLeavesOutFilesMarkedAsBinary(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) { gitdiff.RunTestGit(t, repo, args...) }
	git("init", "-b", "main")
	git("config", "core.autocrlf", "false")
	files := []string{"tracked.bin", "photo.img", "old.dat", "script.cmd", "bad.sh", "new.bin", "new.sh"}
	writeRepoFile(t, repo, ".gitattributes", "*.bin -text\n*.img binary\n*.dat -crlf\n*.cmd text eol=crlf\n")
	for _, name := range files[:5] {
		writeRepoFile(t, repo, name, "one\r\ntwo\r\n")
	}
	git("add", ".")
	for _, name := range files[5:] {
		writeRepoFile(t, repo, name, "one\r\ntwo\r\n")
	}

	diags, err := gitdiff.NewLineEndingsProvider().Run(context.Background(), files, domain.RepoContext{RepoRoot: repo})
	if err != nil {
		t.Fatal(err)
	}
	var reported []string
	for _, diag := range diags {
		reported = append(reported, diag.File)
	}
	sort.Strings(reported)
	if want := []string{"bad.sh", "new.sh"}; !reflect.DeepEqual(reported, want) {
		t.Errorf("Run() reports %q, want %q", reported, want)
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
