package domain_test

import (
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestNormalizeRepoSlug(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantHost  string
		wantSlug  string
		wantValid bool
	}{
		{name: "simple owner/repo", raw: "acme/widget", wantHost: "", wantSlug: "acme/widget", wantValid: true},
		{name: "host qualified", raw: "github.com/acme/widget", wantHost: "github.com", wantSlug: "acme/widget", wantValid: true},
		{name: "https with .git", raw: "https://github.com/acme/widget.git", wantHost: "github.com", wantSlug: "acme/widget", wantValid: true},
		{name: "https without .git", raw: "https://github.com/acme/widget/", wantHost: "github.com", wantSlug: "acme/widget", wantValid: true},
		{name: "scp ssh", raw: "git@github.com:acme/widget.git", wantHost: "github.com", wantSlug: "acme/widget", wantValid: true},
		{name: "ssh url with port", raw: "ssh://git@ghe.example.com:22/acme/widget.git", wantHost: "ghe.example.com", wantSlug: "acme/widget", wantValid: true},
		{name: "empty", raw: "", wantValid: false},
		{name: "single segment", raw: "widget", wantValid: false},
		{name: "too many segments", raw: "a/b/c/d", wantValid: false},
		{name: "whitespace in repo", raw: "acme/bad repo", wantValid: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			host, slug, ok := domain.NormalizeRepoSlug(tc.raw)
			if ok != tc.wantValid || host != tc.wantHost || slug != tc.wantSlug {
				t.Fatalf("NormalizeRepoSlug(%q) = (%q, %q, %t), want (%q, %q, %t)",
					tc.raw, host, slug, ok, tc.wantHost, tc.wantSlug, tc.wantValid)
			}
		})
	}
}

func TestRepoSlugsMatch(t *testing.T) {
	if !domain.RepoSlugsMatch("acme/widget", "https://github.com/ACME/Widget.git") {
		t.Fatalf("expected case-insensitive match with URL")
	}
	if !domain.RepoSlugsMatch("git@github.com:acme/widget.git", "github.com/acme/widget") {
		t.Fatalf("expected SSH remote to match host-qualified slug")
	}
	if domain.RepoSlugsMatch("acme/widget", "acme/other") {
		t.Fatalf("expected different repos not to match")
	}
	if domain.RepoSlugsMatch("ghe.example.com/acme/widget", "github.com/acme/widget") {
		t.Fatalf("expected different hosts not to match")
	}
}

func TestAutomationPolicyHelpers(t *testing.T) {
	tr := true
	fl := false

	capEnabled := domain.CapabilityPolicy{
		Enabled:        &tr,
		AllowedEffects: []string{"read-only", "branch-push"},
	}
	if !capEnabled.IsEnabled() {
		t.Fatalf("expected capability enabled")
	}
	if capEnabled.RefusesEffect("BRANCH-PUSH") || !capEnabled.RefusesEffect("label") {
		t.Fatalf("unexpected RefusesEffect results")
	}
	if (domain.CapabilityPolicy{}).RefusesEffect("label") || !(domain.CapabilityPolicy{AllowedEffects: []string{}}).RefusesEffect("label") {
		t.Fatalf("expected a missing list to refuse nothing and an empty list to refuse everything")
	}

	capOmitted := domain.CapabilityPolicy{AllowedEffects: []string{"read-only"}}
	if capOmitted.IsEnabled() {
		t.Fatalf("expected capability with nil enabled to fail closed")
	}

	stageOff := domain.StagePolicy{Mode: "off"}
	if !stageOff.IsDisabled() || stageOff.IsEnabled() {
		t.Fatalf("expected mode=off stage to be disabled")
	}
	stageFalse := domain.StagePolicy{Enabled: &fl, Mode: "enforcing"}
	if !stageFalse.IsDisabled() || stageFalse.IsEnabled() {
		t.Fatalf("expected enabled=false stage to be disabled")
	}
	stageOn := domain.StagePolicy{Enabled: &tr, Mode: "advisory"}
	if stageOn.IsDisabled() || !stageOn.IsEnabled() {
		t.Fatalf("expected enabled=true stage to be enabled")
	}
}

func TestExtractWorkflowRunID(t *testing.T) {
	tests := []struct {
		name   string
		runURL string
		wantID string
		wantOK bool
	}{
		{name: "standard github run URL", runURL: "https://github.com/acme/widget/actions/runs/123456789", wantID: "123456789", wantOK: true},
		{name: "enterprise host with attempt suffix", runURL: "https://ghe.example/team/project/actions/runs/987654/attempts/2", wantID: "987654", wantOK: true},
		{name: "trailing slash and query", runURL: "https://github.com/acme/widget/actions/runs/42/?foo=bar", wantID: "42", wantOK: true},
		{name: "empty", runURL: "", wantOK: false},
		{name: "non-numeric run id", runURL: "https://github.com/acme/widget/actions/runs/latest", wantOK: false},
		{name: "unrelated issue URL", runURL: "https://github.com/acme/widget/issues/12", wantOK: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotID, ok := domain.ExtractWorkflowRunID(tc.runURL)
			if ok != tc.wantOK || gotID != tc.wantID {
				t.Fatalf("ExtractWorkflowRunID(%q) = (%q, %t), want (%q, %t)", tc.runURL, gotID, ok, tc.wantID, tc.wantOK)
			}
		})
	}
}
