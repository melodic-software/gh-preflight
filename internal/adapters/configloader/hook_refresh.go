package configloader

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const RefreshCommand = "refresh-rules"

const (
	remoteBranchRefPrefix   = "refs/remotes/origin/"
	rulesLockFile           = "gh-preflight-rules.lock"
	refreshLockFile         = "gh-preflight-refresh.lock"
	backgroundRefreshPause  = time.Minute
	fetchTimeout            = 20 * time.Second
	fetchWaitDelay          = 200 * time.Millisecond
	refreshTimeout          = 40 * time.Second
	holdTimeout             = 5 * time.Second
	abandonedLockAge        = time.Minute
	lastFetchedMinuteLayout = "2006-01-02 15:04"
)

type HookCheckouts struct {
	Loader      *Loader
	ProgramPath string
}

func NewHookCheckouts(loader *Loader) *HookCheckouts {
	program, err := os.Executable()
	if err != nil {
		program = ""
	}
	return &HookCheckouts{Loader: loader, ProgramPath: program}
}

func (h *HookCheckouts) Hold(ctx context.Context, repoRoot string) (string, func()) {
	checkouts := h.find(repoRoot)
	if len(checkouts) == 0 {
		return "", func() {}
	}
	ctx, cancel := context.WithTimeout(ctx, holdTimeout)
	defer cancel()
	release, err := waitForLock(ctx, checkouts[0].lockPath(rulesLockFile), lockShared)
	if err != nil {
		// Why: without the lock a check can at worst read mixed rules, and that must not stop a push.
		release = func() {}
	}
	return versionOf(checkouts), release
}

func (h *HookCheckouts) Refresh(ctx context.Context, repoRoot string) (string, error) {
	checkouts := h.find(repoRoot)
	for _, checkout := range checkouts {
		if err := checkout.refresh(ctx); err != nil {
			return "", err
		}
	}
	return versionOf(checkouts), nil
}

func (h *HookCheckouts) RefreshInBackground(repoRoot string) error {
	for _, checkout := range h.find(repoRoot) {
		if time.Since(checkout.lastFetched()) < backgroundRefreshPause {
			continue
		}
		cmd := exec.Command(h.ProgramPath, RefreshCommand, string(checkout))
		// Why: Windows cannot delete a folder in which a process runs, and the push hook deletes its worktree.
		cmd.Dir = os.TempDir()
		cmd.Env = environmentWithoutRepository()
		cmd.SysProcAttr = detachedProcess()
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("start the refresh of the shared rules in %s: %w", checkout, err)
		}
		if err := cmd.Process.Release(); err != nil {
			return fmt.Errorf("leave the refresh of the shared rules in %s: %w", checkout, err)
		}
	}
	return nil
}

func (h *HookCheckouts) find(repoRoot string) []hookCheckout {
	root, err := resolveEnclosingRepoRoot(repoRoot)
	if err != nil {
		return nil
	}
	userCfg, configPath, err := h.Loader.parseUserConfig()
	if err != nil {
		return nil
	}
	var found []hookCheckout
	for _, manifestPath := range userCfg.ProviderManifests {
		folder, _ := hookCheckoutOf(root, resolveRelativePath(filepath.Dir(configPath), manifestPath))
		if checkout := hookCheckout(folder); folder != "" && !slices.Contains(found, checkout) {
			found = append(found, checkout)
		}
	}
	return found
}

func RefreshHookCheckout(ctx context.Context, folder string) error {
	parent := filepath.ToSlash(filepath.Dir(filepath.Clean(folder)))
	if !strings.HasSuffix(parent, "/"+hookCheckoutsPath) {
		return fmt.Errorf("%s is not a folder in %s", folder, hookCheckoutsPath)
	}
	return hookCheckout(folder).refresh(ctx)
}

type hookCheckout string

func versionOf(checkouts []hookCheckout) string {
	versions := make([]string, 0, len(checkouts))
	for _, checkout := range checkouts {
		versions = append(versions, string(checkout)+"@"+checkout.commit())
	}
	return strings.Join(versions, "\n")
}

func (c hookCheckout) gitPath(name string) string {
	return filepath.Join(string(c), ".git", filepath.FromSlash(name))
}

