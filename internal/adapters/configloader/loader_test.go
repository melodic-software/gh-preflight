package configloader_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func TestLoaderParsesAutomationReadinessAndUserConfigExtensions(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	userDir := filepath.Join(tmp, "user")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}

	automation := `{
  "schemaVersion": 1,
  "workTracking": {
    "provider": "github-issues",
    "statusField": "Work status",
    "project": "Roadmap"
  },
  "workAdmission": {
    "enabled": true,
    "lowWater": 3,
    "highWater": 12,
    "bypassTags": ["urgent", "security"]
  },
  "stages": {
    "code-review": { "enabled": true, "mode": "enforcing" },
    "mutation-testing": { "enabled": false, "mode": "off" }
  },
  "capabilities": {
    "code-agent": {
      "enabled": true,
      "allowedEffects": ["read-only", "branch-push", "pull-request-write"]
    },
    "deploy-bot": {
      "enabled": false,
      "allowedEffects": ["read-only"]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(repoDir, "automation.json"), []byte(automation), 0o600); err != nil {
		t.Fatal(err)
	}

	userConfigPath := filepath.Join(userDir, "config.json")
	userConfig := `{
  "issueBodyContract": "contracts/issue-body.json",
  "issueFieldsContract": "contracts/issue-fields.json",
  "watchInterval": "45s",
  "dispatchBindings": {
    "audit": {
      "provider": "actions",
      "workflow": "run-audit.yml",
      "capability": "code-agent",
      "defaultInputs": { "capability": "audit" },
      "inputMap": { "instructions": "prompt" }
    }
  }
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

	if !cfg.Automation.Present {
		t.Fatalf("expected Automation.Present=true")
	}
	if cfg.Automation.WorkTracking == nil || cfg.Automation.WorkTracking.Provider != "github-issues" || cfg.Automation.WorkTracking.StatusField != "Work status" {
		t.Fatalf("unexpected WorkTracking: %+v", cfg.Automation.WorkTracking)
	}
	if cfg.Automation.WorkAdmission == nil || !cfg.Automation.WorkAdmission.IsEnabled() || *cfg.Automation.WorkAdmission.LowWater != 3 || *cfg.Automation.WorkAdmission.HighWater != 12 {
		t.Fatalf("unexpected WorkAdmission: %+v", cfg.Automation.WorkAdmission)
	}
	if !reflect.DeepEqual(cfg.Automation.WorkAdmission.BypassTags, []string{"urgent", "security"}) {
		t.Fatalf("BypassTags = %v", cfg.Automation.WorkAdmission.BypassTags)
	}
	if !cfg.Automation.Stages["code-review"].IsEnabled() || !cfg.Automation.Stages["mutation-testing"].IsDisabled() {
		t.Fatalf("unexpected Stages: %+v", cfg.Automation.Stages)
	}
	if !cfg.Automation.Capabilities["code-agent"].IsEnabled() || cfg.Automation.Capabilities["code-agent"].RefusesEffect("branch-push") {
		t.Fatalf("unexpected code-agent capability: %+v", cfg.Automation.Capabilities["code-agent"])
	}
	if cfg.Automation.Capabilities["deploy-bot"].IsEnabled() {
		t.Fatalf("expected deploy-bot disabled")
	}

	wantBodyContract := filepath.Join(userDir, "contracts", "issue-body.json")
	wantFieldsContract := filepath.Join(userDir, "contracts", "issue-fields.json")
	if cfg.IssueBodyContract != wantBodyContract || cfg.IssueFieldsContract != wantFieldsContract {
		t.Fatalf("contracts = (%q, %q), want (%q, %q)", cfg.IssueBodyContract, cfg.IssueFieldsContract, wantBodyContract, wantFieldsContract)
	}
	binding, ok := cfg.DispatchBindings["audit"]
	if !ok || binding.Workflow != "run-audit.yml" || binding.InputMap["instructions"] != "prompt" {
		t.Fatalf("unexpected DispatchBindings: %+v", cfg.DispatchBindings)
	}
	if cfg.WatchInterval != "45s" {
		t.Fatalf("WatchInterval = %q, want 45s", cfg.WatchInterval)
	}
}

type fakeRemoteReader struct {
	files map[string]string
}

func (f fakeRemoteReader) ReadRepoFile(_ context.Context, _ string, filePath string, _ string) ([]byte, bool, error) {
	if raw, ok := f.files[filePath]; ok {
		return []byte(raw), true, nil
	}
	return nil, false, nil
}

