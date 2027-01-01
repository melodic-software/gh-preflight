package stdtools_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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

func TestActionsLockJudgesTheLockfileOnlyWithALogin(t *testing.T) {
	for name, tc := range map[string]struct {
		script         string
		wantUnverified string
		wantFinding    string
	}{
		"no login": {
			script:         "echo 'authentication token not found for host github.com' >&2\nexit 2\n",
			wantUnverified: "capability-unavailable: authentication token not found for host github.com; the lock file was not judged",
		},
		"no login and a damaged lock": {
			script:      "echo '.github/workflows/actions.lock: line 1: unmarshal errors:' >&2\nexit 2\n",
			wantFinding: "gh actions-lock failed (exit 2): .github/workflows/actions.lock: line 1: unmarshal errors:",
		},
		"login and a stale lock": {
			script:      "echo '{\"valid\":false,\"findings\":[{\"detail\":\"stale\"}]}'\nexit 1\n",
			wantFinding: "stale",
		},
		"a report despite the message": {
			script:      "echo 'authentication token not found for host github.com' >&2\necho '{\"valid\":false,\"findings\":[{\"detail\":\"stale\"}]}'\nexit 1\n",
			wantFinding: "stale",
		},
		"login and a current lock": {
			script: "echo '{\"valid\":true,\"findings\":[]}'\n",
		},
		"refused token": {
			script:      "echo 'GitHub rejected the token in GH_TOKEN (401)' >&2\nexit 2\n",
			wantFinding: "gh actions-lock failed (exit 2): GitHub rejected the token in GH_TOKEN (401)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			diags, err := fakeGh(t, tc.script).Run(t.Context(), []string{".github/workflows/actions.lock"}, domain.RepoContext{RepoRoot: t.TempDir()})

			var unavailable *domain.CapabilityUnavailableError
			if errors.As(err, &unavailable) != (tc.wantUnverified != "") || (unavailable != nil && unavailable.Reason != tc.wantUnverified) {
				t.Errorf("Run() error = %v; want %q", err, tc.wantUnverified)
			}
			var finding string
			if len(diags) > 0 {
				finding = diags[0].Message
			}
			if finding != tc.wantFinding || domain.HasBlockingDiagnostics(diags) != (tc.wantFinding != "") {
				t.Errorf("Run() = %+v; want blocking finding %q", diags, tc.wantFinding)
			}
		})
	}
}

func TestParseActionsLockOutputFillsWhatIsMissing(t *testing.T) {
	const refresh = "Run `gh actions-lock --no-narrow --no-interactive` to refresh `.github/workflows/actions.lock`."
	const lockfile = ".github/workflows/actions.lock"

	for name, tc := range map[string]struct {
		stdout   string
		exitCode int
		want     []domain.Diagnostic
	}{
		"valid report": {stdout: `{"valid":true}`},
		"no output":    {},
		"finding without text": {
			`{"findings":[{"file":"ci.yml","line":3,"kind":"stale","severity":"warn","dependency":"actions/checkout"}]}`, 1,
			[]domain.Diagnostic{{Rule: "stale", Severity: domain.SeverityWarning, File: "ci.yml", Line: 3, Message: "actions.lock verification finding", Remediation: refresh}},
		},
		"category before rule, detail before message": {
			`{"findings":[{"workflow":"ci.yml","category":"a","rule":"b","detail":" d ","message":"m","remediation":" fix "}]}`, 1,
			[]domain.Diagnostic{{Rule: "a", Severity: domain.SeverityError, File: "ci.yml", Message: "d", Remediation: "fix"}},
		},
		"invalid lockfile without a finding": {
			`{"valid":false}`, 1,
			[]domain.Diagnostic{{Severity: domain.SeverityError, File: lockfile, Message: "gh actions-lock reported invalid lockfile: broken", Remediation: refresh}},
		},
		"output that is no JSON": {
			"{", 2,
			[]domain.Diagnostic{{Severity: domain.SeverityError, File: lockfile, Message: "gh actions-lock failed (exit 2): broken", Remediation: refresh}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			for i := range tc.want {
				tc.want[i].CheckID = "actions-lock"
			}
			if got := stdtools.ParseActionsLockOutput(tc.stdout, "broken\n", tc.exitCode); !slices.Equal(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
