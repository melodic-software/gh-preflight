package configloader_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

const completeServiceRules = `{"runningServiceRules": {
  "address": "https://service.example/token",
  "file": "service.json",
  "schemaRepository": "acme/rules",
  "schemaPath": "schemas/service.schema.json"
}}`

func loadWithConfigs(t *testing.T, userConfig string, repoConfig string) (domain.PreflightConfig, error) {
	t.Helper()
	repo := t.TempDir()
	userConfigPath := filepath.Join(t.TempDir(), "config.json")
	for path, content := range map[string]string{
		userConfigPath:                         userConfig,
		filepath.Join(repo, ".preflight.json"): repoConfig,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	loader := &configloader.Loader{
		UserConfigPath: userConfigPath,
		EnvLookup:      func(string) string { return "" },
	}
	return loader.Load(repo)
}

func TestRunningServiceRulesComeOnlyFromUserConfig(t *testing.T) {
	want := &domain.RunningServiceRules{
		Address:          "https://service.example/token",
		File:             "service.json",
		SchemaRepository: "acme/rules",
		SchemaPath:       "schemas/service.schema.json",
	}
	for name, tc := range map[string]struct {
		userConfig string
		repoConfig string
		want       *domain.RunningServiceRules
	}{
		"user config sets them":                                 {completeServiceRules, `{}`, want},
		"a repository cannot set them":                          {`{}`, completeServiceRules, nil},
		"the file matches a changed path however it is written": {strings.Replace(completeServiceRules, `"service.json"`, `"./service.json"`, 1), `{}`, want},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := loadWithConfigs(t, tc.userConfig, tc.repoConfig)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(cfg.RunningServiceRules, tc.want) {
				t.Fatalf("RunningServiceRules = %+v, want %+v", cfg.RunningServiceRules, tc.want)
			}
		})
	}
}

func TestIncompleteRunningServiceRulesAreRefused(t *testing.T) {
	_, err := loadWithConfigs(t, strings.Replace(completeServiceRules, "schemaPath", "schema", 1), `{}`)
	if err == nil || !strings.Contains(err.Error(), "needs schemaPath") {
		t.Fatalf("Load() error = %v, want it to name the missing key", err)
	}
}
