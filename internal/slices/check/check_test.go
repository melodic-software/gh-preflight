package check_test

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/check"
)

type stubProvider struct {
	desc    domain.ProviderDescriptor
	matched []string
	probe   domain.CapabilityProbe
	diags   []domain.Diagnostic
	runErr  error
	delay   time.Duration
}

func (s stubProvider) Descriptor() domain.ProviderDescriptor { return s.desc }
func (s stubProvider) MatchFiles(files []string) []string {
	if s.matched != nil {
		return s.matched
	}
	return files
}
func (s stubProvider) Probe(_ context.Context, _ domain.RepoContext) domain.CapabilityProbe {
	return s.probe
}
func (s stubProvider) Run(_ context.Context, _ []string, _ domain.RepoContext) ([]domain.Diagnostic, error) {
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	return s.diags, s.runErr
}

type excludedStub struct{ stubProvider }

func (excludedStub) WithoutExcluded(_ []string, _ domain.RepoContext) []string { return nil }

type stubDescriber struct {
	cfg domain.PreflightConfig
}

func (s stubDescriber) Load(_ string) (domain.PreflightConfig, error) {
	return s.cfg, nil
}

type stubDetector struct {
	changed []string
	tracked []string
}

func (s stubDetector) ChangedFiles(_ context.Context, _ string, _ string) ([]string, string, error) {
	return s.changed, "origin/main", nil
}
func (s stubDetector) AllTrackedFiles(_ context.Context, _ string) ([]string, error) {
	return s.tracked, nil
}

func TestCheckParallelDispatchAndCapabilityDegradation(t *testing.T) {
	cfg := domain.PreflightConfig{
		RepoRoot: "/tmp/repo",
		Contract: domain.DefaultPullRequestContract(),
	}

	providers := []domain.CheckProvider{
		stubProvider{
			desc: domain.ProviderDescriptor{
				ID:       "fast-pass",
				Profiles: []domain.Profile{domain.ProfileFast, domain.ProfileFull},
			},
			probe: domain.CapabilityProbe{Available: true},
		},
		stubProvider{
			desc: domain.ProviderDescriptor{
				ID:       "fast-missing-tool",
				Profiles: []domain.Profile{domain.ProfileFast},
			},
			probe: domain.CapabilityProbe{
				Available: false,
				Reason:    domain.CapabilityReasonUnavailable + ": tool absent",
			},
		},
		stubProvider{
			desc: domain.ProviderDescriptor{
				ID:       "fast-runtime-missing",
				Profiles: []domain.Profile{domain.ProfileFast},
			},
			probe: domain.CapabilityProbe{Available: true},
			runErr: &domain.CapabilityUnavailableError{
				Reason: domain.CapabilityReasonUnavailable + ": runtime module absent",
			},
		},
		stubProvider{
			desc: domain.ProviderDescriptor{
				ID:       "fast-no-match",
				Profiles: []domain.Profile{domain.ProfileFast},
			},
			matched: []string{},
			probe:   domain.CapabilityProbe{Available: true},
		},
		stubProvider{
			desc: domain.ProviderDescriptor{
				ID:       "full-only-check",
				Profiles: []domain.Profile{domain.ProfileFull},
			},
			probe: domain.CapabilityProbe{Available: true},
			diags: []domain.Diagnostic{
				{CheckID: "full-only-check", Severity: domain.SeverityError, Message: "full fail"},
			},
		},
	}

	var stdout, stderr bytes.Buffer
	code := check.RunCLI(
		context.Background(),
		[]string{"--changed", "--profile", "fast", "--json"},
		check.CommandDeps{
			Describer:     stubDescriber{cfg: cfg},
			Detector:      stubDetector{changed: []string{"main.go"}},
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return providers },
			Renderer:      renderer.New(),
			Stdout:        &stdout,
			Stderr:        &stderr,
			WorkDir:       "/tmp/repo",
		},
	)

	if code != domain.ExitUnverified {
		t.Fatalf("expected ExitUnverified when a needed tool is missing, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	var summary domain.RunSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, stdout.String())
	}
	if summary.OK || len(summary.Results) != 4 {
		t.Fatalf("expected 4 fast results (full-only excluded) and no OK, got %+v", summary)
	}
	wantStatus := map[string]domain.CheckStatus{
		"fast-pass":            domain.StatusPassed,
		"fast-no-match":        domain.StatusSkipped,
		"fast-missing-tool":    domain.StatusUnverified,
		"fast-runtime-missing": domain.StatusUnverified,
	}
	for _, result := range summary.Results {
		if result.Status != wantStatus[result.CheckID] {
			t.Errorf("%s = %q, want %q", result.CheckID, result.Status, wantStatus[result.CheckID])
		}
	}

	stdout.Reset()
	code = check.RunCLI(
		context.Background(),
		[]string{"--changed", "--profile", "fast", "--only", "full-only-check", "--json"},
		check.CommandDeps{
			Describer:     stubDescriber{cfg: cfg},
			Detector:      stubDetector{changed: []string{"main.go"}},
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return providers },
			Renderer:      renderer.New(),
			Stdout:        &stdout,
			Stderr:        &stderr,
			WorkDir:       "/tmp/repo",
		},
	)
	if code != domain.ExitFindings {
		t.Fatalf("expected ExitFindings when --only full-only-check runs, got %d", code)
	}
}

