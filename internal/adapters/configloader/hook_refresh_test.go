package configloader_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
)

type rulesFixture struct {
	hookFixture
	rules     string
	checkout  string
	checkouts *configloader.HookCheckouts
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func newRulesFixture(t *testing.T) rulesFixture {
	t.Helper()
	fixture := rulesFixture{hookFixture: newHookFixture(t), rules: filepath.Join(t.TempDir(), "rules")}
	gitConfig := filepath.Join(t.TempDir(), "gitconfig")
	writeFiles(t, filepath.Dir(gitConfig), map[string]string{"gitconfig": fmt.Sprintf(
		"[user]\n\tname = Test\n\temail = test@example.com\n[init]\n\tdefaultBranch = main\n[url \"file://%s\"]\n\tinsteadOf = %s\n",
		"/"+strings.TrimPrefix(filepath.ToSlash(fixture.rules), "/"), rulesURL,
	)})
	t.Setenv("GIT_CONFIG_GLOBAL", gitConfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	if err := os.MkdirAll(fixture.rules, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, fixture.rules, "init", "--quiet")
	fixture.publish(t, "old")
	fixture.checkout = filepath.Join(fixture.hookFixture.checkouts, "rules-main")
	if err := os.MkdirAll(fixture.hookFixture.checkouts, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, fixture.repo, "clone", "--quiet", "--depth", "1", "--branch", "main", rulesURL, fixture.checkout)
	git(t, fixture.checkout, "fetch", "--quiet", "--depth", "1", "origin", "main")
	git(t, fixture.checkout, "checkout", "--quiet", "FETCH_HEAD")
	yesterday := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(filepath.Join(fixture.checkout, ".git", "FETCH_HEAD"), yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	fixture.checkouts = &configloader.HookCheckouts{Loader: fixture.loader}
	return fixture
}

func (f rulesFixture) publish(t *testing.T, version string) {
	t.Helper()
	writeFiles(t, f.rules, map[string]string{"version": version})
	git(t, f.rules, "add", ".")
	git(t, f.rules, "commit", "--quiet", "--message", version)
}

func (f rulesFixture) assertVersion(t *testing.T, want string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.checkout, "version"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != want {
		t.Errorf("rules in the checkout = %q, want %q", raw, want)
	}
}

func (f rulesFixture) fetchedAt(t *testing.T) time.Time {
	t.Helper()
	info, err := os.Stat(filepath.Join(f.checkout, ".git", "FETCH_HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}

func TestRefreshBringsTheCurrentRules(t *testing.T) {
	fixture := newRulesFixture(t)
	before, release := fixture.checkouts.Hold(t.Context(), fixture.repo)
	release()
	unchanged, err := fixture.checkouts.Refresh(t.Context(), fixture.repo)
	if err != nil || before == "" || unchanged != before {
		t.Fatalf("refresh of current rules = %q, %v, want %q", unchanged, err, before)
	}

	fixture.publish(t, "new")
	t.Setenv("GIT_DIR", filepath.Join(fixture.repo, ".git"))
	after, err := fixture.checkouts.Refresh(t.Context(), fixture.repo)
	if err != nil || after == before {
		t.Fatalf("refresh of old rules = %q, %v, want another version", after, err)
	}
	fixture.assertVersion(t, "new")
	if age := time.Since(fixture.fetchedAt(t)); age > time.Hour {
		t.Errorf("Lefthook would fetch again, because the last fetch looks %v old", age)
	}
}

func TestRefreshKeepsTheRulesWhenTheRemoteIsUnreachable(t *testing.T) {
	fixture := newRulesFixture(t)
	then := fixture.fetchedAt(t)
	if err := os.Rename(fixture.rules, fixture.rules+"-gone"); err != nil {
		t.Fatal(err)
	}
	_, err := fixture.checkouts.Refresh(t.Context(), fixture.repo)
	if want := "were last fetched at " + then.Format("2006-01-02 15:04") + " and could not be fetched now: git fetch"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error = %v, want %q", err, want)
	}
	fixture.assertVersion(t, "old")
	if !fixture.fetchedAt(t).Equal(then) {
		t.Errorf("a failed fetch must leave the checkout old, but its time is %v", fixture.fetchedAt(t))
	}
}

func TestRefreshWaitsForARunningCheck(t *testing.T) {
	fixture := newRulesFixture(t)
	then := fixture.fetchedAt(t)
	_, releaseFirst := fixture.checkouts.Hold(t.Context(), fixture.repo)
	_, releaseSecond := fixture.checkouts.Hold(t.Context(), fixture.repo)
	fixture.publish(t, "new")
	releaseFirst()

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err := fixture.checkouts.Refresh(ctx, fixture.repo); err == nil {
		t.Error("the refresh did not wait for the second of two checks that ran at the same time")
	}
	fixture.assertVersion(t, "old")
	if !fixture.fetchedAt(t).Equal(then) {
		t.Errorf("Lefthook would not fetch again, although the files were not switched: %v", fixture.fetchedAt(t))
	}

	time.AfterFunc(100*time.Millisecond, releaseSecond)
	if _, err := fixture.checkouts.Refresh(t.Context(), fixture.repo); err != nil {
		t.Fatal(err)
	}
	fixture.assertVersion(t, "new")
}

func TestCheckWaitsWhileTheRulesAreSwitched(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for git is a shell script")
	}
	fixture := newRulesFixture(t)
	fixture.publish(t, "new")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	switching := filepath.Join(bin, "switching")
	script := fmt.Appendf(nil, "#!/bin/sh\nif [ \"$1\" = reset ]; then : >'%s'; sleep 1; fi\nexec '%s' \"$@\"\n", switching, realGit)
	if err := os.WriteFile(filepath.Join(bin, "git"), script, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	refreshed := make(chan error, 1)
	go func() {
		_, err := fixture.checkouts.Refresh(t.Context(), fixture.repo)
		refreshed <- err
	}()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(switching); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the refresh did not reach the switch to the new rules")
		}
	}
	_, release := fixture.checkouts.Hold(t.Context(), fixture.repo)
	defer release()
	fixture.assertVersion(t, "new")
	if err := <-refreshed; err != nil {
		t.Error(err)
	}
}

func TestRefreshFinishesASwitchThatItsContextEndsDuring(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for git is a shell script")
	}
	fixture := newRulesFixture(t)
	fixture.publish(t, "new")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	switching := filepath.Join(bin, "switching")
	script := fmt.Appendf(nil, "#!/bin/sh\nif [ \"$1\" = reset ]; then : >'%s'; sleep 1; fi\nexec '%s' \"$@\"\n", switching, realGit)
	if err := os.WriteFile(filepath.Join(bin, "git"), script, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	refreshed := make(chan error, 1)
	go func() {
		_, err := fixture.checkouts.Refresh(ctx, fixture.repo)
		refreshed <- err
	}()
	waitForFile(t, switching)
	cancel()
	if err := <-refreshed; err != nil {
		t.Error(err)
	}
	fixture.assertVersion(t, "new")
}

func TestBackgroundRefreshRunsOutsideTheWorktree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for the program is a shell script")
	}
	fixture := newRulesFixture(t)
	bin := t.TempDir()
	started := filepath.Join(bin, "started")
	program := filepath.Join(bin, "program")
	script := fmt.Appendf(nil, "#!/bin/sh\npwd -P >'%s.part'\nmv '%s.part' '%s'\n", started, started, started)
	if err := os.WriteFile(program, script, 0o700); err != nil {
		t.Fatal(err)
	}
	worktree, err := filepath.EvalSymlinks(fixture.repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(worktree)
	fixture.checkouts.ProgramPath = program
	if err := fixture.checkouts.RefreshInBackground(worktree); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, started)
	raw, err := os.ReadFile(started)
	if err != nil {
		t.Fatal(err)
	}
	if dir := strings.TrimSpace(string(raw)); dir == worktree || strings.HasPrefix(dir, worktree+"/") {
		t.Errorf("the background refresh runs in %s, which keeps Windows from deleting the worktree", dir)
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not appear", path)
		}
	}
}

