package gitdiff

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return string(out)
}

func TestInspectLocalWorktreesDiscoversExternalWorktreeRootsAndFreshness(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}

	root := t.TempDir()
	originDir := filepath.Join(root, "origin.git")
	mainDir := filepath.Join(root, "main-checkout")
	externalRoot := filepath.Join(root, "external-worktrees")
	wtDirty := filepath.Join(externalRoot, "feat-dirty")
	wtAhead := filepath.Join(externalRoot, "feat-ahead")

	if err := os.MkdirAll(originDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(externalRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	runTestGit(t, originDir, "init", "--bare", "--initial-branch=main")
	runTestGit(t, root, "clone", originDir, mainDir)
	if err := os.WriteFile(filepath.Join(mainDir, "README.md"), []byte("# demo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, mainDir, "add", "README.md")
	runTestGit(t, mainDir, "commit", "-m", "chore: init")
	runTestGit(t, mainDir, "push", "-u", "origin", "main")
	runTestGit(t, mainDir, "remote", "set-head", "origin", "main")

	// Create two linked worktrees in a separate sibling directory (external worktree root).
	runTestGit(t, mainDir, "worktree", "add", "--no-track", wtDirty, "-b", "feat/dirty", "origin/main")
	if err := os.WriteFile(filepath.Join(wtDirty, "uncommitted.txt"), []byte("wip\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runTestGit(t, mainDir, "worktree", "add", "--no-track", wtAhead, "-b", "feat/ahead", "origin/main")
	if err := os.WriteFile(filepath.Join(wtAhead, "feature.txt"), []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, wtAhead, "add", "feature.txt")
	runTestGit(t, wtAhead, "commit", "-m", "feat: ahead commit")

	detector := NewGitChangeDetector()
	entries, freshness, err := detector.InspectLocalWorktrees(context.Background(), mainDir)
	if err != nil {
		t.Fatalf("InspectLocalWorktrees error: %v", err)
	}

	assertWorktreeEntries(t, entries)

	assertFreshMain(t, freshness)

	// Inspecting from the ahead linked worktree reports Ahead=1 vs origin/main.
	_, wtFreshness, err := detector.InspectLocalWorktrees(context.Background(), wtAhead)
	if err != nil {
		t.Fatalf("InspectLocalWorktrees(wtAhead) error: %v", err)
	}
	if wtFreshness == nil || wtFreshness.Ahead != 1 || wtFreshness.Behind != 0 {
		t.Errorf("expected wtAhead Ahead=1 Behind=0, got %+v", wtFreshness)
	}
}

func assertWorktreeEntries(t *testing.T, entries []domain.WorkspaceEntry) {
	t.Helper()
	if len(entries) != 3 {
		t.Fatalf("expected 3 worktree entries (main + 2 external linked), got %d: %+v", len(entries), entries)
	}

	var foundCurrent, foundDirty, foundAhead bool
	for _, e := range entries {
		if e.Host != "local" {
			t.Errorf("expected host=local, got %q", e.Host)
		}
		switch e.Branch {
		case "main":
			if !e.CurrentTarget {
				t.Errorf("expected main checkout to be CurrentTarget=true")
			}
			if e.IsWorktree {
				t.Errorf("expected main checkout IsWorktree=false")
			}
			foundCurrent = true
		case "feat/dirty":
			assertLinkedWorktree(t, e, 1, "dirty")
			foundDirty = true
		case "feat/ahead":
			assertLinkedWorktree(t, e, 0, "ahead")
			foundAhead = true
		}
	}
	if !foundCurrent || !foundDirty || !foundAhead {
		t.Fatalf("missing expected branches: current=%t dirty=%t ahead=%t entries=%+v", foundCurrent, foundDirty, foundAhead, entries)
	}
}

func assertFreshMain(t *testing.T, freshness *domain.FreshnessStatus) {
	t.Helper()
	if freshness == nil {
		t.Fatal("expected non-nil FreshnessStatus")
	}
	if freshness.DefaultBranch != "main" {
		t.Errorf("expected DefaultBranch=main, got %q", freshness.DefaultBranch)
	}
	if freshness.LocalHeadOID == "" || freshness.OriginHeadOID == "" {
		t.Errorf("expected populated OIDs, got %+v", freshness)
	}
	if freshness.LocalHeadOID != freshness.OriginHeadOID || freshness.Ahead != 0 || freshness.Behind != 0 {
		t.Errorf("expected fresh main checkout, got %+v", freshness)
	}
}

func assertLinkedWorktree(t *testing.T, e domain.WorkspaceEntry, dirty int, label string) {
	t.Helper()
	if !e.IsWorktree || e.DirtyCount != dirty || e.CurrentTarget {
		t.Errorf("unexpected %s worktree entry: %+v", label, e)
	}
}
