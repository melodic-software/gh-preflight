package check_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/app/checkrunner"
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

	if code != domain.ExitOK {
		t.Fatalf("expected ExitOK for fast profile, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	var summary domain.RunSummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, stdout.String())
	}
	if !summary.OK || len(summary.Results) != 4 {
		t.Fatalf("expected OK with 4 fast results (full-only excluded), got %+v", summary)
	}

	// Verify --only bypasses profile filter and runs full-only-check.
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

type peakTrackingProvider struct {
	id        string
	active    *atomic.Int32
	maxActive *atomic.Int32
	delay     time.Duration
}

func (p *peakTrackingProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:       p.id,
		Profiles: []domain.Profile{domain.ProfileFast},
	}
}
func (p *peakTrackingProvider) MatchFiles(files []string) []string { return files }
func (p *peakTrackingProvider) Probe(_ context.Context, _ domain.RepoContext) domain.CapabilityProbe {
	return domain.CapabilityProbe{Available: true}
}
func (p *peakTrackingProvider) Run(_ context.Context, _ []string, _ domain.RepoContext) ([]domain.Diagnostic, error) {
	cur := p.active.Add(1)
	for {
		prev := p.maxActive.Load()
		if cur <= prev || p.maxActive.CompareAndSwap(prev, cur) {
			break
		}
	}
	time.Sleep(p.delay)
	p.active.Add(-1)
	return nil, nil
}

func TestCheckRunCLIJobsFlagAndEnvPrecedence(t *testing.T) {
	cfg := domain.PreflightConfig{
		RepoRoot: "/tmp/repo",
		Contract: domain.DefaultPullRequestContract(),
	}

	makeProviders := func(count int, active, maxActive *atomic.Int32) []domain.CheckProvider {
		out := make([]domain.CheckProvider, count)
		for i := range out {
			out[i] = &peakTrackingProvider{
				id:        fmt.Sprintf("p-%02d", i),
				active:    active,
				maxActive: maxActive,
				delay:     15 * time.Millisecond,
			}
		}
		return out
	}

	t.Run("--jobs overrides GH_PREFLIGHT_JOBS", func(t *testing.T) {
		var active, maxActive atomic.Int32
		var stdout, stderr bytes.Buffer
		code := check.RunCLI(
			context.Background(),
			[]string{"--changed", "--jobs", "2", "--json"},
			check.CommandDeps{
				Describer: stubDescriber{cfg: cfg},
				Detector:  stubDetector{changed: []string{"main.go"}},
				BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider {
					return makeProviders(6, &active, &maxActive)
				},
				Renderer: renderer.New(),
				Stdout:   &stdout,
				Stderr:   &stderr,
				WorkDir:  "/tmp/repo",
				EnvLookup: func(key string) string {
					if key == checkrunner.EnvJobs {
						return "5"
					}
					return ""
				},
			},
		)
		if code != domain.ExitOK {
			t.Fatalf("expected ExitOK, got %d; stderr=%s", code, stderr.String())
		}
		if peak := maxActive.Load(); peak > 2 {
			t.Fatalf("expected --jobs 2 to cap peak concurrency at 2, got %d", peak)
		}
	})

	t.Run("GH_PREFLIGHT_JOBS applies when --jobs is omitted", func(t *testing.T) {
		var active, maxActive atomic.Int32
		var stdout, stderr bytes.Buffer
		code := check.RunCLI(
			context.Background(),
			[]string{"--changed", "--json"},
			check.CommandDeps{
				Describer: stubDescriber{cfg: cfg},
				Detector:  stubDetector{changed: []string{"main.go"}},
				BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider {
					return makeProviders(6, &active, &maxActive)
				},
				Renderer: renderer.New(),
				Stdout:   &stdout,
				Stderr:   &stderr,
				WorkDir:  "/tmp/repo",
				EnvLookup: func(key string) string {
					if key == checkrunner.EnvJobs {
						return "2"
					}
					return ""
				},
			},
		)
		if code != domain.ExitOK {
			t.Fatalf("expected ExitOK, got %d; stderr=%s", code, stderr.String())
		}
		if peak := maxActive.Load(); peak > 2 {
			t.Fatalf("expected GH_PREFLIGHT_JOBS=2 to cap peak concurrency at 2, got %d", peak)
		}
	})

	t.Run("invalid --jobs values fail with ExitConfigError", func(t *testing.T) {
		for _, bad := range []string{"0", "-2", "abc", ""} {
			var stdout, stderr bytes.Buffer
			code := check.RunCLI(
				context.Background(),
				[]string{"--changed", "--jobs=" + bad},
				check.CommandDeps{
					Describer: stubDescriber{cfg: cfg},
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
	})

	t.Run("invalid GH_PREFLIGHT_JOBS fails with ExitConfigError", func(t *testing.T) {
		for _, bad := range []string{"0", "-1", "not-a-number"} {
			var stdout, stderr bytes.Buffer
			code := check.RunCLI(
				context.Background(),
				[]string{"--changed"},
				check.CommandDeps{
					Describer: stubDescriber{cfg: cfg},
					Detector:  stubDetector{changed: []string{"main.go"}},
					Renderer:  renderer.New(),
					Stdout:    &stdout,
					Stderr:    &stderr,
					WorkDir:   "/tmp/repo",
					EnvLookup: func(key string) string {
						if key == checkrunner.EnvJobs {
							return bad
						}
						return ""
					},
				},
			)
			if code != domain.ExitConfigError {
				t.Fatalf("%s=%q: expected ExitConfigError (%d), got %d; stderr=%s", checkrunner.EnvJobs, bad, domain.ExitConfigError, code, stderr.String())
			}
			if !strings.Contains(stderr.String(), checkrunner.EnvJobs) || !strings.Contains(stderr.String(), "positive integer") {
				t.Fatalf("%s=%q: expected clear error mentioning %s and positive integer, got: %s", checkrunner.EnvJobs, bad, checkrunner.EnvJobs, stderr.String())
			}
		}
	})

	t.Run("help documents --jobs and GH_PREFLIGHT_JOBS", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := check.RunCLI(context.Background(), []string{"--help"}, check.CommandDeps{
			Stdout: &stdout,
			Stderr: &stderr,
		})
		if code != domain.ExitOK {
			t.Fatalf("expected ExitOK, got %d", code)
		}
		if !strings.Contains(stdout.String(), "--jobs") || !strings.Contains(stdout.String(), checkrunner.EnvJobs) {
			t.Fatalf("expected --jobs and %s in help output:\n%s", checkrunner.EnvJobs, stdout.String())
		}
	})
}
