package configloader_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
)

const (
	rulesURL     = "https://github.com/example/rules"
	manifestFile = "providers/manifest.json"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func rulesClone(checkID string, url string) map[string]string {
	return map[string]string{
		".git/config": fmt.Sprintf(
			"[core]\n\tbare = false\n[remote \"origin\"]\n\turl = %s\n\tfetch = +refs/heads/main:refs/remotes/origin/main\n[branch \"main\"]\n",
			url,
		),
		".git/refs/remotes/origin/HEAD": "ref: refs/remotes/origin/main\n",
		".git/FETCH_HEAD":               "",
		manifestFile: fmt.Sprintf(`{
  "schemaVersion": "preflight.provider.v1",
  "checkPolicies": { "typos": "../typos.toml" },
  "providers": [{ "id": %q, "matchGlobs": ["**/*"], "command": ["true"] }]
}`, checkID),
	}
}

type hookFixture struct {
	repo       string
	configured string
	checkouts  string
	loader     *configloader.Loader
}

func newHookFixture(t *testing.T) hookFixture {
	t.Helper()
	root := t.TempDir()
	fixture := hookFixture{
		repo:       filepath.Join(root, "repo"),
		configured: filepath.Join(root, "rules"),
	}
	fixture.checkouts = filepath.Join(fixture.repo, ".git", "info", "lefthook-remotes")
	writeFiles(t, fixture.repo, map[string]string{".git/config": ""})
	writeFiles(t, fixture.configured, rulesClone("from-clone", "git@github.com:example/rules.git"))
	writeFiles(t, fixture.configured, map[string]string{
		".git/config": "[remote \"origin\"]\n\turl = git@github.com:example/rules.git\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n",
	})
	config := filepath.Join(root, "config.json")
	writeFiles(t, root, map[string]string{
		"config.json": fmt.Sprintf(`{"providerManifests":[%q]}`, filepath.Join(fixture.configured, manifestFile)),
	})
	fixture.loader = &configloader.Loader{UserConfigPath: config, EnvLookup: func(string) string { return "" }}
	return fixture
}

type loadedRules struct {
	CheckID       string
	ProviderDir   string
	TyposPolicy   string
	ConfiguredDir string
}

func (f hookFixture) load(t *testing.T, repo string) loadedRules {
	t.Helper()
	cfg, err := f.loader.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.ExternalProviders) != 1 {
		t.Fatalf("providers = %+v, want one", cfg.ExternalProviders)
	}
	provider := cfg.ExternalProviders[0]
	return loadedRules{provider.ID, provider.ProviderDir, cfg.CheckPolicies["typos"], provider.ConfiguredDir}
}

func (f hookFixture) fromHookCheckout(checkout string) loadedRules {
	return loadedRules{
		CheckID:       "from-hook-checkout",
		ProviderDir:   filepath.Join(checkout, "providers"),
		TyposPolicy:   filepath.Join(checkout, "typos.toml"),
		ConfiguredDir: filepath.Join(f.configured, "providers"),
	}
}

func TestLoaderReadsTheManifestThatTheHooksFetched(t *testing.T) {
	fixture := newHookFixture(t)
	fetched := filepath.Join(fixture.checkouts, "rules-main")
	writeFiles(t, fetched, rulesClone("from-hook-checkout", rulesURL))
	if got, want := fixture.load(t, fixture.repo), fixture.fromHookCheckout(fetched); got != want {
		t.Errorf("rules = %+v, want %+v", got, want)
	}

	worktree := filepath.Join(t.TempDir(), "worktree")
	gitDir := filepath.Join(fixture.repo, ".git", "worktrees", "worktree")
	writeFiles(t, worktree, map[string]string{".git": "gitdir: " + gitDir + "\n"})
	writeFiles(t, gitDir, map[string]string{"commondir": "../..\n"})
	if got, want := fixture.load(t, worktree), fixture.fromHookCheckout(fetched); got != want {
		t.Errorf("rules = %+v, want %+v", got, want)
	}
}

func TestLoaderKeepsTheConfiguredManifest(t *testing.T) {
	otherRef := rulesClone("old", rulesURL)
	otherRef[".git/config"] = strings.ReplaceAll(otherRef[".git/config"], "main", "old")
	for name, checkouts := range map[string]map[string]map[string]string{
		"no checkout":               {},
		"another repository":        {"rules-main": rulesClone("other", "https://github.com/example/other")},
		"a misleading user part":    {"rules-main": rulesClone("other", "https://evil.example?@github.com/example/rules")},
		"a misleading fragment":     {"rules-main": rulesClone("other", "https://evil.example#@github.com/example/rules")},
		"no host":                   {"rules-main": rulesClone("other", "file:///example/rules")},
		"another ref":               {"rules-old": otherRef},
		"checkout without the file": {"rules-main": {".git/config": rulesClone("", rulesURL)[".git/config"]}},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newHookFixture(t)
			for folder, files := range checkouts {
				writeFiles(t, filepath.Join(fixture.checkouts, folder), files)
			}
			want := loadedRules{
				CheckID:     "from-clone",
				ProviderDir: filepath.Join(fixture.configured, "providers"),
				TyposPolicy: filepath.Join(fixture.configured, "typos.toml"),
			}
			if got := fixture.load(t, fixture.repo); got != want {
				t.Errorf("rules = %+v, want %+v", got, want)
			}
		})
	}
}

