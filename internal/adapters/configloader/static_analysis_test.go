package configloader_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
)

func TestStaticAnalysisSwitches(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"yamllint", "tombi", "hadolint"} {
		for _, tc := range []struct {
			name, tool, run string
			enabled         bool
		}{
			{"tool disabled", `{"enabled":false,"reason":"custom job"}`, "null", false},
			{"run disabled", `{"enabled":true}`, "false", false},
			{"run enabled", `{"enabled":false}`, "true", true},
			{"object switch", `{"mode":"enforcing"}`, `{"enabled":false,"reason":"custom job"}`, false},
		} {
			t.Run(id+"/"+tc.name, func(t *testing.T) {
				raw := `{"checks":{"staticAnalysis":{"tools":{"` + id + `":` + tc.tool + `}},"runChecks":{"` + id + `":` + tc.run + `}}}`
				cfg, err := configloader.ParseAutomationJSON([]byte(raw), "automation.json")
				if err != nil {
					t.Fatal(err)
				}
				got := cfg.Checks.StaticAnalysisTool(id)
				if got.Enabled == nil || *got.Enabled != tc.enabled {
					t.Fatalf("switch = %+v, want enabled %t", got, tc.enabled)
				}
			})
		}
	}
	for _, raw := range []string{
		`{"checks":{"staticAnalysis":{"tools":{"tombi":{"enabled":"no"}}}}}`,
		`{"checks":{"runChecks":{"yamllint":{"reason":"no enabled flag"}}}}`,
		`{"checks":{"runChecks":{"hadolint":"off"}}}`,
	} {
		if _, err := configloader.ParseAutomationJSON([]byte(raw), "automation.json"); err == nil {
			t.Errorf("accepted malformed switch in %s", raw)
		}
	}
}

func TestStaticAnalysisModesAndExclusions(t *testing.T) {
	t.Parallel()
	raw := `{"checks":{"staticAnalysis":{"mode":"advisory","tools":{
		"yamllint":{"mode":"enforcing","exclude":[{"glob":"templates/**","rule":"syntax","reason":"template"}]},
		"tombi":{"mode":"advisory"}
	}},"runChecks":{"tombiMode":"enforcing"}}}`
	cfg, err := configloader.ParseAutomationJSON([]byte(raw), "automation.json")
	if err != nil {
		t.Fatal(err)
	}
	yaml := cfg.Checks.StaticAnalysisTool("yamllint")
	if yaml.Mode != "enforcing" || len(yaml.Exclude) != 1 || yaml.Exclude[0].Glob != "templates/**" || yaml.Exclude[0].Rule != "syntax" {
		t.Fatalf("yamllint settings = %+v", yaml)
	}
	if cfg.Checks.StaticAnalysisTool("hadolint").Mode != "advisory" || cfg.Checks.StaticAnalysisTool("tombi").Mode != "enforcing" {
		t.Fatalf("wrong mode precedence in %+v", cfg.Checks)
	}
}

func TestSharedLintPolicies(t *testing.T) {
	t.Parallel()
	repo, shared, envDir := t.TempDir(), t.TempDir(), t.TempDir()
	user := filepath.Join(shared, "user.json")
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{repo, shared, envDir} {
		write(dir, ".yamllint.yaml", "extends: default")
		write(dir, ".hadolint.yaml", "ignored: []")
	}
	write(repo, ".preflight.json", `{"checkPolicies":{"yamllint":".yamllint.yaml","hadolint":".hadolint.yaml"}}`)
	write(shared, "pr.json", "{}")
	for _, tc := range []struct {
		name, config, env, yaml, docker string
	}{
		{"repository alone", "{}", "", "", ""},
		{"policy checkout", `{"prContractPolicy":"pr.json"}`, "", filepath.Join(shared, ".yamllint.yaml"), filepath.Join(shared, ".hadolint.yaml")},
		{"standards directory", `{"prContractPolicy":"pr.json"}`, envDir, filepath.Join(envDir, ".yamllint.yaml"), filepath.Join(envDir, ".hadolint.yaml")},
		{"explicit policy", `{"checkPolicies":{"yamllint":"custom.yaml"}}`, envDir, filepath.Join(shared, "custom.yaml"), filepath.Join(envDir, ".hadolint.yaml")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(shared, "user.json", tc.config)
			loader := &configloader.Loader{UserConfigPath: user, EnvLookup: func(key string) string {
				if key == "STANDARDS_DIR" {
					return tc.env
				}
				return ""
			}}
			cfg, err := loader.Load(repo)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.CheckPolicies["yamllint"] != tc.yaml || cfg.CheckPolicies["hadolint"] != tc.docker {
				t.Errorf("checkPolicies = %v, want yamllint %q and hadolint %q", cfg.CheckPolicies, tc.yaml, tc.docker)
			}
		})
	}
}