func TestRefreshRecoversFromAnAbandonedGitLock(t *testing.T) {
	fixture := newRulesFixture(t)
	fixture.publish(t, "new")
	lock := filepath.Join(fixture.checkout, ".git", "index.lock")
	writeFiles(t, filepath.Dir(lock), map[string]string{"index.lock": ""})
	if _, err := fixture.checkouts.Refresh(t.Context(), fixture.repo); err == nil {
		t.Error("the refresh ignored the lock of a running Git")
	}
	hourAgo := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, hourAgo, hourAgo); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.checkouts.Refresh(t.Context(), fixture.repo); err != nil {
		t.Fatal(err)
	}
	fixture.assertVersion(t, "new")
}

func TestRefreshCleansUpAfterAFetchThatItStops(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for git is a shell script")
	}
	fixture := newRulesFixture(t)
	fixture.publish(t, "new")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n: >.git/shallow.lock\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := fixture.checkouts.Refresh(ctx, fixture.repo); err == nil {
		t.Error("the refresh ignored the time limit")
	}
	t.Setenv("PATH", path)
	if _, err := fixture.checkouts.Refresh(t.Context(), fixture.repo); err != nil {
		t.Error(err)
	}
	fixture.assertVersion(t, "new")
}

func TestRefreshDoesNotWaitForAProcessThatOutlivesGit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for git is a shell script")
	}
	fixture := newRulesFixture(t)
	fixture.publish(t, "new")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), fmt.Appendf(nil, "#!/bin/sh\nsleep 5 &\nexec '%s' \"$@\"\n", realGit), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	started := time.Now()
	if _, err := fixture.checkouts.Refresh(t.Context(), fixture.repo); err != nil {
		t.Error(err)
	}
	fixture.assertVersion(t, "new")
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Errorf("the refresh took %v", elapsed)
	}
}

func TestRefreshHookCheckoutRefusesOtherFolders(t *testing.T) {
	fixture := newRulesFixture(t)
	writeFiles(t, fixture.rules, map[string]string{"version": "work in progress"})
	if err := configloader.RefreshHookCheckout(t.Context(), fixture.rules); err == nil || !strings.Contains(err.Error(), "is not a folder in info/lefthook-remotes") {
		t.Errorf("error = %v", err)
	}
}

func TestRepositoryWithoutAHookCheckoutHasNoRulesToRefresh(t *testing.T) {
	fixture := newHookFixture(t)
	checkouts := &configloader.HookCheckouts{Loader: fixture.loader, ProgramPath: "must-not-start"}
	version, release := checkouts.Hold(t.Context(), fixture.repo)
	release()
	if version != "" {
		t.Errorf("version = %q, want none", version)
	}
	if err := checkouts.RefreshInBackground(fixture.repo); err != nil {
		t.Error(err)
	}
}
