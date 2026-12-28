package stdtools

import (
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestActionlintPolicyFallback(t *testing.T) {
	got := verifyPolicyFallback(t, policyFallbackCase{
		file:       ".github/workflows/w%d.yml",
		candidates: []string{".github/actionlint.yaml", ".github/actionlint.yml"},
		flag:       []string{"-config-file", "/policies/actionlint.yaml"},
		run: func(bin string) providerRun {
			p := NewActionlintProvider("/policies/actionlint.yaml")
			p.Binary = bin
			return p.Run
		},
	})
	if got != 3 {
		t.Fatalf("checked %d cases, want 3", got)
	}
}

func TestActionlintPolicyAgainstInstalledActionlint(t *testing.T) {
	if _, ok := lookupBinary("actionlint"); !ok {
		t.Skip("actionlint is not on PATH")
	}
	tmp := t.TempDir()
	workflow := ".github/workflows/ci.yml"
	writeFixture(t, tmp, workflow, "on: push\njobs:\n  a:\n    runs-on: acme-runner\n    steps:\n      - run: echo ok\n")
	policy := writeFixture(t, tmp, "policy/actionlint.yaml", "self-hosted-runner:\n  labels:\n    - acme-runner\n")

	run := func(policyPath string) []domain.Diagnostic {
		return runProvider(t, NewActionlintProvider(policyPath).Run, tmp, workflow)
	}
	if diags := run(""); len(diags) == 0 {
		t.Fatal("expected an unknown runner label without the policy")
	}
	if diags := run(policy); len(diags) != 0 {
		t.Fatalf("expected the policy to allow the label, got %+v", diags)
	}
	if diags := run(policy + ".missing"); len(diags) == 0 {
		t.Fatal("expected an error for a missing policy file")
	}
}