func (c hookCheckout) lockPath(name string) string {
	return filepath.Join(string(c), "..", "..", name)
}

func (c hookCheckout) commit() string {
	head := readTrimmed(c.gitPath("HEAD"))
	if ref, isBranch := strings.CutPrefix(head, "ref: "); isBranch {
		return readTrimmed(c.gitPath(ref))
	}
	return head
}

func (c hookCheckout) lastFetched() time.Time {
	for _, name := range []string{"FETCH_HEAD", "HEAD"} {
		if info, err := os.Stat(c.gitPath(name)); err == nil {
			return info.ModTime()
		}
	}
	return time.Time{}
}

func (c hookCheckout) refresh(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	lastFetched := c.lastFetched()
	if err := c.fetchAndSwitch(ctx); err != nil {
		return fmt.Errorf("the shared rules in %s were last fetched at %s and could not be fetched now: %w", c, lastFetched.Format(lastFetchedMinuteLayout), err)
	}
	return nil
}

func (c hookCheckout) fetchAndSwitch(ctx context.Context) error {
	branch, isBranch := strings.CutPrefix(readOrigin(string(c)).FetchRef, branchRefPrefix)
	if !isBranch {
		return errors.New("its origin names no branch")
	}
	release, err := waitForLock(ctx, c.lockPath(refreshLockFile), lockExclusive)
	if err != nil {
		return err
	}
	defer release()
	tracked := remoteBranchRefPrefix + branch
	c.removeGitLocks(tracked, abandonedLockAge)
	fetched, err := c.fetch(ctx, branch, tracked)
	if err != nil {
		return err
	}
	if fetched != c.commit() {
		if err := c.switchTo(ctx, fetched); err != nil {
			return err
		}
	}
	// Why: Lefthook reads this time to decide when to fetch, so it changes only with the files.
	return os.WriteFile(c.gitPath("FETCH_HEAD"), []byte(fetched+"\n"), 0o600)
}

func (c hookCheckout) fetch(ctx context.Context, branch string, tracked string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	refspec := "+" + branchRefPrefix + branch + ":" + tracked
	if _, err := c.git(ctx, "fetch", "--quiet", "--no-write-fetch-head", "--depth", "1", "origin", refspec); err != nil {
		if ctx.Err() != nil {
			c.removeGitLocks(tracked, 0)
		}
		return "", err
	}
	return c.git(ctx, "rev-parse", "--verify", tracked)
}

func (c hookCheckout) switchTo(ctx context.Context, commit string) error {
	release, err := waitForLock(ctx, c.lockPath(rulesLockFile), lockExclusive)
	if err != nil {
		return err
	}
	defer release()
	// Why: a stop in the middle would leave a mix of two versions, so this step has no time limit.
	_, err = c.git(context.WithoutCancel(ctx), "reset", "--quiet", "--hard", commit)
	return err
}

// Why: Git leaves these files when it is killed, and then refuses every later fetch.
func (c hookCheckout) removeGitLocks(tracked string, minAge time.Duration) {
	for _, name := range []string{"index.lock", "shallow.lock", "HEAD.lock", tracked + ".lock"} {
		if info, err := os.Stat(c.gitPath(name)); err == nil && time.Since(info.ModTime()) > minAge {
			_ = os.Remove(c.gitPath(name))
		}
	}
}

func (c hookCheckout) git(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = string(c)
	cmd.WaitDelay = fetchWaitDelay
	cmd.Env = append(environmentWithoutRepository(), "GIT_TERMINAL_PROMPT=0")
	output, err := cmd.CombinedOutput()
	// Why: Git ended well when only a process that it left behind keeps the output open.
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(output)))
	}
	return strings.TrimSpace(string(output)), nil
}

func environmentWithoutRepository() []string {
	// Why: a Git hook sets these for the repository being pushed, so Git would fetch into that one.
	repositoryVariables := []string{
		"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_DIR", "GIT_INDEX_FILE",
		"GIT_NAMESPACE", "GIT_OBJECT_DIRECTORY", "GIT_PREFIX", "GIT_SHALLOW_FILE", "GIT_WORK_TREE",
	}
	return slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(repositoryVariables, name)
	})
}

func readTrimmed(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}