func TestLoaderLoadRemoteSkipsRemoteProviders(t *testing.T) {
	tmp := t.TempDir()
	loader := &configloader.Loader{
		UserConfigPath: filepath.Join(tmp, "nonexistent.json"),
		EnvLookup:      func(string) string { return "" },
	}
	reader := fakeRemoteReader{
		files: map[string]string{
			".github/PULL_REQUEST_TEMPLATE.md": "## Summary\n\n## Verification\n",
			"automation.json": `{
  "checks": { "prContract": { "draft": "refuse" } },
  "capabilities": { "worker": { "enabled": true, "allowedEffects": ["read-only"] } }
}`,
			".preflight.json": `{
  "schemaVersion": "preflight.provider.v1",
  "providers": [
    { "id": "untrusted-remote", "matchGlobs": ["**/*"], "command": ["echo", "bad"] }
  ]
}`,
		},
	}

	cfg, err := loader.LoadRemote(context.Background(), "acme/remote-app", "main", reader)
	if err != nil {
		t.Fatalf("LoadRemote error: %v", err)
	}
	if cfg.Contract.Lifecycle.Draft != domain.DraftPolicyRefuse {
		t.Fatalf("Draft = %q, want refuse", cfg.Contract.Lifecycle.Draft)
	}
	if !reflect.DeepEqual(cfg.Contract.Body.RequiredSections, []string{"Summary", "Verification"}) {
		t.Fatalf("RequiredSections = %v", cfg.Contract.Body.RequiredSections)
	}
	if !cfg.Automation.Present || !cfg.Automation.Capabilities["worker"].IsEnabled() {
		t.Fatalf("unexpected remote Automation: %+v", cfg.Automation)
	}
	if len(cfg.ExternalProviders) != 0 {
		t.Fatalf("remote .preflight.json providers must never be loaded, got %+v", cfg.ExternalProviders)
	}
}

