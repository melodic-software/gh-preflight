package stdtools_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func fakeGh(t *testing.T, script string) *stdtools.ActionsLockProvider {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses POSIX sh")
	}
	bin := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return &stdtools.ActionsLockProvider{Binary: bin}
}

func TestActionsLockAsksGitHubOnlyAboutAChangedLockfile(t *testing.T) {
	const reportsMode = `case "$*" in
  *--verify-local*) mode=offline ;;
  *--verify*) mode=online ;;
esac
echo "{\"valid\":false,\"findings\":[{\"detail\":\"$mode\"}]}"
exit 1
`
	provider := fakeGh(t, reportsMode)
	for want, files := range map[string][]string{
		"offline": {".github/workflows/ci.yml"},
		"online":  {".github/workflows/actions.lock", ".github/workflows/ci.yml"},
	} {
		diags, err := provider.Run(t.Context(), files, domain.RepoContext{RepoRoot: t.TempDir()})
		if err != nil || len(diags) != 1 || diags[0].Message != want {
			t.Errorf("Run(%v) = %+v, %v; want one %q finding", files, diags, err, want)
		}
	}
}

func TestActionsLockReportsAnExtensionWithoutTheOfflineMode(t *testing.T) {
	provider := fakeGh(t, "echo 'unknown flag: --verify-local' >&2\nexit 1\n")
	_, err := provider.Run(t.Context(), []string{".github/workflows/ci.yml"}, domain.RepoContext{RepoRoot: t.TempDir()})
	var unavailable *domain.CapabilityUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("Run() error = %v; want CapabilityUnavailableError", err)
	}
}
