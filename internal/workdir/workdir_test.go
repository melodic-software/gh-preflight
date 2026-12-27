package workdir_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/workdir"
)

func TestValidateDirResolvesRelativeAndRejectsInvalid(t *testing.T) {
	base := t.TempDir()
	sub := filepath.Join(base, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(base, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := workdir.ValidateDir(base, "nested")
	if err != nil {
		t.Fatalf("ValidateDir(nested) error: %v", err)
	}
	if got != sub {
		t.Fatalf("got %q, want %q", got, sub)
	}

	if _, err := workdir.ValidateDir(base, "missing"); err == nil {
		t.Fatalf("expected error for missing directory")
	}
	if _, err := workdir.ValidateDir(base, "file.txt"); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("expected not-a-directory error, got %v", err)
	}
}

func TestResolveFlagHandlesPrecedenceAndConflicts(t *testing.T) {
	base := t.TempDir()
	sub := filepath.Join(base, "wt")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	if got, err := workdir.ResolveFlag(base, "", "", "--repo"); err != nil || got != base {
		t.Fatalf("default ResolveFlag = (%q, %v), want (%q, nil)", got, err, base)
	}
	if got, err := workdir.ResolveFlag(base, "wt", "", "--repo"); err != nil || got != sub {
		t.Fatalf("-C ResolveFlag = (%q, %v), want (%q, nil)", got, err, sub)
	}
	if got, err := workdir.ResolveFlag(base, "", "wt", "--repo"); err != nil || got != sub {
		t.Fatalf("--repo ResolveFlag = (%q, %v), want (%q, nil)", got, err, sub)
	}
	if _, err := workdir.ResolveFlag(base, "wt", "wt", "--repo"); err == nil {
		t.Fatalf("expected conflict error when both -C and --repo are set")
	}
}

func TestIsRepoTrusted(t *testing.T) {
	repo := t.TempDir()
	other := t.TempDir()

	if workdir.IsRepoTrusted(repo, false, nil) {
		t.Fatalf("expected untrusted when neither flag nor trustedRepos match")
	}
	if !workdir.IsRepoTrusted(repo, true, nil) {
		t.Fatalf("expected trusted when trustRepoProviders=true")
	}
	if !workdir.IsRepoTrusted(repo, false, []string{other, repo}) {
		t.Fatalf("expected trusted when repo is in trustedRepos")
	}
	if workdir.IsRepoTrusted(repo, false, []string{other}) {
		t.Fatalf("expected untrusted when only other repo is in trustedRepos")
	}
}
