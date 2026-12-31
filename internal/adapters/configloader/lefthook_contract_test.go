package configloader

import (
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestLefthookRemotesRunOnlyTheHooksTheyName(t *testing.T) {
	raw, err := os.ReadFile("../../../lefthook.yml")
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
