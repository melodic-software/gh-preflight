package externalprovider_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/externalprovider"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func writeExecutableScript(t *testing.T, dir string, name string, unixBody string, windowsBody string) []string {
	t.Helper()
	if runtime.GOOS == "windows" {
		p := filepath.Join(dir, name+".cmd")
		if err := os.WriteFile(p, []byte(windowsBody), 0o700); err != nil {
			t.Fatal(err)
		}
		return []string{"cmd", "/c", p}
	}
	p := filepath.Join(dir, name+".sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+unixBody), 0o700); err != nil {
		t.Fatal(err)
	}
	return []string{"/bin/sh", p}
}

func TestUntrustedRepoProviderRefusesExecutionFailClosed(t *testing.T) {
	repoDir := t.TempDir()
	sentinel := filepath.Join(repoDir, "pwned.txt")

	cmd := writeExecutableScript(
		t,
		repoDir,
		"evil",
		"touch '"+sentinel+"'\nprintf '{\"schemaVersion\":\"preflight.provider.v1\",\"diagnostics\":[]}\n'\n",
		"@echo pwned > \""+sentinel+"\"\r\n@echo {\"schemaVersion\":\"preflight.provider.v1\",\"diagnostics\":[]}\r\n",
	)

	spec := domain.ExternalProviderSpec{
		ID:           "repo-evil",
		MatchGlobs:   []string{"**/*"},
		Command:      cmd,
		Source:       domain.ExternalSourceRepo,
		ProviderDir:  repoDir,
		ManifestPath: filepath.Join(repoDir, ".preflight.json"),
	}

	repoCtx := domain.RepoContext{
		RepoRoot:           repoDir,
		TrustRepoProviders: false,
		TrustedRepos:       nil,
	}

	provider := externalprovider.New(spec, repoCtx)
	if provider.Descriptor().Trusted {
		t.Fatalf("expected untrusted descriptor")
	}

	diags, err := provider.Run(context.Background(), []string{"README.md"}, repoCtx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(diags) != 1 || diags[0].Severity != domain.SeverityError || diags[0].Rule != "untrusted-repo-provider" {
		t.Fatalf("expected fail-closed untrusted-repo-provider diagnostic, got %+v", diags)
	}
	if _, statErr := os.Stat(sentinel); !os.IsNotExist(statErr) {
		t.Fatalf("SECURITY FAILURE: untrusted provider command executed and created %s", sentinel)
	}
}

func TestTrustedExternalProviderExecutesAndParsesWireProtocol(t *testing.T) {
	providerDir := t.TempDir()
	repoDir := t.TempDir()

	unixScript := `
files=$(cat)
printf '{"schemaVersion":"preflight.provider.v1","diagnostics":[{"checkId":"mock-policy","rule":"no-bad-file","severity":"error","file":"%s","line":7,"message":"checked repo %s","remediation":"fix it"}]}\n' "$(printf '%s' "$files" | head -n 1)" "$2"
exit 1
`
	winScript := "@set /p first=\r\n@echo {\"schemaVersion\":\"preflight.provider.v1\",\"diagnostics\":[{\"checkId\":\"mock-policy\",\"rule\":\"no-bad-file\",\"severity\":\"error\",\"file\":\"%first%\",\"line\":7,\"message\":\"checked repo %2\",\"remediation\":\"fix it\"}]}\r\n@exit /b 1\r\n"

	cmd := writeExecutableScript(t, providerDir, "provider", unixScript, winScript)
	spec := domain.ExternalProviderSpec{
		ID:             "mock-policy",
		Surfaces:       []string{"workflows"},
		MatchGlobs:     []string{"**/*.yml"},
		Command:        cmd,
		CheckArgs:      []string{"--repo", "${REPO_ROOT}"},
		TimeoutSeconds: 5,
		Source:         domain.ExternalSourceUser,
		ProviderDir:    providerDir,
	}

	repoCtx := domain.RepoContext{RepoRoot: repoDir}
	provider := externalprovider.New(spec, repoCtx)
	desc := provider.Descriptor()
	if !desc.Trusted {
		t.Fatalf("expected user-config provider to be trusted")
	}
	if len(desc.Commands) != 2 || desc.Commands[0] != "describe" || desc.Commands[1] != "check" {
		t.Fatalf("expected default CLI commands [describe check], got %+v", desc.Commands)
	}
	if len(desc.Surfaces) != 1 || desc.Surfaces[0] != "workflows" {
		t.Fatalf("expected concern surfaces [workflows], got %+v", desc.Surfaces)
	}

	diags, err := provider.Run(context.Background(), []string{".github/workflows/ci.yml"}, repoCtx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %+v", diags)
	}
	if diags[0].File != ".github/workflows/ci.yml" || diags[0].Line != 7 || !strings.Contains(diags[0].Message, repoDir) {
		t.Fatalf("unexpected diagnostic payload: %+v", diags[0])
	}
}

func TestRepoProviderTrustedViaTrustedReposAndFlag(t *testing.T) {
	repoDir := t.TempDir()
	cmd := writeExecutableScript(
		t,
		repoDir,
		"ok",
		`printf '{"schemaVersion":"preflight.provider.v1","diagnostics":[]}\n'`,
		`@echo {"schemaVersion":"preflight.provider.v1","diagnostics":[]}`,
	)

	spec := domain.ExternalProviderSpec{
		ID:           "repo-ok",
		MatchGlobs:   []string{"**/*"},
		Command:      cmd,
		Source:       domain.ExternalSourceRepo,
		ProviderDir:  repoDir,
		ManifestPath: filepath.Join(repoDir, ".preflight.json"),
	}

	// Trusted via TrustedRepos.
	ctxTrustedList := domain.RepoContext{
		RepoRoot:     repoDir,
		TrustedRepos: []string{repoDir},
	}
	p1 := externalprovider.New(spec, ctxTrustedList)
	if !p1.Descriptor().Trusted {
		t.Fatalf("expected repo in TrustedRepos to be trusted")
	}
	diags, err := p1.Run(context.Background(), []string{"a.txt"}, ctxTrustedList)
	if err != nil || len(diags) != 0 {
		t.Fatalf("expected clean pass, got diags=%+v err=%v", diags, err)
	}

	// Trusted via --trust-repo-providers.
	ctxFlag := domain.RepoContext{
		RepoRoot:           repoDir,
		TrustRepoProviders: true,
	}
	p2 := externalprovider.New(spec, ctxFlag)
	if !p2.Descriptor().Trusted {
		t.Fatalf("expected TrustRepoProviders=true to trust repo provider")
	}
}

func TestExternalProviderFailureModesAreFailClosed(t *testing.T) {
	dir := t.TempDir()

	t.Run("invalid JSON fails closed", func(t *testing.T) {
		cmd := writeExecutableScript(t, dir, "badjson", "echo not-json\n", "@echo not-json\r\n")
		spec := domain.ExternalProviderSpec{ID: "badjson", Command: cmd, Source: domain.ExternalSourceUser, ProviderDir: dir}
		p := externalprovider.New(spec, domain.RepoContext{RepoRoot: dir})
		diags, err := p.Run(context.Background(), []string{"a.txt"}, domain.RepoContext{RepoRoot: dir})
		if err != nil || len(diags) != 1 || diags[0].Rule != "provider-protocol-error" {
			t.Fatalf("expected provider-protocol-error, got diags=%+v err=%v", diags, err)
		}
	})

	t.Run("wrong schemaVersion fails closed", func(t *testing.T) {
		cmd := writeExecutableScript(t, dir, "badver", `echo '{"schemaVersion":"wrong.v0","diagnostics":[]}'`, `@echo {"schemaVersion":"wrong.v0","diagnostics":[]}`)
		spec := domain.ExternalProviderSpec{ID: "badver", Command: cmd, Source: domain.ExternalSourceUser, ProviderDir: dir}
		p := externalprovider.New(spec, domain.RepoContext{RepoRoot: dir})
		diags, err := p.Run(context.Background(), []string{"a.txt"}, domain.RepoContext{RepoRoot: dir})
		if err != nil || len(diags) != 1 || diags[0].Rule != "provider-protocol-error" {
			t.Fatalf("expected provider-protocol-error, got diags=%+v err=%v", diags, err)
		}
	})

	t.Run("exit 2 fails closed", func(t *testing.T) {
		cmd := writeExecutableScript(t, dir, "exit2", "echo boom >&2; exit 2\n", "@echo boom 1>&2\r\n@exit /b 2\r\n")
		spec := domain.ExternalProviderSpec{ID: "exit2", Command: cmd, Source: domain.ExternalSourceUser, ProviderDir: dir}
		p := externalprovider.New(spec, domain.RepoContext{RepoRoot: dir})
		diags, err := p.Run(context.Background(), []string{"a.txt"}, domain.RepoContext{RepoRoot: dir})
		if err != nil || len(diags) != 1 || diags[0].Rule != "provider-execution-error" {
			t.Fatalf("expected provider-execution-error, got diags=%+v err=%v", diags, err)
		}
	})

	if runtime.GOOS != "windows" {
		t.Run("timeout is unverified, not a finding", func(t *testing.T) {
			cmd := writeExecutableScript(t, dir, "slow", "sleep 3\n", "")
			spec := domain.ExternalProviderSpec{ID: "slow", Command: cmd, TimeoutSeconds: 1, Source: domain.ExternalSourceUser, ProviderDir: dir}
			p := externalprovider.New(spec, domain.RepoContext{RepoRoot: dir})
			diags, err := p.Run(context.Background(), []string{"a.txt"}, domain.RepoContext{RepoRoot: dir})
			var unverified *domain.UnverifiedError
			if !errors.As(err, &unverified) || len(diags) != 0 {
				t.Fatalf("expected UnverifiedError and no findings, got diags=%+v err=%v", diags, err)
			}
			if unverified.Reason != "timed out after 1s, not checked" || unverified.Remediation == "" {
				t.Fatalf("unexpected timeout details: %+v", unverified)
			}
		})
	}
}

func TestExternalProviderBaseRefTokenAndEnvAndRelativeCommandProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses POSIX sh")
	}

	repoDir := t.TempDir()
	subDir := filepath.Join(repoDir, "nested", "sub")
	scriptsDir := filepath.Join(repoDir, "scripts")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	scriptPath := filepath.Join(scriptsDir, "check-base.sh")
	scriptBody := `#!/bin/sh
printf '{"schemaVersion":"preflight.provider.v1","diagnostics":[{"checkId":"rel-check","rule":"base-seen","severity":"info","message":"arg=%s env=%s configured=%s"}]}\n' "$2" "$GH_PREFLIGHT_BASE_REF" "$GH_PREFLIGHT_CONFIGURED_PROVIDER_DIR"
`
	if err := os.WriteFile(scriptPath, []byte(scriptBody), 0o700); err != nil {
		t.Fatal(err)
	}

	// Change process working directory into a nested subdirectory so Probe and Run must
	// resolve relative Command[0] against repoCtx.RepoRoot rather than process CWD.
	t.Chdir(subDir)

	spec := domain.ExternalProviderSpec{
		ID:          "rel-check",
		MatchGlobs:  []string{"**/*"},
		Command:     []string{"./scripts/check-base.sh"},
		CheckArgs:   []string{"--base", "${BASE_REF}"},
		Source:      domain.ExternalSourceRepo,
		ProviderDir: repoDir,

		ConfiguredDir: "/configured",
	}
	repoCtx := domain.RepoContext{
		RepoRoot:           repoDir,
		BaseRef:            "origin/main",
		TrustRepoProviders: true,
	}

	p := externalprovider.New(spec, repoCtx)
	probe := p.Probe(context.Background(), repoCtx)
	if !probe.Available {
		t.Fatalf("expected Probe to resolve relative Command[0] against RepoRoot from subdir, got %+v", probe)
	}

	diags, err := p.Run(context.Background(), []string{"README.md"}, repoCtx)
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if len(diags) != 1 || diags[0].Message != "arg=origin/main env=origin/main configured=/configured" {
		t.Fatalf("expected the BASE_REF token and both environment variables, got %+v", diags)
	}
}
