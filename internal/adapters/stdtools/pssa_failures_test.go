package stdtools

import (
	"context"
	"errors"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestPowerShellAnalyzerThatCannotRunIsUnavailable(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "script.ps1", "Get-Date\n")

	for name, tc := range map[string]struct {
		binary string
		want   string
	}{
		"no pwsh":   {"no-such-pwsh", "pwsh not found on PATH"},
		"no module": {writeStub(t, t.TempDir(), "cat > /dev/null; exit 3"), "PSScriptAnalyzer module is not installed"},
	} {
		t.Run(name, func(t *testing.T) {
			provider := &PowerShellAnalyzerProvider{Binary: tc.binary}
			_, err := provider.Run(context.Background(), []string{"script.ps1"}, domain.RepoContext{RepoRoot: root})
			var unavailable *domain.CapabilityUnavailableError
			if !errors.As(err, &unavailable) || unavailable.Reason != domain.CapabilityReasonUnavailable+": "+tc.want {
				t.Fatalf("err = %v, want unavailable: %s", err, tc.want)
			}
		})
	}
}

func TestPowerShellAnalyzerThatFailsIsAFinding(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "script.ps1", "Get-Date\n")

	for name, tc := range map[string]struct {
		script string
		want   string
	}{
		"exit code":    {"cat > /dev/null; echo boom >&2; exit 1", "PSScriptAnalyzer execution failed (exit 1): boom"},
		"invalid JSON": {"cat > /dev/null; echo '{'", "PSScriptAnalyzer returned invalid JSON: unexpected end of JSON input"},
	} {
		t.Run(name, func(t *testing.T) {
			provider := &PowerShellAnalyzerProvider{Binary: writeStub(t, t.TempDir(), tc.script)}
			diags := runProvider(t, provider.Run, root, "script.ps1")
			if len(diags) != 1 || diags[0].Message != tc.want || diags[0].Severity != domain.SeverityError {
				t.Fatalf("got %+v, want one error %q", diags, tc.want)
			}
		})
	}
}
