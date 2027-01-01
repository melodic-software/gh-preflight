package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func configWithPolicy(t *testing.T, policy string) (configHome string) {
	t.Helper()
	configHome = t.TempDir()
	dir := filepath.Join(configHome, "gh-preflight")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"config.json": `{"prContractPolicy":"policy.json","issueBodyContract":"contract.json"}`,
		"policy.json": policy,
		"contract.json": `{
			"sections": {"goal": {"heading": "Goal", "requiredFrom": "filing"}},
			"types": {"task": {"sections": ["goal"]}}
		}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return configHome
}

func TestThePolicyNamesTheRefusedWordsOfPullRequestsAndIssues(t *testing.T) {
	const body = `"body":{"requiredSections":["Goal"]}`
	for name, tc := range map[string]struct {
		policy, text string
		want         int
	}{
		"listed word":               {`{"refusedWords":["Pending"],` + body + `}`, "**PENDING**.", domain.ExitFindings},
		"word that is not listed":   {`{"refusedWords":["Pending"],` + body + `}`, "N/A", domain.ExitOK},
		"policy without such words": {`{` + body + `}`, "N/A", domain.ExitOK},
	} {
		env := map[string]string{"XDG_CONFIG_HOME": configWithPolicy(t, tc.policy)}
		text := "## Goal\n\n" + tc.text + "\n"
		for command, args := range map[string][]string{
			"pr":    {"pr", "--title", "feat: demo", "--body", "Closes #1\n\n" + text},
			"issue": {"issue", "validate", "--type", "task", "--title", "Show it", "--body", text},
		} {
			t.Run(command+", "+name, func(t *testing.T) {
				if got := runRoot(t, t.TempDir(), env, args...); got.code != tc.want {
					t.Errorf("got %+v, want exit code %d", got, tc.want)
				}
			})
		}
	}
}
