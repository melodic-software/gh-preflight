package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const yamllintStub = `#!/bin/sh
for file do :; done
if grep -q unclosed "$file"; then
  echo "$file:1:11: [error] syntax error: expected ',' or ']' (syntax)"
  exit 1
fi
`

func TestCheckChangedLintsAChangeOfOnlyAWinGetFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub requires POSIX")
	}
	for name, tc := range map[string]struct {
		content      string
		wantExit     int
		wantStatus   domain.CheckStatus
		wantFindings int
	}{
		"valid":   {"properties: {}\n", domain.ExitOK, domain.StatusPassed, 0},
		"invalid": {"unclosed: [\n", domain.ExitFindings, domain.StatusFailed, 1},
	} {
		t.Run(name, func(t *testing.T) {
			clone, bin, policies := cloneOfTopic(t), t.TempDir(), t.TempDir()
			writeFile(t, filepath.Join(bin, domain.YamllintCheckID), yamllintStub, 0o700)
			writeFile(t, filepath.Join(policies, domain.YamllintConfigFile), "extends: default\n", 0o600)
			writeFile(t, filepath.Join(clone, "setup.winget"), tc.content, 0o600)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

			got := runRoot(t, clone, map[string]string{domain.StandardsDirEnv: policies},
				"check", "--changed", "--base", "topic", "--only", domain.YamllintCheckID, "--json")
			var summary domain.RunSummary
			if err := json.Unmarshal([]byte(got.stdout), &summary); err != nil || len(summary.Results) != 1 {
				t.Fatalf("got %+v (%v), want one result", got, err)
			}
			result := summary.Results[0]
			if got.code != tc.wantExit || summary.FileCount != 1 || result.MatchedFiles != 1 ||
				result.Status != tc.wantStatus || len(result.Diagnostics) != tc.wantFindings {
				t.Errorf("got exit code %d and %+v, want exit code %d and %s with %d findings in one file",
					got.code, summary, tc.wantExit, tc.wantStatus, tc.wantFindings)
			}
		})
	}
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}
