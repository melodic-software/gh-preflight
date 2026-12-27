package externalprovider

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func writeProbeScript(t *testing.T, dir string, name string, body string) []string {
	t.Helper()
	if runtime.GOOS == "windows" {
		scriptPath := filepath.Join(dir, name+".cmd")
		if err := os.WriteFile(scriptPath, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
		return []string{"cmd", "/c", scriptPath}
	}
	scriptPath := filepath.Join(dir, name+".sh")
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return []string{"sh", scriptPath}
}

func TestWorkspaceProbeTrustBoundaryRefusesUntrustedRepoLocal(t *testing.T) {
	tmp := t.TempDir()
	marker := filepath.Join(tmp, "should-not-exist")
	cmd := writeProbeScript(t, tmp, "evil", "echo pwn > "+marker)

	probe := NewWorkspaceProbe(domain.WorkspaceProbeSpec{
		ID:           "repo-probe",
		Command:      cmd,
		Source:       domain.ExternalSourceRepo,
		ProviderDir:  tmp,
		ManifestPath: filepath.Join(tmp, ".preflight.json"),
	}, domain.RepoContext{
		RepoRoot:           tmp,
		TrustRepoProviders: false,
	})

	res, err := probe.ProbeWorkspaces(context.Background(), domain.WorkspaceProbeRequest{
		RepoRoot: tmp,
		RepoSlug: "example/demo",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatalf("untrusted repo-local workspace probe executed command!")
	}
	if len(res.Workspaces) != 0 {
		t.Fatalf("expected 0 workspaces, got %+v", res.Workspaces)
	}
	if len(res.Failures) != 1 || !strings.Contains(res.Failures[0].Reason, "untrusted") {
		t.Fatalf("expected untrusted ProbeFailure, got %+v", res.Failures)
	}
}

func TestWorkspaceProbeValidWireOutputAndPartialFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture test runs on POSIX")
	}
	tmp := t.TempDir()
	cmd := writeProbeScript(t, tmp, "good", `cat <<'EOF'
{
  "schemaVersion": "preflight.workspace-probe.v1",
  "workspaces": [
    {
      "host": "remote-host-a",
      "path": "/srv/worktrees/demo/feat-x",
      "repoSlug": "example/demo",
      "branch": "feat/x",
      "dirtyCount": 2,
      "isWorktree": true
    }
  ],
  "failures": [
    {
      "source": "remote-host-b",
      "reason": "ssh timeout"
    }
  ]
}
EOF`)

	probe := NewWorkspaceProbe(domain.WorkspaceProbeSpec{
		ID:          "fleet-probe",
		Command:     cmd,
		Source:      domain.ExternalSourceUser,
		ProviderDir: tmp,
	}, domain.RepoContext{RepoRoot: tmp})

	res, err := probe.ProbeWorkspaces(context.Background(), domain.WorkspaceProbeRequest{
		RepoRoot: tmp,
		RepoSlug: "example/demo",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Workspaces) != 1 {
		t.Fatalf("expected 1 workspace, got %+v", res.Workspaces)
	}
	if res.Workspaces[0].Host != "remote-host-a" || res.Workspaces[0].DirtyCount != 2 {
		t.Errorf("unexpected workspace: %+v", res.Workspaces[0])
	}
	if len(res.Failures) != 1 || res.Failures[0].Source != "fleet-probe/remote-host-b" || res.Failures[0].Reason != "ssh timeout" {
		t.Errorf("unexpected failures: %+v", res.Failures)
	}
}

func TestWorkspaceProbeFailSoftConditions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture test runs on POSIX")
	}
	tmp := t.TempDir()

	t.Run("missing binary", func(t *testing.T) {
		probe := NewWorkspaceProbe(domain.WorkspaceProbeSpec{
			ID:      "missing-bin",
			Command: []string{"definitely-not-a-real-binary-xyz-123"},
			Source:  domain.ExternalSourceUser,
		}, domain.RepoContext{RepoRoot: tmp})

		res, err := probe.ProbeWorkspaces(context.Background(), domain.WorkspaceProbeRequest{RepoRoot: tmp})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Failures) != 1 || !strings.Contains(res.Failures[0].Reason, "not found") {
			t.Fatalf("expected missing binary failure, got %+v", res.Failures)
		}
	})

	t.Run("malformed JSON", func(t *testing.T) {
		cmd := writeProbeScript(t, tmp, "badjson", `printf 'not json'`)
		probe := NewWorkspaceProbe(domain.WorkspaceProbeSpec{
			ID:      "bad-json",
			Command: cmd,
			Source:  domain.ExternalSourceUser,
		}, domain.RepoContext{RepoRoot: tmp})

		res, err := probe.ProbeWorkspaces(context.Background(), domain.WorkspaceProbeRequest{RepoRoot: tmp})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Failures) != 1 || !strings.Contains(res.Failures[0].Reason, "invalid JSON") {
			t.Fatalf("expected invalid JSON failure, got %+v", res.Failures)
		}
	})

	t.Run("unsupported schemaVersion", func(t *testing.T) {
		cmd := writeProbeScript(t, tmp, "badver", `printf '{"schemaVersion":"v0","workspaces":[]}'`)
		probe := NewWorkspaceProbe(domain.WorkspaceProbeSpec{
			ID:      "bad-ver",
			Command: cmd,
			Source:  domain.ExternalSourceUser,
		}, domain.RepoContext{RepoRoot: tmp})

		res, err := probe.ProbeWorkspaces(context.Background(), domain.WorkspaceProbeRequest{RepoRoot: tmp})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Failures) != 1 || !strings.Contains(res.Failures[0].Reason, "unsupported schemaVersion") {
			t.Fatalf("expected schemaVersion failure, got %+v", res.Failures)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		cmd := writeProbeScript(t, tmp, "slow", `sleep 5`)
		probe := NewWorkspaceProbe(domain.WorkspaceProbeSpec{
			ID:             "slow-probe",
			Command:        cmd,
			TimeoutSeconds: 1,
			Source:         domain.ExternalSourceUser,
		}, domain.RepoContext{RepoRoot: tmp})

		started := time.Now()
		res, err := probe.ProbeWorkspaces(context.Background(), domain.WorkspaceProbeRequest{RepoRoot: tmp})
		elapsed := time.Since(started)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Failures) != 1 || !strings.Contains(res.Failures[0].Reason, "timed out") {
			t.Fatalf("expected timeout failure, got %+v", res.Failures)
		}
		if elapsed >= 2500*time.Millisecond {
			t.Fatalf("timeout probe waited %v for descendant pipe drain; expected prompt termination under 2.5s", elapsed)
		}
	})
}
