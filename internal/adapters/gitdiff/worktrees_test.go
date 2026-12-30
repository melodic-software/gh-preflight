package gitdiff

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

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

	RunTestGit(t, originDir, "init", "--bare", "--initial-branch=main")
	RunTestGit(t, root, "clone", originDir, mainDir)
	if err := os.WriteFile(filepath.Join(mainDir, "README.md"), []byte("# demo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	RunTestGit(t, mainDir, "add", "README.md")
	RunTestGit(t, mainDir, "commit", "-m", "chore: init")
	RunTestGit(t, mainDir, "push", "-u", "origin", "main")
	RunTestGit(t, mainDir, "remote", "set-head", "origin", "main")

	RunTestGit(t, mainDir, "worktree", "add", "--no-track", wtDirty, "-b", "feat/dirty", "origin/main")
	if err := os.WriteFile(filepath.Join(wtDirty, "uncommitted.txt"), []byte("wip\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	RunTestGit(t, mainDir, "worktree", "add", "--no-track", wtAhead, "-b", "feat/ahead", "origin/main")
	if err := os.WriteFile(filepath.Join(wtAhead, "feature.txt"), []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	RunTestGit(t, wtAhead, "add", "feature.txt")
	RunTestGit(t, wtAhead, "commit", "-m", "feat: ahead commit")

	detector := NewGitChangeDetector()
	entries, freshness, err := detector.InspectLocalWorktrees(context.Background(), mainDir)
	if err != nil {
		t.Fatalf("InspectLocalWorktrees error: %v", err)
	}

	assertWorktreeEntries(t, entries)

	assertFreshMain(t, freshness)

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

func TestApplyPorcelainV2Status(t *testing.T) {
	const oid = "# branch.oid 1234567890123456789012345678901234567890\n"
	const changedFile = "1 .M N... 100644 100644 100644 1234567 1234567 a.go\n"

	for name, tc := range map[string]struct {
		out  string
		want domain.WorkspaceEntry
	}{
		"branch ahead of and behind its upstream, one changed file": {
			oid + "# branch.head feat/a\n# branch.upstream origin/feat/a\n# branch.ab +2 -3\n" + changedFile,
			domain.WorkspaceEntry{Branch: "feat/a", Upstream: "origin/feat/a", Ahead: 2, Behind: 3, DirtyCount: 1},
		},
		"changed and untracked files": {
			"# branch.head main\r\n" + changedFile + "? new.go\r\n",
			domain.WorkspaceEntry{Branch: "main", DirtyCount: 2},
		},
		"detached": {
			oid + "# branch.head (detached)\n",
			domain.WorkspaceEntry{Branch: "(detached)", IsDetached: true},
		},
		"no output": {},
	} {
		t.Run(name, func(t *testing.T) {
			var got domain.WorkspaceEntry
			applyPorcelainV2Status(&got, tc.out)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
