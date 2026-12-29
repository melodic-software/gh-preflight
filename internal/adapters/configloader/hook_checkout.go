package configloader

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	hookCheckoutsPath     = "info/lefthook-remotes"
	hookCheckoutMaxAge    = 24 * time.Hour
	hookRefreshTimeout    = 10 * time.Second
	hookRefreshWaitDelay  = 200 * time.Millisecond
	branchRefPrefix       = "refs/heads/"
	remoteHeadPath        = "refs/remotes/origin/HEAD"
	remoteHeadPrefix      = "ref: refs/remotes/origin/"
	worktreeGitdirPrefix  = "gitdir:"
	worktreeCommonDirFile = "commondir"
)

var (
	// Why: this decides whose code runs, so an address that Git and a lenient parser could read differently must not match.
	hostedRepositoryRegex = regexp.MustCompile(`^(?:https://|ssh://git@|git@)([a-z0-9.-]+)[/:]([a-z0-9._-]+/[a-z0-9._-]+?)(?:\.git)?/?$`)

	originRegex      = regexp.MustCompile(`(?m)^\[remote "origin"\]([^\[]*)`)
	originURLRegex   = regexp.MustCompile(`(?m)^[ \t]*url[ \t]*=[ \t]*(\S+)`)
	originFetchRegex = regexp.MustCompile(`(?m)^[ \t]*fetch[ \t]*=[ \t]*\+?([^:\s]+):`)
)

type gitOrigin struct {
	URL      string
	FetchRef string
}

func (l *Loader) preferHookCheckout(repoRoot string, manifestPath string) string {
	if repoRoot == "" {
		return manifestPath
	}
	home, err := resolveEnclosingRepoRoot(filepath.Dir(manifestPath))
	if err != nil {
		return manifestPath
	}
	relative, err := filepath.Rel(home, manifestPath)
	if err != nil {
		return manifestPath
	}
	branch := readDefaultBranch(home)
	checkout := findHookCheckout(repoRoot, gitOrigin{URL: readOrigin(home).URL, FetchRef: branchRefPrefix + branch})
	if branch == "" || checkout == "" {
		return manifestPath
	}
	if l.RefreshNotes != nil {
		if err := refreshIfOld(checkout, branch, l.programInstalledAt()); err != nil {
			_, _ = fmt.Fprintf(l.RefreshNotes, "gh-preflight: the shared rules in %s are more than a day old, or older than this gh-preflight, and could not be fetched: %v\n", checkout, err)
		}
	}
	fetched := filepath.Join(checkout, relative)
	if info, err := os.Stat(fetched); err != nil || !info.Mode().IsRegular() {
		return manifestPath
	}
	return fetched
}

func findHookCheckout(repoRoot string, want gitOrigin) string {
	if want.URL == "" {
		return ""
	}
	parent := filepath.Join(commonGitDir(repoRoot), filepath.FromSlash(hookCheckoutsPath))
	entries, err := os.ReadDir(parent)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		checkout := filepath.Join(parent, entry.Name())
		origin := readOrigin(checkout)
		if origin.FetchRef == want.FetchRef && isSameHostedRepository(want.URL, origin.URL) {
			return checkout
		}
	}
	return ""
}

func isSameHostedRepository(first string, second string) bool {
	repository := hostedRepository(first)
	return repository != "" && repository == hostedRepository(second)
}

func hostedRepository(url string) string {
	match := hostedRepositoryRegex.FindStringSubmatch(strings.ToLower(url))
	if match == nil {
		return ""
	}
	return match[1] + "/" + match[2]
}

// Why: a new gh-preflight can need rules that an earlier fetch did not bring.
func (l *Loader) programInstalledAt() time.Time {
	info, err := os.Stat(l.ProgramPath)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

func refreshIfOld(checkout string, branch string, programInstalledAt time.Time) error {
	record := filepath.Join(checkout, ".git", "FETCH_HEAD")
	info, statErr := os.Stat(record)
	if statErr == nil && time.Since(info.ModTime()) <= hookCheckoutMaxAge && !info.ModTime().Before(programInstalledAt) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), hookRefreshTimeout)
	defer cancel()
	for _, args := range [][]string{
		{"fetch", "--quiet", "--depth", "1", "origin", branchRefPrefix + branch},
		{"checkout", "--quiet", "FETCH_HEAD"},
	} {
		if err := runGit(ctx, checkout, args); err != nil {
			if statErr == nil {
				// Why: Git empties FETCH_HEAD before a fetch, and its time tells Lefthook and this check when to fetch.
				_ = os.Chtimes(record, info.ModTime(), info.ModTime())
			}
			return err
		}
	}
	return nil
}

func runGit(ctx context.Context, checkout string, args []string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = checkout
	cmd.WaitDelay = hookRefreshWaitDelay
	cmd.Env = append(environmentWithoutRepository(), "GIT_TERMINAL_PROMPT=0")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(output)))
	}
	return nil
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

func readDefaultBranch(root string) string {
	raw, err := os.ReadFile(filepath.Join(commonGitDir(root), filepath.FromSlash(remoteHeadPath)))
	if err != nil {
		return ""
	}
	branch, isBranch := strings.CutPrefix(strings.TrimSpace(string(raw)), remoteHeadPrefix)
	if !isBranch {
		return ""
	}
	return branch
}

func readOrigin(root string) gitOrigin {
	raw, err := os.ReadFile(filepath.Join(commonGitDir(root), "config"))
	if err != nil {
		return gitOrigin{}
	}
	section := originRegex.Find(raw)
	return gitOrigin{URL: firstGroup(originURLRegex, section), FetchRef: firstGroup(originFetchRegex, section)}
}

func firstGroup(pattern *regexp.Regexp, text []byte) string {
	match := pattern.FindSubmatch(text)
	if match == nil {
		return ""
	}
	return string(match[1])
}

func commonGitDir(root string) string {
	gitDir := filepath.Join(root, ".git")
	raw, err := os.ReadFile(gitDir)
	if err != nil {
		return gitDir
	}
	target, isWorktree := strings.CutPrefix(strings.TrimSpace(string(raw)), worktreeGitdirPrefix)
	if !isWorktree {
		return gitDir
	}
	gitDir = resolveRelativePath(root, strings.TrimSpace(target))
	common, err := os.ReadFile(filepath.Join(gitDir, worktreeCommonDirFile))
	if err != nil {
		return gitDir
	}
	return resolveRelativePath(gitDir, strings.TrimSpace(string(common)))
}
