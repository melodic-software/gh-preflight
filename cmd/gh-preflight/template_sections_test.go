package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestThePolicyAndNotTheTemplateDecidesWhichSectionsAreRequired(t *testing.T) {
	const (
		policy = `{"body":{
			"requiredSections":["Summary","Verification"],
			"optionalSections":["Risk","Scope","Alternatives considered"]}}`
		template = `## Summary

**What changed:** <!-- In a few sentences. -->

## Verification

**Unverified:** <!-- Anything else that nobody checked, and why. -->

## Risk

<!-- No known risk: replace the three lines with "None known". -->

## Scope

**In scope:**

## Alternatives considered

<!-- Rejected options that a reviewer would ask about, with the reason. -->
`
		summary      = "Closes #1\n\n## Summary\n\nA sentence was wrong.\n"
		verification = "\n## Verification\n\nRead it again.\n"
	)
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".github", "PULL_REQUEST_TEMPLATE.md"), []byte(template), 0o600); err != nil {
		t.Fatal(err)
	}
	withPolicy := map[string]string{"XDG_CONFIG_HOME": configWithPolicy(t, policy)}
	withoutPolicy := map[string]string{"XDG_CONFIG_HOME": t.TempDir()}

	for name, tc := range map[string]struct {
		env     map[string]string
		body    string
		missing []string
	}{
		"policy, without the optional sections":    {withPolicy, summary + verification, nil},
		"policy, without Verification":             {withPolicy, summary, []string{"Verification"}},
		"no policy, without the template sections": {withoutPolicy, summary + verification, []string{"Risk", "Scope", "Alternatives considered"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := runRoot(t, repo, tc.env, "pr", "--title", "docs: correct a sentence", "--body", tc.body, "--json")
			assertMissingSections(t, got, tc.missing)
		})
	}
}

func assertMissingSections(t *testing.T, got rootRun, missing []string) {
	t.Helper()
	wantCode := domain.ExitOK
	if len(missing) > 0 {
		wantCode = domain.ExitFindings
	}
	if got.code != wantCode || strings.Count(got.stdout, `"section-missing"`) != len(missing) {
		t.Fatalf("got %+v, want exit code %d and missing sections %q", got, wantCode, missing)
	}
	for _, section := range missing {
		if !strings.Contains(got.stdout, "## "+section) {
			t.Errorf("got %s, want a finding that names %q", got.stdout, section)
		}
	}
}
