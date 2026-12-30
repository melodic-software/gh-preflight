package stdtools

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func runPSSAStub(t *testing.T, root, policy string) (string, []domain.Diagnostic) {
	t.Helper()
	const capture = "payload.json"
	provider := NewPowerShellAnalyzerProvider(policy)
	provider.Binary = writeStub(t, root, "cat > "+capture+"\necho '[]'")
	writeFixture(t, root, "script.ps1", "Get-Date\n")
	diags := runProvider(t, provider.Run, root, "script.ps1")
	return filepath.Join(root, capture), diags
}

func readPSSASettingsPath(t *testing.T, capture string) any {
	t.Helper()
	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	return payload["settingsPath"]
}

func TestPowerShellAnalyzerSettingsPath(t *testing.T) {
	policy := writeFixture(t, t.TempDir(), "shared.psd1", "@{}\n")
	for _, tc := range []struct {
		name, policy string
		local        bool
	}{
		{name: "fallback", policy: policy},
		{name: "repository wins", policy: policy, local: true},
		{name: "repository ignores missing fallback", policy: policy + ".missing", local: true},
		{name: "no settings"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			want := tc.policy
			if tc.local {
				want = writeFixture(t, root, "PSScriptAnalyzerSettings.psd1", "@{}\n")
			}
			capture, diags := runPSSAStub(t, root, tc.policy)
			if len(diags) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", diags)
			}
			if got := readPSSASettingsPath(t, capture); got != want {
				t.Fatalf("settingsPath = %q, want %q", got, want)
			}
		})
	}
}

func TestPowerShellAnalyzerInvalidPolicy(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ name, policy, cause string }{
		{"missing", filepath.Join(dir, "missing.psd1"), "no such file"},
		{"directory", dir, "is a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capture, diags := runPSSAStub(t, t.TempDir(), tc.policy)
			if _, err := os.Stat(capture); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("expected no pwsh invocation, stat error = %v", err)
			}
			if len(diags) != 1 || diags[0].CheckID != PowerShellAnalyzerCheckID || diags[0].Severity != domain.SeverityError {
				t.Fatalf("expected one PowerShell analyzer error, got %+v", diags)
			}
			if got := diags[0].Message; !strings.Contains(got, tc.policy) || !strings.Contains(got, tc.cause) {
				t.Errorf("message %q does not name the path %q and the cause %q", got, tc.policy, tc.cause)
			}
		})
	}
}
