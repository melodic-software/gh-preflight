package configloader

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	hookCheckoutsPath     = "info/lefthook-remotes"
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

func preferHookCheckout(repoRoot string, manifestPath string) string {
	checkout, relative := hookCheckoutOf(repoRoot, manifestPath)
	if checkout == "" {
		return manifestPath
	}
	fetched := filepath.Join(checkout, relative)
	if info, err := os.Stat(fetched); err != nil || !info.Mode().IsRegular() {
		return manifestPath
	}
	return fetched
}

func hookCheckoutOf(repoRoot string, manifestPath string) (checkout string, relative string) {
	if repoRoot == "" {
		return "", ""
	}
	home, err := resolveEnclosingRepoRoot(filepath.Dir(manifestPath))
	if err != nil {
		return "", ""
	}
	relative, err = filepath.Rel(home, manifestPath)
	if err != nil {
		return "", ""
	}
	branch := readDefaultBranch(home)
	if branch == "" {
		return "", ""
	}
	return findHookCheckout(repoRoot, gitOrigin{URL: readOrigin(home).URL, FetchRef: branchRefPrefix + branch}), relative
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
