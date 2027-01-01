package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	rulesURL     = "https://github.com/example/rules"
	fakeProvider = "fake-provider"
	echoesInput  = "echoes its input"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case configloader.RefreshCommand:
			main()
		case fakeProvider:
			runFakeProvider(os.Args[2])
		}
	}
	os.Exit(m.Run())
}

func runFakeProvider(outcome string) {
	switch outcome {
	case "passes":
		fmt.Println(`{"schemaVersion":"preflight.provider.v1","diagnostics":[]}`)
		os.Exit(0)
	case "crashes":
		fmt.Fprintln(os.Stderr, "Missing standards dependency")
		os.Exit(2)
	case echoesInput:
		input, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		runFakeProvider(string(input))
	default:
		fmt.Printf(`{"schemaVersion":"preflight.provider.v1","diagnostics":[{"checkId":"shared-rule","severity":"error","message":%q}]}`+"\n", outcome)
		os.Exit(1)
	}
}

type outdatedRules struct {
	repo       string
	checkout   string
	configHome string
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}

func newOutdatedRules(t *testing.T, oldOutcome string, newOutcome string) outdatedRules {
	t.Helper()
	root := t.TempDir()
	rules := filepath.Join(root, "rules")
	fixture := outdatedRules{repo: filepath.Join(root, "repo"), configHome: filepath.Join(root, "config")}
	fixture.checkout = filepath.Join(fixture.repo, ".git", "info", "lefthook-remotes", "rules-main")
	write := func(path string, content string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	publish := func(outcome string) {
		program, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := json.Marshal(map[string]any{
			"schemaVersion": "preflight.provider.v1",
			"providers": []map[string]any{{
				"id": "shared-rule", "matchGlobs": []string{"**/*"}, "command": []string{program, fakeProvider, outcome},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(rules, "manifest.json"), string(manifest))
		gitIn(t, rules, "add", ".")
		gitIn(t, rules, "commit", "--quiet", "--message", outcome)
	}

	write(filepath.Join(root, "gitconfig"), fmt.Sprintf(
		"[user]\n\tname = Test\n\temail = test@example.com\n[init]\n\tdefaultBranch = main\n[url \"file:///%s\"]\n\tinsteadOf = %s\n",
		strings.TrimPrefix(filepath.ToSlash(rules), "/"), rulesURL,
	))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, dir := range []string{rules, filepath.Join(fixture.repo, "docs")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, rules, "init", "--quiet")
	publish(oldOutcome)
	gitIn(t, root, "clone", "--quiet", rulesURL, "configured")
	write(filepath.Join(fixture.configHome, "gh-preflight", "config.json"), fmt.Sprintf(`{"providerManifests":[%q]}`, filepath.Join(root, "configured", "manifest.json")))

	gitIn(t, fixture.repo, "init", "--quiet")
	write(filepath.Join(fixture.repo, "docs", "notes.md"), "notes\n")
	gitIn(t, fixture.repo, "add", ".")
	gitIn(t, fixture.repo, "commit", "--quiet", "--message", "notes")
	if err := os.MkdirAll(filepath.Dir(fixture.checkout), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, fixture.repo, "clone", "--quiet", "--depth", "1", "--branch", "main", rulesURL, fixture.checkout)
	record := filepath.Join(fixture.checkout, ".git", "FETCH_HEAD")
	write(record, "")
	anHourAgo := time.Now().Add(-time.Hour)
	if err := os.Chtimes(record, anHourAgo, anHourAgo); err != nil {
		t.Fatal(err)
	}
	publish(newOutcome)
	return fixture
}

func (f outdatedRules) check(t *testing.T) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"check", "-C", f.repo, "--only", "shared-rule", "--json"}, cliEnv{
		workDir: f.repo, stdin: strings.NewReader(""), stdout: &out, stderr: &errOut,
		envLookup: func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return f.configHome
			}
			return ""
		},
	})
	return code, out.String(), errOut.String()
}

func TestCheckFailsOnlyByCurrentRules(t *testing.T) {
	for _, tc := range []struct{ name, oldOutcome, newOutcome, wantFinding string }{
		{name: "a rule that is gone", oldOutcome: "old finding", newOutcome: "passes"},
		{name: "a dependency that the old rules lack", oldOutcome: "crashes", newOutcome: "passes"},
		{name: "a mistake", oldOutcome: "old finding", newOutcome: "new finding", wantFinding: "new finding"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := newOutdatedRules(t, tc.oldOutcome, tc.newOutcome).check(t)
			want := domain.ExitOK
			if tc.wantFinding != "" {
				want = domain.ExitFindings
			}
			if code != want || strings.Contains(out, "old finding") || !strings.Contains(out, tc.wantFinding) {
				t.Errorf("exit = %d, want %d; stdout=%s stderr=%s", code, want, out, errOut)
			}
		})
	}
}

func TestPassingCheckRefreshesTheRulesForTheNextOne(t *testing.T) {
	fixture := newOutdatedRules(t, "passes", "new finding")
	if code, out, errOut := fixture.check(t); code != domain.ExitOK || errOut != "" {
		t.Fatalf("exit = %d, want %d without a message; stdout=%s stderr=%s", code, domain.ExitOK, out, errOut)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		manifest, err := os.ReadFile(filepath.Join(fixture.checkout, "manifest.json"))
		fetchHead, fetchErr := os.ReadFile(filepath.Join(fixture.checkout, ".git", "FETCH_HEAD"))
		if err == nil && bytes.Contains(manifest, []byte("new finding")) && fetchErr == nil && len(bytes.TrimSpace(fetchHead)) > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the background refresh did not finish: manifest=%s (err=%v) FETCH_HEAD=%q (err=%v)", manifest, err, fetchHead, fetchErr)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
