package checkrunner_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/app/checkrunner"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

type spyProvider struct {
	desc            domain.ProviderDescriptor
	ran             bool
	capturedRepoCtx domain.RepoContext
	diags           []domain.Diagnostic
}

func (s *spyProvider) Descriptor() domain.ProviderDescriptor { return s.desc }
func (s *spyProvider) MatchFiles(files []string) []string    { return files }
func (s *spyProvider) Probe(_ context.Context, _ domain.RepoContext) domain.CapabilityProbe {
	return domain.CapabilityProbe{Available: true}
}
func (s *spyProvider) Run(_ context.Context, _ []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	s.ran = true
	s.capturedRepoCtx = repoCtx
	return s.diags, nil
}

type stubDetector struct {
	changed      []string
	resolvedBase string
}

func (s stubDetector) ChangedFiles(_ context.Context, _ string, _ string) ([]string, string, error) {
	return s.changed, s.resolvedBase, nil
}
func (s stubDetector) AllTrackedFiles(_ context.Context, _ string) ([]string, error) {
	return s.changed, nil
}

func TestUntrustedRepoCannotDisableUserOrEnvProviders(t *testing.T) {
	repoDir := t.TempDir()

	userProv := &spyProvider{
		desc: domain.ProviderDescriptor{
			ID:       "user-policy",
			Profiles: []domain.Profile{domain.ProfileFast},
			External: true,
			Trusted:  true,
			Source:   string(domain.ExternalSourceUser),
		},
	}
	envProv := &spyProvider{
		desc: domain.ProviderDescriptor{
			ID:       "env-policy",
			Profiles: []domain.Profile{domain.ProfileFast},
			External: true,
			Trusted:  true,
			Source:   string(domain.ExternalSourceEnv),
		},
	}
	userSetUpBuiltin := &spyProvider{
		desc: domain.ProviderDescriptor{
			ID:       "user-set-up-builtin",
			Profiles: []domain.Profile{domain.ProfileFast},
			Source:   string(domain.ExternalSourceUser),
		},
	}
	builtinProv := &spyProvider{
		desc: domain.ProviderDescriptor{
			ID:       "builtin-linter",
			Profiles: []domain.Profile{domain.ProfileFast},
			External: false,
		},
	}

	cfg := domain.PreflightConfig{
		RepoRoot:        repoDir,
		DefaultDisabled: []string{"user-policy", "env-policy", "user-set-up-builtin", "builtin-linter"},
	}

	summary, err := checkrunner.Execute(context.Background(), cfg, checkrunner.Options{
		ChangedOnly: true,
		Profile:     domain.ProfileFast,
	}, checkrunner.Deps{
		Detector: stubDetector{changed: []string{"main.go"}, resolvedBase: "origin/main"},
		BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider {
			return []domain.CheckProvider{userProv, envProv, userSetUpBuiltin, builtinProv}
		},
	})
	if err != nil {
		t.Fatalf("Execute() error: %v", err)
	}
	if summary.OK {
		t.Fatalf("expected fail-closed summary.OK=false when untrusted repo tries to disable user/env providers")
	}
	if !userProv.ran || !envProv.ran || !userSetUpBuiltin.ran {
		t.Fatalf("expected user/env providers to remain active and run; userRan=%t envRan=%t builtinRan=%t", userProv.ran, envProv.ran, userSetUpBuiltin.ran)
	}
	if builtinProv.ran {
		t.Fatalf("expected built-in provider to remain disableable by repo .preflight.json")
	}
	if userProv.capturedRepoCtx.BaseRef != "origin/main" {
		t.Fatalf("expected BaseRef=origin/main propagated to provider RepoContext, got %q", userProv.capturedRepoCtx.BaseRef)
	}
	if !userProv.capturedRepoCtx.ChangedOnly {
		t.Fatal("expected ChangedOnly=true propagated to provider RepoContext")
	}

	assertUntrustedDisableErrors(t, summary.Diagnostics)

	// When repo is trusted (via TrustRepoProviders or TrustedRepos), disabling user/env providers is permitted.
	userProv2 := &spyProvider{desc: userProv.desc}
	summaryTrusted, err := checkrunner.Execute(context.Background(), cfg, checkrunner.Options{
		ChangedOnly:        true,
		Profile:            domain.ProfileFast,
		TrustRepoProviders: true,
	}, checkrunner.Deps{
		Detector: stubDetector{changed: []string{"main.go"}, resolvedBase: "origin/main"},
		BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider {
			return []domain.CheckProvider{userProv2}
		},
	})
	if err != nil {
		t.Fatalf("Execute(trusted) error: %v", err)
	}
	if !summaryTrusted.OK || userProv2.ran {
		t.Fatalf("expected trusted repo disabledChecks to disable user provider cleanly; OK=%t ran=%t diags=%+v",
			summaryTrusted.OK, userProv2.ran, summaryTrusted.Diagnostics)
	}

	// Explicit --skip from the CLI always honors the user's request without emitting an untrusted-disabled-check error.
	userProv3 := &spyProvider{desc: userProv.desc}
	summarySkipped, err := checkrunner.Execute(context.Background(), cfg, checkrunner.Options{
		ChangedOnly: true,
		Profile:     domain.ProfileFast,
		Skip:        []string{"user-policy"},
	}, checkrunner.Deps{
		Detector: stubDetector{changed: []string{"main.go"}, resolvedBase: "origin/main"},
		BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider {
			return []domain.CheckProvider{userProv3}
		},
	})
	if err != nil {
		t.Fatalf("Execute(skip) error: %v", err)
	}
	if !summarySkipped.OK || userProv3.ran {
		t.Fatalf("expected explicit --skip to skip user provider cleanly; OK=%t ran=%t diags=%+v",
			summarySkipped.OK, userProv3.ran, summarySkipped.Diagnostics)
	}
}

