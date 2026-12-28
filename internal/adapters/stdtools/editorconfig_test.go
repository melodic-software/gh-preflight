package stdtools

import (
	"context"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestEditorConfigPolicyFallback(t *testing.T) {
	tmp := t.TempDir()
	policy := writeFixture(t, tmp, "policy/checker.json", "{}\n")
	got := verifyPolicyFallback(t, policyFallbackCase{
		file:       "f%d.txt",
		candidates: []string{".editorconfig-checker.json", ".ecrc"},
		flag:       []string{"-config", policy},
		run: func(bin string) providerRun {
			p := NewEditorConfigProvider(policy)
			p.Binary = bin
			return p.Run
		},
	})
	if got != 3 {
		t.Fatalf("checked %d cases, want 3", got)
	}
}

func TestEditorConfigProbeAcceptsPolicy(t *testing.T) {
	tmp := t.TempDir()
	provider := NewEditorConfigProvider("/policies/checker.json")
	provider.Binary = writeStub(t, tmp, "exit 0")
	probe := func() domain.CapabilityProbe {
		return provider.Probe(context.Background(), domain.RepoContext{RepoRoot: tmp})
	}

	if got := probe(); got.Available || !strings.HasPrefix(got.Reason, "not-applicable") {
		t.Fatalf("expected not-applicable without .editorconfig, got %+v", got)
	}
	writeFixture(t, tmp, ".editorconfig", "root = true\n")
	if got := probe(); !got.Available {
		t.Fatalf("expected available with a policy, got %+v", got)
	}
}

func TestEditorConfigMissingPolicyFails(t *testing.T) {
	tmp := t.TempDir()
	writeFixture(t, tmp, "a.txt", "a\n")
	provider := NewEditorConfigProvider(tmp + "/absent.json")
	provider.Binary = writeStub(t, tmp, "exit 0")
	diags := runProvider(t, provider.Run, tmp, "a.txt")
	if len(diags) != 1 || diags[0].Severity != domain.SeverityError {
		t.Fatalf("expected one error for a missing policy, got %+v", diags)
	}
}

func TestEditorConfigPolicyAgainstInstalledChecker(t *testing.T) {
	if _, ok := lookupBinary(editorconfigPrimaryBin, editorconfigAliasBin); !ok {
		t.Skip("editorconfig-checker is not on PATH")
	}
	tmp := t.TempDir()
	writeFixture(t, tmp, ".editorconfig", "root = true\n\n[*]\nindent_style = space\nindent_size = 4\n")
	writeFixture(t, tmp, "a.txt", "a\n   b\n")
	policy := writeFixture(t, tmp, "policy/checker.json", `{"Disable":{"IndentSize":true}}`)

	run := func(policyPath string) []domain.Diagnostic {
		return runProvider(t, NewEditorConfigProvider(policyPath).Run, tmp, "a.txt")
	}
	if diags := run(""); len(diags) == 0 {
		t.Fatal("expected an indent size violation without the policy")
	}
	if diags := run(policy); len(diags) != 0 {
		t.Fatalf("expected the policy to disable the indent size rule, got %+v", diags)
	}
}
