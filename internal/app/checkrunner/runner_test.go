package checkrunner_test

import (
	"context"
	"testing"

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
	builtinProv := &spyProvider{
		desc: domain.ProviderDescriptor{
			ID:       "builtin-linter",
			Profiles: []domain.Profile{domain.ProfileFast},
			External: false,
		},
	}

	cfg := domain.PreflightConfig{
		RepoRoot:        repoDir,
		DefaultDisabled: []string{"user-policy", "env-policy", "builtin-linter"},
	}

	summary, err := checkrunner.Execute(context.Background(), cfg, checkrunner.Options{
		ChangedOnly: true,
		Profile:     domain.ProfileFast,
	}, checkrunner.Deps{
		Detector: stubDetector{changed: []string{"main.go"}, resolvedBase: "origin/main"},
		BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider {
			return []domain.CheckProvider{userProv, envProv, builtinProv}
		},
	})
	if err != nil {
		t.Fatalf("Execute() error: %v", err)
	}
	if summary.OK {
		t.Fatalf("expected fail-closed summary.OK=false when untrusted repo tries to disable user/env providers")
	}
	if !userProv.ran || !envProv.ran {
		t.Fatalf("expected user/env providers to remain active and run; userRan=%t envRan=%t", userProv.ran, envProv.ran)
	}
	if builtinProv.ran {
		t.Fatalf("expected built-in provider to remain disableable by repo .preflight.json")
	}
	if userProv.capturedRepoCtx.BaseRef != "origin/main" {
		t.Fatalf("expected BaseRef=origin/main propagated to provider RepoContext, got %q", userProv.capturedRepoCtx.BaseRef)
	}

	foundRules := 0
	for _, d := range summary.Diagnostics {
		if d.Rule == domain.RuleUntrustedDisabledCheck && d.Severity == domain.SeverityError {
			foundRules++
		}
	}
	if foundRules != 2 {
		t.Fatalf("expected 2 untrusted-disabled-check diagnostics, got %d: %+v", foundRules, summary.Diagnostics)
	}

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