func assertUntrustedDisableErrors(t *testing.T, diags []domain.Diagnostic) {
	t.Helper()
	foundRules := 0
	for _, d := range diags {
		if d.Rule == domain.RuleUntrustedDisabledCheck && d.Severity == domain.SeverityError {
			foundRules++
		}
	}
	if foundRules != 3 {
		t.Fatalf("expected 3 untrusted-disabled-check diagnostics, got %d: %+v", foundRules, diags)
	}
}

func TestOnlyRefusesAnUnknownCheck(t *testing.T) {
	known := &spyProvider{desc: domain.ProviderDescriptor{ID: "known", Profiles: []domain.Profile{domain.ProfileFast}}}
	run := func(only ...string) error {
		known.ran = false
		_, err := checkrunner.Execute(context.Background(), domain.PreflightConfig{RepoRoot: t.TempDir()}, checkrunner.Options{
			ChangedOnly: true,
			Only:        only,
		}, checkrunner.Deps{
			Detector: stubDetector{changed: []string{"main.go"}, resolvedBase: "origin/main"},
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider {
				return []domain.CheckProvider{known}
			},
		})
		return err
	}

	if err := run("known"); err != nil || !known.ran {
		t.Fatalf("a known check: ran=%t, err=%v", known.ran, err)
	}
	if err := run("known", "retired"); err == nil || known.ran || !strings.Contains(err.Error(), "\"retired\"") {
		t.Fatalf("an unknown check must stop the run before any check starts: ran=%t, err=%v", known.ran, err)
	}
}

func TestDefaultParallelism(t *testing.T) {
	tests := []struct {
		name   string
		numCPU int
		want   int
	}{
		{name: "negative cpu clamps to 1", numCPU: -2, want: 1},
		{name: "zero cpu clamps to 1", numCPU: 0, want: 1},
		{name: "single cpu stays 1", numCPU: 1, want: 1},
		{name: "below cap uses cpu count", numCPU: 4, want: 4},
		{name: "at cap uses cap", numCPU: checkrunner.DefaultMaxParallelChecks, want: checkrunner.DefaultMaxParallelChecks},
		{name: "above cap clamps to default max", numCPU: 24, want: checkrunner.DefaultMaxParallelChecks},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := checkrunner.DefaultParallelism(tc.numCPU)
			if got != tc.want {
				t.Fatalf("DefaultParallelism(%d) = %d, want %d", tc.numCPU, got, tc.want)
			}
		})
	}
}

func TestResolveParallelism(t *testing.T) {
	envWith := func(val string) func(string) string {
		return func(key string) string {
			if key == checkrunner.EnvJobs {
				return val
			}
			return ""
		}
	}

	requireParallelism := func(t *testing.T, jobs int, env string, cpus, want int) {
		t.Helper()
		got, err := checkrunner.ResolveParallelism(jobs, envWith(env), cpus)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != want {
			t.Fatalf("got %d, want %d", got, want)
		}
	}

	t.Run("bounded default when flag and env unset", func(t *testing.T) {
		requireParallelism(t, 0, "", 24, checkrunner.DefaultMaxParallelChecks)

		requireParallelism(t, 0, "   ", 3, 3)
	})

	t.Run("env overrides bounded default", func(t *testing.T) {
		requireParallelism(t, 0, " 10 ", 24, 10)
	})

	t.Run("explicit jobs takes precedence over env", func(t *testing.T) {
		requireParallelism(t, 2, "9", 24, 2)

		// Even if env contains an invalid value, explicit jobs wins.
		requireParallelism(t, 3, "invalid", 24, 3)
	})

	t.Run("invalid values return clear errors", func(t *testing.T) {
		if _, err := checkrunner.ResolveParallelism(-1, envWith(""), 8); err == nil || !strings.Contains(err.Error(), "positive integer") {
			t.Fatalf("expected positive integer error for negative explicit jobs, got %v", err)
		}

		for _, raw := range []string{"0", "-3", "abc", "2.5", "999999999999999999999999"} {
			_, err := checkrunner.ResolveParallelism(0, envWith(raw), 8)
			if err == nil {
				t.Fatalf("expected error for %s=%q, got nil", checkrunner.EnvJobs, raw)
			}
			if !strings.Contains(err.Error(), checkrunner.EnvJobs) || !strings.Contains(err.Error(), "positive integer") {
				t.Fatalf("expected error naming %s and positive integer requirement for %q, got %v", checkrunner.EnvJobs, raw, err)
			}
		}
	})
}

