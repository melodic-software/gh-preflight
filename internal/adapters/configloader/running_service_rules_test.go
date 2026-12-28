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

func TestRunningServiceRulesComeOnlyFromUserConfig(t *testing.T) {
	const complete = `{"runningServiceRules": {
  "address": "https://service.example/token",
  "file": "service.json",
  "schemaRepository": "acme/rules",
  "schemaPath": "schemas/service.schema.json"
}}`
	load := func(t *testing.T, userConfig string, repoConfig string) (domain.PreflightConfig, error) {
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

	t.Run("user config sets them", func(t *testing.T) {
		cfg, err := load(t, complete, `{}`)
		if err != nil {
			t.Fatal(err)
		}
		want := &domain.RunningServiceRules{
			Address:          "https://service.example/token",
			File:             "service.json",
			SchemaRepository: "acme/rules",
			SchemaPath:       "schemas/service.schema.json",
		}
		if !reflect.DeepEqual(cfg.RunningServiceRules, want) {
			t.Fatalf("RunningServiceRules = %+v, want %+v", cfg.RunningServiceRules, want)
		}
	})

	t.Run("a repository cannot set them", func(t *testing.T) {
		cfg, err := load(t, `{}`, complete)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.RunningServiceRules != nil {
			t.Fatalf("RunningServiceRules = %+v, want none", cfg.RunningServiceRules)
		}
	})

	t.Run("the file matches a changed path however it is written", func(t *testing.T) {
		cfg, err := load(t, strings.Replace(complete, `"service.json"`, `"./service.json"`, 1), `{}`)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.RunningServiceRules.File != "service.json" {
			t.Fatalf("File = %q, want service.json", cfg.RunningServiceRules.File)
		}
	})

	t.Run("an incomplete block is refused", func(t *testing.T) {
		_, err := load(t, strings.Replace(complete, "schemaPath", "schema", 1), `{}`)
		if err == nil || !strings.Contains(err.Error(), "needs schemaPath") {
			t.Fatalf("Load() error = %v, want it to name the missing key", err)
		}
	})
}
