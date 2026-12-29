package configloader

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	hookCheckoutsPath     = "info/lefthook-remotes"
	hookCheckoutMaxAge    = 24 * time.Hour
	hookRefreshTimeout    = 30 * time.Second
	worktreeGitdirPrefix  = "gitdir:"
	worktreeCommonDirFile = "commondir"
)

var originURLRegex = regexp.MustCompile(`(?m)^\[remote "origin"\][^\[]*?^[ \t]*url[ \t]*=[ \t]*(\S+)`)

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
	checkout := findHookCheckout(repoRoot, readOriginURL(home))
	if checkout == "" {
		return manifestPath
	}
	if l.RefreshHookCheckout && isStale(checkout) {
		refreshHookCheckouts(repoRoot)
	}
	fetched := filepath.Join(checkout, relative)
	if info, err := os.Stat(fetched); err != nil || !info.Mode().IsRegular() {
		return manifestPath
	}
	return fetched
}

func findHookCheckout(repoRoot string, originURL string) string {
	if originURL == "" {
		return ""
	}
	parent := filepath.Join(commonGitDir(repoRoot), filepath.FromSlash(hookCheckoutsPath))
	entries, err := os.ReadDir(parent)
	if err != nil {
		return ""
	}
	found := ""
	for _, entry := range entries {
		checkout := filepath.Join(parent, entry.Name())
		if !domain.RepoSlugsMatch(originURL, readOriginURL(checkout)) {
			continue
		}
		if found != "" {
			return ""
		}
		found = checkout
	}
	return found
}

func isStale(checkout string) bool {
	info, err := os.Stat(filepath.Join(checkout, ".git", "FETCH_HEAD"))
	return err != nil || time.Since(info.ModTime()) > hookCheckoutMaxAge
}

func refreshHookCheckouts(repoRoot string) {
	ctx, cancel := context.WithTimeout(context.Background(), hookRefreshTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "lefthook", "install")
	cmd.Dir = repoRoot
	_ = cmd.Run()
}

func readOriginURL(root string) string {
	raw, err := os.ReadFile(filepath.Join(commonGitDir(root), "config"))
	if err != nil {
		return ""
	}
	match := originURLRegex.FindSubmatch(raw)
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
