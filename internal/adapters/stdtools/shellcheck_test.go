package stdtools_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestShellCheckFollowsSourcedFiles(t *testing.T) {
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Skip("shellcheck is not on PATH")
	}
	repo := t.TempDir()
	scripts := filepath.Join(repo, "scripts")
	if err := os.MkdirAll(scripts, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"lib.sh": "#!/usr/bin/env bash\ngreeting=hello\nexport greeting\n",
		"followed.sh": "#!/usr/bin/env bash\ndir=$(dirname \"$0\")\n" +
			"# shellcheck source=lib.sh\nsource \"$dir/lib.sh\"\necho \"$greeting\"\n",
		"missing.sh": "#!/usr/bin/env bash\ndir=$(dirname \"$0\")\n" +
			"# shellcheck source=absent.sh\nsource \"$dir/absent.sh\"\n",
	} {
		if err := os.WriteFile(filepath.Join(scripts, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(file string) []domain.Diagnostic {
		t.Helper()
		diags, err := stdtools.NewShellCheckProvider().Run(
			context.Background(), []string{file}, domain.RepoContext{RepoRoot: repo})
		if err != nil {
			t.Fatal(err)
		}
		return diags
	}

	if diags := run("scripts/followed.sh"); len(diags) != 0 {
		t.Errorf("a sourced file that exists must be followed, got %+v", diags)
	}
	if diags := run("scripts/missing.sh"); len(diags) != 1 || diags[0].Rule != "SC1091" {
		t.Errorf("a sourced file that is missing must still be reported as SC1091, got %+v", diags)
	}
}