func TestLoaderPrefersTheDefaultBranchAmongCheckouts(t *testing.T) {
	fixture := newHookFixture(t)
	otherRef := rulesClone("old", rulesURL)
	otherRef[".git/config"] = strings.ReplaceAll(otherRef[".git/config"], "main", "old")
	fetched := filepath.Join(fixture.checkouts, "rules-main")
	writeFiles(t, filepath.Join(fixture.checkouts, "rules-a-leftover"), otherRef)
	writeFiles(t, fetched, rulesClone("from-hook-checkout", rulesURL))
	if got, want := fixture.load(t, fixture.repo), fixture.fromHookCheckout(fetched); got != want {
		t.Errorf("rules = %+v, want %+v", got, want)
	}
}

func TestLoaderFetchesAnOldHookCheckout(t *testing.T) {
	const fetchAndCheckout = "fetch --quiet --depth 1 origin refs/heads/main\ncheckout --quiet FETCH_HEAD\n"
	for _, tc := range []struct {
		name       string
		age        time.Duration
		programAge time.Duration
		mayRefresh bool
		gitExit    int
		wantCalls  string
		wantNote   string
	}{
		{name: "old", age: 25 * time.Hour, programAge: 48 * time.Hour, mayRefresh: true, wantCalls: fetchAndCheckout},
		{name: "recent", age: time.Hour, programAge: 48 * time.Hour, mayRefresh: true},
		{name: "older than the program", age: time.Hour, programAge: time.Minute, mayRefresh: true, wantCalls: fetchAndCheckout},
		{name: "a command that must not start programs", age: 25 * time.Hour},
		{
			name: "offline", age: 25 * time.Hour, programAge: 48 * time.Hour, mayRefresh: true, gitExit: 1,
			wantCalls: "fetch --quiet --depth 1 origin refs/heads/main\n",
			wantNote:  "more than a day old, or older than this gh-preflight, and could not be fetched: git fetch: exit status 1: no network",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newHookFixture(t)
			fetched := filepath.Join(fixture.checkouts, "rules-main")
			writeFiles(t, fetched, rulesClone("from-hook-checkout", rulesURL))
			record := filepath.Join(fetched, ".git", "FETCH_HEAD")
			then := time.Now().Add(-tc.age).Truncate(time.Second)
			if err := os.Chtimes(record, then, then); err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			calls := filepath.Join(bin, "calls")
			script := fmt.Sprintf(
				"#!/bin/sh\n[ -z \"$GIT_DIR\" ] && [ \"$PWD\" = '%s' ] || exit 9\necho \"$*\" >>'%s'\n: >.git/FETCH_HEAD\n[ %d = 0 ] || echo 'no network'\nexit %d\n",
				fetched, calls, tc.gitExit, tc.gitExit,
			)
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			t.Setenv("GIT_DIR", filepath.Join(fixture.repo, ".git"))

			fixture.loader.ProgramPath = filepath.Join(bin, "gh-preflight")
			writeFiles(t, bin, map[string]string{"gh-preflight": ""})
			installed := time.Now().Add(-tc.programAge)
			if err := os.Chtimes(fixture.loader.ProgramPath, installed, installed); err != nil {
				t.Fatal(err)
			}

			var notes strings.Builder
			if tc.mayRefresh {
				fixture.loader.RefreshNotes = &notes
			}
			if got, want := fixture.load(t, fixture.repo), fixture.fromHookCheckout(fetched); got != want {
				t.Errorf("rules = %+v, want %+v", got, want)
			}
			raw, err := os.ReadFile(calls)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if string(raw) != tc.wantCalls {
				t.Errorf("git calls = %q, want %q", raw, tc.wantCalls)
			}
			if got := notes.String(); (tc.wantNote == "") != (got == "") || !strings.Contains(got, tc.wantNote) {
				t.Errorf("notes = %q, want %q", got, tc.wantNote)
			}
			info, err := os.Stat(record)
			if err != nil {
				t.Fatal(err)
			}
			if tc.gitExit != 0 && !info.ModTime().Equal(then) {
				t.Errorf("a failed fetch must leave the checkout old, but its time is %v", info.ModTime())
			}
		})
	}
}

func TestLoaderDoesNotWaitForAProcessThatOutlivesGit(t *testing.T) {
	fixture := newHookFixture(t)
	fetched := filepath.Join(fixture.checkouts, "rules-main")
	writeFiles(t, fetched, rulesClone("from-hook-checkout", rulesURL))
	then := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(filepath.Join(fetched, ".git", "FETCH_HEAD"), then, then); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nsleep 5 &\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	fixture.loader.RefreshNotes = &strings.Builder{}
	started := time.Now()
	fixture.load(t, fixture.repo)
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Errorf("the load took %v", elapsed)
	}
}
