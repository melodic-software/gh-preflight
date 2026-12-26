package configloader_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestLoaderLayersTemplateAutomationPreflightAndUserConfig(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "sample-repo")
	userDir := filepath.Join(tmp, "user-config")
	manifestDir := filepath.Join(tmp, "org-providers")

	if err := os.MkdirAll(filepath.Join(repoDir, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(manifestDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// PR Template.
	template := "## Summary\n\n## Verification\n\n## Related\n"
	if err := os.WriteFile(filepath.Join(repoDir, ".github", "PULL_REQUEST_TEMPLATE.md"), []byte(template), 0o600); err != nil {
		t.Fatal(err)
	}

	// automation.json with checks.prContract.
	automation := `{
  "checks": {
    "prContract": {
      "types": ["feat", "fix", "docs"],
      "draft": "refuse",
      "linkageMode": "enforce"
    }
  }
}`
	if err := os.WriteFile(filepath.Join(repoDir, "automation.json"), []byte(automation), 0o600); err != nil {
		t.Fatal(err)
	}

	// Repo .preflight.json declaring a repo-local provider and disabling one built-in check.
	preflight := `{
  "schemaVersion": "preflight.provider.v1",
  "disabledChecks": ["zizmor"],
  "providers": [
    {
      "id": "repo-custom",
      "profile": "fast",
      "matchGlobs": ["**/*.go"],
      "command": ["sh", "${REPO_ROOT}/check.sh"]
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(repoDir, ".preflight.json"), []byte(preflight), 0o600); err != nil {
		t.Fatal(err)
	}

	// External manifest loaded from user config.
	manifestPath := filepath.Join(manifestDir, "manifest.json")
	manifest := `{
  "schemaVersion": "preflight.provider.v1",
  "providers": [
    {
      "id": "user-manifest-check",
      "profile": "fast",
      "matchGlobs": ["**/*.yml"],
      "command": ["node", "${PROVIDER_DIR}/provider.mjs"],
      "checkArgs": ["check", "--repo", "${REPO_ROOT}"]
    }
  ]
}`
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	// User config file.
	userConfigPath := filepath.Join(userDir, "config.json")
	userConfig := `{
  "trustedRepos": ["` + filepath.ToSlash(repoDir) + `"],
  "providerManifests": ["` + filepath.ToSlash(manifestPath) + `"]
}`
	if err := os.WriteFile(userConfigPath, []byte(userConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := &configloader.Loader{
		UserConfigPath: userConfigPath,
		EnvLookup:      func(string) string { return "" },
	}

	cfg, err := loader.Load(repoDir)
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}

	wantTypes := []string{"feat", "fix", "docs"}
	if !reflect.DeepEqual(cfg.Contract.Title.AllowedTypes, wantTypes) {
		t.Fatalf("AllowedTypes = %v, want %v", cfg.Contract.Title.AllowedTypes, wantTypes)
	}
	if cfg.Contract.Lifecycle.Draft != domain.DraftPolicyRefuse {
		t.Fatalf("Draft = %q, want %q", cfg.Contract.Lifecycle.Draft, domain.DraftPolicyRefuse)
	}
	wantSections := []string{"Summary", "Verification", "Related"}
	if !reflect.DeepEqual(cfg.Contract.Body.RequiredSections, wantSections) {
		t.Fatalf("RequiredSections = %v, want %v", cfg.Contract.Body.RequiredSections, wantSections)
	}
	if len(cfg.DefaultDisabled) != 1 || cfg.DefaultDisabled[0] != "zizmor" {
		t.Fatalf("DefaultDisabled = %v, want [zizmor]", cfg.DefaultDisabled)
	}
	if len(cfg.ExternalProviders) != 2 {
		t.Fatalf("expected 2 external providers, got %d: %+v", len(cfg.ExternalProviders), cfg.ExternalProviders)
	}
	if cfg.ExternalProviders[0].Source != domain.ExternalSourceRepo {
		t.Fatalf("expected first provider source=repo-config, got %q", cfg.ExternalProviders[0].Source)
	}
	if cfg.ExternalProviders[1].Source != domain.ExternalSourceUser {
		t.Fatalf("expected second provider source=user-config, got %q", cfg.ExternalProviders[1].Source)
	}
	if cfg.ExternalProviders[1].ProviderDir != manifestDir {
		t.Fatalf("expected ProviderDir=%q, got %q", manifestDir, cfg.ExternalProviders[1].ProviderDir)
	}
}

func TestLoaderEnvProviders(t *testing.T) {
	tmp := t.TempDir()
	manifestPath := filepath.Join(tmp, "env-manifest.json")
	manifest := `{
  "schemaVersion": "preflight.provider.v1",
  "providers": [
    {
      "id": "env-check",
      "matchGlobs": ["**/*"],
      "command": ["true"]
    }
  ]
}`
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := &configloader.Loader{
		UserConfigPath: filepath.Join(tmp, "nonexistent-user.json"),
		EnvLookup: func(key string) string {
			if key == "GH_PREFLIGHT_PROVIDERS" {
				return manifestPath
			}
			return ""
		},
	}

	cfg, err := loader.Load(tmp)
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if len(cfg.ExternalProviders) != 1 || cfg.ExternalProviders[0].Source != domain.ExternalSourceEnv {
		t.Fatalf("expected 1 env provider, got %+v", cfg.ExternalProviders)
	}
}

func TestLoaderResolvesEnclosingRepoRootFromSubdirectory(t *testing.T) {
	repoDir := t.TempDir()
	nestedDir := filepath.Join(repoDir, "pkg", "sub")
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".github", "PULL_REQUEST_TEMPLATE.md"), []byte("## Summary\n\n## Verification\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := &configloader.Loader{
		UserConfigPath: filepath.Join(repoDir, "nonexistent.json"),
		EnvLookup:      func(string) string { return "" },
	}
	cfg, err := loader.Load(nestedDir)
	if err != nil {
		t.Fatalf("Load(nestedDir) error: %v", err)
	}
	if cfg.RepoRoot != repoDir {
		t.Fatalf("RepoRoot = %q, want %q", cfg.RepoRoot, repoDir)
	}
	if !reflect.DeepEqual(cfg.Contract.Body.RequiredSections, []string{"Summary", "Verification"}) {
		t.Fatalf("RequiredSections = %v, want [Summary Verification]", cfg.Contract.Body.RequiredSections)
	}
}