func TestCheckPassesWhenNoChangedFileNeedsTheMissingTool(t *testing.T) {
	fast := []domain.Profile{domain.ProfileFast}
	providers := []domain.CheckProvider{
		stubProvider{
			desc:    domain.ProviderDescriptor{ID: "no-file-for-it", Profiles: fast},
			matched: []string{},
			probe:   domain.CapabilityProbe{Reason: domain.CapabilityReasonUnavailable + ": tool absent"},
		},
		stubProvider{
			desc:  domain.ProviderDescriptor{ID: "not-set-up", Profiles: fast},
			probe: domain.CapabilityProbe{Reason: "not-applicable: repository has no configuration"},
		},
		excludedStub{stubProvider{
			desc:  domain.ProviderDescriptor{ID: "excluded", Profiles: fast},
			probe: domain.CapabilityProbe{Reason: domain.CapabilityReasonUnavailable + ": tool absent"},
		}},
	}
	var stdout, stderr bytes.Buffer
	code := check.RunCLI(context.Background(), []string{"--changed"}, check.CommandDeps{
		Describer:     stubDescriber{cfg: domain.PreflightConfig{RepoRoot: "/tmp/repo"}},
		Detector:      stubDetector{changed: []string{"main.go"}},
		BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return providers },
		Renderer:      renderer.New(),
		Stdout:        &stdout,
		Stderr:        &stderr,
		WorkDir:       "/tmp/repo",
	})
	if code != domain.ExitOK {
		t.Fatalf("exit code = %d, want %d:\n%s%s", code, domain.ExitOK, stdout.String(), stderr.String())
	}
}

func runCheckOnMainGo(providers []domain.CheckProvider, args ...string) (int, string) {
	var stdout, stderr bytes.Buffer
	code := check.RunCLI(context.Background(), append([]string{"--changed"}, args...), check.CommandDeps{
		Describer:     stubDescriber{cfg: domain.PreflightConfig{RepoRoot: "/tmp/repo"}},
		Detector:      stubDetector{changed: []string{"main.go"}},
		BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return providers },
		Renderer:      renderer.New(),
		Stdout:        &stdout,
		Stderr:        &stderr,
		WorkDir:       "/tmp/repo",
	})
	return code, stdout.String()
}

func decodeSummary(t *testing.T, raw string) domain.RunSummary {
	t.Helper()
	var summary domain.RunSummary
	if err := json.Unmarshal([]byte(raw), &summary); err != nil {
		t.Fatal(err)
	}
	return summary
}

func TestCheckSeparatesUnverifiedChecksFromFindings(t *testing.T) {
	stub := func(id string) stubProvider {
		return stubProvider{
			desc:  domain.ProviderDescriptor{ID: id, Profiles: []domain.Profile{domain.ProfileFast}},
			probe: domain.CapabilityProbe{Available: true},
		}
	}
	const unverifiedLine = "  [unverified] slow (timed out after 1s, not checked)\n    fix: run again\n"
	slow, warns, fails := stub("slow"), stub("warns"), stub("fails")
	slow.runErr = &domain.UnverifiedError{Reason: "timed out after 1s, not checked", Remediation: "run again"}
	warns.diags = []domain.Diagnostic{{CheckID: "warns", Severity: domain.SeverityWarning, Message: "advice"}}
	fails.diags = []domain.Diagnostic{{CheckID: "fails", Severity: domain.SeverityError, Message: "defect"}}

	for _, tc := range []struct {
		name      string
		providers []domain.CheckProvider
		wantCode  int
		wantText  string
	}{
		{"no finding", []domain.CheckProvider{slow, stub("passes"), warns}, domain.ExitUnverified, "gh-preflight check: unverified ("},
		{"a finding wins", []domain.CheckProvider{slow, fails}, domain.ExitFindings, "gh-preflight check: failed ("},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, text := runCheckOnMainGo(tc.providers)
			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d", code, tc.wantCode)
			}
			if !strings.Contains(text, tc.wantText) || !strings.Contains(text, unverifiedLine) {
				t.Errorf("missing %q or %q in:\n%s", tc.wantText, unverifiedLine, text)
			}

			code, raw := runCheckOnMainGo(tc.providers, "--json")
			summary := decodeSummary(t, raw)
			unverified := domain.UnverifiedResults(summary.Results)
			if code != tc.wantCode || summary.OK || len(unverified) != 1 || unverified[0].CheckID != "slow" {
				t.Errorf("code=%d ok=%t unverified=%+v", code, summary.OK, unverified)
			}
			if slices.ContainsFunc(summary.Diagnostics, func(d domain.Diagnostic) bool { return d.CheckID == "slow" }) {
				t.Errorf("unverified check must not appear as a finding: %+v", summary.Diagnostics)
			}
		})
	}
}