func TestLoaderAppliesBaselinePRContractPolicyFromManifestAndRespectsTemplateOverride(t *testing.T) {
	tmp := t.TempDir()
	policyDir := filepath.Join(tmp, "pr-policy")
	manifestDir := filepath.Join(tmp, "providers")
	userDir := filepath.Join(tmp, "user")
	repoWithoutTemplate := filepath.Join(tmp, "repo-no-template")
	repoWithTemplate := filepath.Join(tmp, "repo-with-template")

	for _, dir := range []string{
		policyDir,
		manifestDir,
		userDir,
		repoWithoutTemplate,
		filepath.Join(repoWithTemplate, ".github"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	policyPath := filepath.Join(policyDir, "policy.json")
	policyJSON := `{
  "schemaVersion": 2,
  "title": {
    "allowedTypes": ["feat", "fix", "chore"],
    "requireScope": false
  },
  "body": {
    "briefingMaxLines": 40,
    "requiredSections": ["Summary", "Fix", "Verification", "Related"],
    "sectionGuidance": {
      "Summary": "Problem context.",
      "Fix": "Concrete change."
    },
    "optionalSections": ["Follow-ups"],
    "closingKeywords": ["Closes", "Fixes", "Resolves"],
    "noIssueMarkers": ["No linked issue"],
    "nonClosingMarkers": ["Refs", "Relates to"]
  }
}`
	if err := os.WriteFile(policyPath, []byte(policyJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	manifestPath := filepath.Join(manifestDir, "manifest.json")
	manifestJSON := `{
  "schemaVersion": "preflight.provider.v1",
  "prContractPolicy": "../pr-policy/policy.json",
  "providers": []
}`
	if err := os.WriteFile(manifestPath, []byte(manifestJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	userConfigPath := filepath.Join(userDir, "config.json")
	userConfigJSON := `{
  "providerManifests": ["` + filepath.ToSlash(manifestPath) + `"]
}`
	if err := os.WriteFile(userConfigPath, []byte(userConfigJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(repoWithTemplate, ".github", "PULL_REQUEST_TEMPLATE.md"),
		[]byte("## Summary\n\n## Testing\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	loader := &configloader.Loader{
		UserConfigPath: userConfigPath,
		EnvLookup:      func(string) string { return "" },
	}

	// Repo without PR template inherits canonical required sections & guidance from policy.json.
	cfgNoTpl, err := loader.Load(repoWithoutTemplate)
	if err != nil {
		t.Fatalf("Load(repoWithoutTemplate) error: %v", err)
	}
	wantDefault := []string{"Summary", "Fix", "Verification", "Related"}
	if !reflect.DeepEqual(cfgNoTpl.Contract.Body.RequiredSections, wantDefault) {
		t.Fatalf("RequiredSections = %v, want %v", cfgNoTpl.Contract.Body.RequiredSections, wantDefault)
	}
	if cfgNoTpl.Contract.Body.TemplateSource != policyPath {
		t.Fatalf("TemplateSource = %q, want %q", cfgNoTpl.Contract.Body.TemplateSource, policyPath)
	}
	if cfgNoTpl.PRContractPolicy != policyPath {
		t.Fatalf("PRContractPolicy = %q, want %q", cfgNoTpl.PRContractPolicy, policyPath)
	}
	if cfgNoTpl.Contract.Body.SectionGuidance["Fix"] != "Concrete change." {
		t.Fatalf("SectionGuidance[Fix] = %q", cfgNoTpl.Contract.Body.SectionGuidance["Fix"])
	}
	if cfgNoTpl.Contract.Body.BriefingMaxLines != 40 {
		t.Fatalf("BriefingMaxLines = %d, want 40", cfgNoTpl.Contract.Body.BriefingMaxLines)
	}

	// Repo WITH PR template overrides requiredSections while keeping policy defaults for other fields.
	cfgWithTpl, err := loader.Load(repoWithTemplate)
	if err != nil {
		t.Fatalf("Load(repoWithTemplate) error: %v", err)
	}
	wantOverride := []string{"Summary", "Testing"}
	if !reflect.DeepEqual(cfgWithTpl.Contract.Body.RequiredSections, wantOverride) {
		t.Fatalf("RequiredSections = %v, want %v", cfgWithTpl.Contract.Body.RequiredSections, wantOverride)
	}
	if cfgWithTpl.Contract.Body.TemplateSource != ".github/PULL_REQUEST_TEMPLATE.md" {
		t.Fatalf("TemplateSource = %q, want .github/PULL_REQUEST_TEMPLATE.md", cfgWithTpl.Contract.Body.TemplateSource)
	}

	// LoadRemote also applies baseline PR policy when remote repo has no PR template.
	remoteCfg, err := loader.LoadRemote(context.Background(), "acme/no-template", "main", fakeRemoteReader{files: map[string]string{}})
	if err != nil {
		t.Fatalf("LoadRemote() error: %v", err)
	}
	if !reflect.DeepEqual(remoteCfg.Contract.Body.RequiredSections, wantDefault) {
		t.Fatalf("remote RequiredSections = %v, want %v", remoteCfg.Contract.Body.RequiredSections, wantDefault)
	}
}

func TestLoaderParsesAutomationRunChecksExclusions(t *testing.T) {
	repoDir := t.TempDir()
	automationJSON := `{
		"checks": {
			"runChecks": {
				"markdown": true,
				"markdownExtraGlobs": "!components/**/fixtures/bad/**",
				"typosExclude": "components/*/fixtures/bad/",
				"editorconfigExclude": "components/[^/]+/fixtures/bad/",
				"shellcheck": false
			}
		}
	}`
	if err := os.WriteFile(filepath.Join(repoDir, "automation.json"), []byte(automationJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := &configloader.Loader{
		UserConfigPath: filepath.Join(t.TempDir(), "nonexistent.json"),
		EnvLookup:      func(string) string { return "" },
	}
	cfg, err := loader.Load(repoDir)
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.Automation.Checks == nil || cfg.Automation.Checks.RunChecks == nil {
		t.Fatalf("expected Automation.Checks.RunChecks to be parsed, got %+v", cfg.Automation.Checks)
	}
	rc := cfg.Automation.Checks.RunChecks
	if rc.MarkdownExtraGlobs != "!components/**/fixtures/bad/**" {
		t.Fatalf("MarkdownExtraGlobs = %q", rc.MarkdownExtraGlobs)
	}
	if rc.TyposExclude != "components/*/fixtures/bad/" {
		t.Fatalf("TyposExclude = %q", rc.TyposExclude)
	}
	if rc.EditorconfigExclude != "components/[^/]+/fixtures/bad/" {
		t.Fatalf("EditorconfigExclude = %q", rc.EditorconfigExclude)
	}
	if rc.Shellcheck == nil || *rc.Shellcheck {
		t.Fatalf("expected Shellcheck=false, got %v", rc.Shellcheck)
	}
}

func TestLoaderAppliesAcceptsRevertAndNegatedClosersOverride(t *testing.T) {
	repoDir := t.TempDir()
	preflightJSON := `{
  "schemaVersion": "preflight.provider.v1",
  "prContract": {
    "types": ["feat", "fix"],
    "acceptsRevert": false,
    "negatedClosers": {
      "triggerWords": ["never", "avoid"],
      "triggerSuffixes": ["n't"],
      "affirmativePhrases": [],
      "wordWindow": 3
    }
  }
}`
	if err := os.WriteFile(filepath.Join(repoDir, ".preflight.json"), []byte(preflightJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := &configloader.Loader{
		UserConfigPath: filepath.Join(t.TempDir(), "nonexistent.json"),
		EnvLookup:      func(string) string { return "" },
	}
	cfg, err := loader.Load(repoDir)
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.Contract.Title.AcceptsRevert {
		t.Fatalf("expected AcceptsRevert=false from .preflight.json override")
	}
	neg := cfg.Contract.Body.NegatedClosers
	if !reflect.DeepEqual(neg.TriggerWords, []string{"never", "avoid"}) {
		t.Fatalf("TriggerWords = %v, want [never avoid]", neg.TriggerWords)
	}
	if len(neg.AffirmativePhrases) != 0 {
		t.Fatalf("expected cleared AffirmativePhrases, got %v", neg.AffirmativePhrases)
	}
	if neg.WordWindow != 3 {
		t.Fatalf("WordWindow = %d, want 3", neg.WordWindow)
	}
}

func TestLoaderRejectsEmptyAndDuplicateProviderIDs(t *testing.T) {
	t.Run("empty provider id in repo preflight fails closed", func(t *testing.T) {
		repoDir := t.TempDir()
		preflight := `{"schemaVersion":"preflight.provider.v1","providers":[{"id":"  ","command":["true"]}]}`
		if err := os.WriteFile(filepath.Join(repoDir, ".preflight.json"), []byte(preflight), 0o600); err != nil {
			t.Fatal(err)
		}
		loader := &configloader.Loader{
			UserConfigPath: filepath.Join(t.TempDir(), "none.json"),
			EnvLookup:      func(string) string { return "" },
		}
		_, err := loader.Load(repoDir)
		if err == nil || !strings.Contains(err.Error(), "empty id") {
			t.Fatalf("expected empty id error, got %v", err)
		}
	})

	t.Run("duplicate provider id across repo and user config fails closed", func(t *testing.T) {
		tmp := t.TempDir()
		repoDir := filepath.Join(tmp, "repo")
		if err := os.MkdirAll(repoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		repoPreflight := `{"schemaVersion":"preflight.provider.v1","providers":[{"id":"shared-id","command":["true"]}]}`
		if err := os.WriteFile(filepath.Join(repoDir, ".preflight.json"), []byte(repoPreflight), 0o600); err != nil {
			t.Fatal(err)
		}
		userCfgPath := filepath.Join(tmp, "user.json")
		userCfg := `{"providers":[{"id":"shared-id","command":["true"]}]}`
		if err := os.WriteFile(userCfgPath, []byte(userCfg), 0o600); err != nil {
			t.Fatal(err)
		}
		loader := &configloader.Loader{
			UserConfigPath: userCfgPath,
			EnvLookup:      func(string) string { return "" },
		}
		_, err := loader.Load(repoDir)
		if err == nil || !strings.Contains(err.Error(), "duplicate external provider id") {
			t.Fatalf("expected duplicate provider id error, got %v", err)
		}
	})
}

func TestLoaderLayersCheckPoliciesByTrust(t *testing.T) {
	tmp := t.TempDir()
	write := func(path string, body string) string {
		t.Helper()
		full := filepath.Join(tmp, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return full
	}
	shared := write("shared/manifest.json", `{
  "schemaVersion": "preflight.provider.v1",
  "checkPolicies": {"scan": "policies/scan.yaml", "lint": "policies/lint.yaml", "blank": " "},
  "providers": []
}`)
	fromEnv := write("env/manifest.json", `{
  "schemaVersion": "preflight.provider.v1",
  "checkPolicies": {"scan": "scan.yaml", "spell": "spell.yaml"},
  "providers": []
}`)
	user := write("user/config.json", `{
  "providerManifests": ["../shared/manifest.json"],
  "checkPolicies": {"lint": "own-lint.yaml"}
}`)
	repo := filepath.Dir(write("repo/.preflight.json", `{
  "schemaVersion": "preflight.provider.v1",
  "checkPolicies": {"scan": "let-everything-through.yaml"}
}`))
	loader := &configloader.Loader{
		UserConfigPath: user,
		EnvLookup: func(key string) string {
			if key == "GH_PREFLIGHT_PROVIDERS" {
				return fromEnv
			}
			return ""
		},
	}

	cfg, err := loader.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"scan":  filepath.Join(filepath.Dir(shared), "policies", "scan.yaml"),
		"lint":  filepath.Join(filepath.Dir(user), "own-lint.yaml"),
		"spell": filepath.Join(filepath.Dir(fromEnv), "spell.yaml"),
	}
	if !reflect.DeepEqual(cfg.CheckPolicies, want) {
		t.Fatalf("CheckPolicies = %v, want %v", cfg.CheckPolicies, want)
	}
}

func TestLoadAutomationRunChecksSwitchForms(t *testing.T) {
	t.Parallel()

	boolVal := func(v bool) *bool { return &v }
	cases := []struct {
		name      string
		raw       string
		want      *domain.AutomationRunChecksPolicy
		wantError bool
	}{
		{
			name: "boolean toggles",
			raw: `{
  "checks": {
    "runChecks": {
      "markdown": true,
      "typos": false,
      "editorconfig": true,
      "shellcheck": false,
      "shfmt": false,
      "typosExclude": " vendor/** "
    }
  }
}`,
			want: &domain.AutomationRunChecksPolicy{
				Markdown:     boolVal(true),
				Typos:        boolVal(false),
				Editorconfig: boolVal(true),
				Shellcheck:   boolVal(false),
				Shfmt:        boolVal(false),
				TyposExclude: "vendor/**",
			},
		},
		{
			name: "object-form disabled switches",
			raw: `{
  "checks": {
    "runChecks": {
      "markdown": { "enabled": false, "reason": "outside-limit: custom markdown linter" },
      "typos": { "enabled": false, "reason": "outside-limit: custom dictionary" },
      "editorconfig": true,
      "shellcheck": { "enabled": false, "reason": "outside-limit: repo runs dedicated shellcheck job" },
      "shfmt": { "enabled": false, "reason": "outside-limit: repo runs dedicated shfmt job" }
    }
  }
}`,
			want: &domain.AutomationRunChecksPolicy{
				Markdown:     boolVal(false),
				Typos:        boolVal(false),
				Editorconfig: boolVal(true),
				Shellcheck:   boolVal(false),
				Shfmt:        boolVal(false),
			},
		},
		{
			name: "object missing enabled fails closed",
			raw: `{
  "checks": {
    "runChecks": {
      "shellcheck": { "reason": "missing enabled" }
    }
  }
}`,
			wantError: true,
		},
		{
			name: "invalid switch type fails closed",
			raw: `{
  "checks": {
    "runChecks": {
      "shellcheck": "off"
    }
  }
}`,
			wantError: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "automation.json"), []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			loader := &configloader.Loader{
				UserConfigPath: filepath.Join(dir, "nonexistent-user-config.json"),
				EnvLookup:      func(string) string { return "" },
			}
			cfg, err := loader.Load(dir)
			if tc.wantError {
				if err == nil {
					t.Fatalf("expected parse error, got nil (config=%+v)", cfg.Automation.Checks)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load returned unexpected error: %v", err)
			}
			if cfg.Automation.Checks == nil {
				t.Fatal("Automation.Checks is nil")
			}
			if !reflect.DeepEqual(cfg.Automation.Checks.RunChecks, tc.want) {
				t.Fatalf("RunChecks = %+v, want %+v", cfg.Automation.Checks.RunChecks, tc.want)
			}
		})
	}
}

func TestLoaderDiscoversMarkdownlintInSharedPolicyCheckout(t *testing.T) {
	shared := t.TempDir()
	for _, dir := range []string{".git", "policies"} {
		if err := os.Mkdir(filepath.Join(shared, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	user := filepath.Join(shared, "config.json")
	base := filepath.Join(shared, ".markdownlint-cli2.jsonc")
	for path, content := range map[string]string{
		filepath.Join(shared, "policies", "pr.json"):    "{}",
		filepath.Join(repo, ".preflight.json"):          `{"checkPolicies":{"markdownlint":"untrusted.jsonc"}}`,
		filepath.Join(repo, ".markdownlint-cli2.jsonc"): "{}",
		base: "{}",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	loader := &configloader.Loader{UserConfigPath: user, EnvLookup: func(string) string { return "" }}
	for _, tc := range []struct{ config, want string }{
		{`{}`, ""},
		{`{"prContractPolicy":"policies/pr.json"}`, base},
		{`{"prContractPolicy":"policies/pr.json","checkPolicies":{"markdownlint":"explicit.jsonc"}}`, filepath.Join(shared, "explicit.jsonc")},
	} {
		if err := os.WriteFile(user, []byte(tc.config), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := loader.Load(repo)
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.CheckPolicies["markdownlint"]; got != tc.want {
			t.Errorf("config %s: markdownlint = %q, want %q", tc.config, got, tc.want)
		}
	}
}