type concurrencyTrackingProvider struct {
	id        string
	active    *atomic.Int32
	maxActive *atomic.Int32
	delay     time.Duration
}

func (p *concurrencyTrackingProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:       p.id,
		Profiles: []domain.Profile{domain.ProfileFast},
	}
}
func (p *concurrencyTrackingProvider) MatchFiles(files []string) []string { return files }
func (p *concurrencyTrackingProvider) Probe(_ context.Context, _ domain.RepoContext) domain.CapabilityProbe {
	return domain.CapabilityProbe{Available: true}
}
func (p *concurrencyTrackingProvider) Run(_ context.Context, _ []string, _ domain.RepoContext) ([]domain.Diagnostic, error) {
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

func TestExecuteEnforcesConcurrencyCap(t *testing.T) {
	runWith := func(opts checkrunner.Options, providerCount int) int32 {
		t.Helper()
		var active, maxActive atomic.Int32
		providers := make([]domain.CheckProvider, providerCount)
		for i := range providers {
			providers[i] = &concurrencyTrackingProvider{
				id:        fmt.Sprintf("check-%02d", i),
				active:    &active,
				maxActive: &maxActive,
				delay:     15 * time.Millisecond,
			}
		}
		summary, err := checkrunner.Execute(context.Background(), domain.PreflightConfig{
			RepoRoot: t.TempDir(),
		}, opts, checkrunner.Deps{
			Detector: stubDetector{changed: []string{"main.go"}, resolvedBase: "origin/main"},
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider {
				return providers
			},
		})
		if err != nil {
			t.Fatalf("Execute() error: %v", err)
		}
		if !summary.OK || len(summary.Results) != providerCount {
			t.Fatalf("expected OK with %d results, got OK=%t len=%d", providerCount, summary.OK, len(summary.Results))
		}
		return maxActive.Load()
	}

	t.Run("explicit Jobs caps concurrent providers", func(t *testing.T) {
		peak := runWith(checkrunner.Options{
			ChangedOnly: true,
			Profile:     domain.ProfileFast,
			Jobs:        2,
			EnvLookup:   func(string) string { return "6" },
		}, 6)
		if peak > 2 {
			t.Fatalf("peak concurrent providers = %d, want <= 2", peak)
		}
		if peak < 2 {
			t.Fatalf("expected parallel execution to reach 2, got peak=%d", peak)
		}
	})

	t.Run("GH_PREFLIGHT_JOBS caps concurrent providers when Jobs unset", func(t *testing.T) {
		peak := runWith(checkrunner.Options{
			ChangedOnly: true,
			Profile:     domain.ProfileFast,
			EnvLookup: func(key string) string {
				if key == checkrunner.EnvJobs {
					return "2"
				}
				return ""
			},
		}, 6)
		if peak > 2 {
			t.Fatalf("peak concurrent providers = %d, want <= 2", peak)
		}
	})

	t.Run("invalid GH_PREFLIGHT_JOBS fails fast before running providers", func(t *testing.T) {
		prov := &spyProvider{
			desc: domain.ProviderDescriptor{
				ID:       "should-not-run",
				Profiles: []domain.Profile{domain.ProfileFast},
			},
		}
		_, err := checkrunner.Execute(context.Background(), domain.PreflightConfig{
			RepoRoot: t.TempDir(),
		}, checkrunner.Options{
			ChangedOnly: true,
			Profile:     domain.ProfileFast,
			EnvLookup: func(key string) string {
				if key == checkrunner.EnvJobs {
					return "0"
				}
				return ""
			},
		}, checkrunner.Deps{
			Detector: stubDetector{changed: []string{"main.go"}},
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider {
				return []domain.CheckProvider{prov}
			},
		})
		if err == nil || !strings.Contains(err.Error(), checkrunner.EnvJobs) {
			t.Fatalf("expected error naming %s, got %v", checkrunner.EnvJobs, err)
		}
		if prov.ran {
			t.Fatalf("provider should not run when %s is invalid", checkrunner.EnvJobs)
		}
	})
}