func TestExecuteEmitsAdvisoryWarningWhenLatencyBudgetExceeded(t *testing.T) {
	cfg := domain.PreflightConfig{
		RepoRoot: "/tmp/repo",
		Contract: domain.DefaultPullRequestContract(),
	}
	slowProvider := stubProvider{
		desc: domain.ProviderDescriptor{
			ID:       "slow-check",
			Profiles: []domain.Profile{domain.ProfileFast},
		},
		matched: []string{"main.go"},
		probe:   domain.CapabilityProbe{Available: true},
		delay:   25 * time.Millisecond,
	}

	summary, err := check.Execute(context.Background(), check.Options{
		RepoDir:     "/tmp/repo",
		ChangedOnly: true,
		Profile:     domain.ProfileFast,
		BudgetMs:    5,
	}, check.CommandDeps{
		Describer: stubDescriber{cfg: cfg},
		Detector:  stubDetector{changed: []string{"main.go"}},
		BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider {
			return []domain.CheckProvider{slowProvider}
		},
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if !summary.OK {
		t.Fatalf("budget exceeded should remain advisory (OK=true), got OK=false: %+v", summary.Diagnostics)
	}
	if !summary.BudgetExceeded || summary.BudgetMs != 5 || summary.DurationMs < 5 {
		t.Fatalf("expected BudgetExceeded=true, BudgetMs=5, DurationMs>=5; got %+v", summary)
	}
	found := false
	for _, d := range summary.Diagnostics {
		if d.Rule == domain.RuleLatencyBudgetExceeded && d.Severity == domain.SeverityWarning {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected latency-budget-exceeded warning diagnostic, got %+v", summary.Diagnostics)
	}
}

func TestCheckRunCLIPropagatesDepsTrustRepoProviders(t *testing.T) {
	cfg := domain.PreflightConfig{
		RepoRoot: "/tmp/repo",
		Contract: domain.DefaultPullRequestContract(),
	}
	var capturedTrust bool
	var stdout, stderr bytes.Buffer
	code := check.RunCLI(
		context.Background(),
		[]string{"--changed", "--json"},
		check.CommandDeps{
			Describer: stubDescriber{cfg: cfg},
			Detector:  stubDetector{changed: []string{"main.go"}},
			BuildProvider: func(_ domain.PreflightConfig, repoCtx domain.RepoContext) []domain.CheckProvider {
				capturedTrust = repoCtx.TrustRepoProviders
				return nil
			},
			Renderer:           renderer.New(),
			Stdout:             &stdout,
			Stderr:             &stderr,
			WorkDir:            "/tmp/repo",
			TrustRepoProviders: true,
		},
	)
	if code != domain.ExitOK {
		t.Fatalf("check.RunCLI exit=%d stderr=%s", code, stderr.String())
	}
	if !capturedTrust {
		t.Fatalf("expected TrustRepoProviders=true from CommandDeps propagated to RepoContext")
	}
}

func TestCheckRunCLIRejectsInvalidJobsFlag(t *testing.T) {
	for _, bad := range []string{"0", "-2", "abc", ""} {
		var stdout, stderr bytes.Buffer
		code := check.RunCLI(
			context.Background(),
			[]string{"--changed", "--jobs=" + bad},
			check.CommandDeps{
				Describer: stubDescriber{},
				Detector:  stubDetector{changed: []string{"main.go"}},
				Renderer:  renderer.New(),
				Stdout:    &stdout,
				Stderr:    &stderr,
				WorkDir:   "/tmp/repo",
				EnvLookup: func(string) string { return "" },
			},
		)
		if code != domain.ExitConfigError {
			t.Fatalf("--jobs=%q: expected ExitConfigError (%d), got %d; stderr=%s", bad, domain.ExitConfigError, code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "--jobs") || !strings.Contains(stderr.String(), "positive integer") {
			t.Fatalf("--jobs=%q: expected clear error mentioning --jobs and positive integer, got: %s", bad, stderr.String())
		}
	}
}
