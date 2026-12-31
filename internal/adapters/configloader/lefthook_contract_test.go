package configloader

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestLefthookRemotesRunOnlyTheHooksTheyName(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), "lefthook.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Remotes []struct {
			GitURL  string   `yaml:"git_url"`
			Configs []string `yaml:"configs"`
		} `yaml:"remotes"`
	}
	if err := yaml.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	filesOnly := false
	for _, remote := range config.Remotes {
		if len(remote.Configs) == 0 {
			t.Errorf("%s names no config, so Lefthook would run its own hooks", remote.GitURL)
		}
		if strings.HasSuffix(remote.GitURL, "/ci-workflows") {
			filesOnly = slices.Equal(remote.Configs, []string{".lefthook/no-hooks.yml"})
		}
	}
	if !filesOnly {
		t.Error("ci-workflows is read for its files only, so its config must be .lefthook/no-hooks.yml")
	}
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no folder above the test holds go.mod")
		}
		dir = parent
	}
}
