package gitdiff

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	gitBinary = "git"

	// https://git-scm.com/docs/git-status#_porcelain_format_version_1
	statusPrefixLength = len("XY ")
	renamedOrCopied    = "RC"
)

const originPrefix = "origin/"

var defaultBaseCandidates = []string{
	"origin/main",
	"origin/master",
	"main",
	"master",
}

func errNoBase() error {
	return fmt.Errorf(`%w: this clone has none of origin/HEAD, %s
Fetch the default branch (replace <branch> with its name), then run this again:
  git fetch origin +refs/heads/<branch>:refs/remotes/origin/<branch>
  git remote set-head origin <branch>`, domain.ErrNoBase, strings.Join(defaultBaseCandidates, ", "))
}

func errBaseNotFound(candidates []string, branch string) error {
	return fmt.Errorf(`%w: this clone has no %s
If %[3]s is a branch of origin, fetch it, then run this again:
  git fetch origin +refs/heads/%[3]s:refs/remotes/origin/%[3]s`, domain.ErrNoBase, strings.Join(candidates, " or "), branch)
}

type GitChangeDetector struct{}

func NewGitChangeDetector() *GitChangeDetector {
	return &GitChangeDetector{}
}

func (d *GitChangeDetector) ChangedFiles(ctx context.Context, repoRoot string, baseRef string) ([]string, string, error) {
	resolvedBase, err := resolveBase(ctx, repoRoot, strings.TrimSpace(baseRef))
	if err != nil {
		return nil, "", err
	}

	seen := make(map[string]struct{})
	addPaths := func(paths []string) {
		for _, p := range paths {
			norm := normalizeRepoPath(p)
			if norm != "" {
				seen[norm] = struct{}{}
			}
		}
	}

	var worktreeFiles []string
	var worktreeErr error
	var worktreeRead sync.WaitGroup
	worktreeRead.Go(func() {
		worktreeFiles, worktreeErr = readWorktreeChanges(ctx, repoRoot)
	})
	branchFiles, branchErr := readBranchChanges(ctx, repoRoot, resolvedBase)
	worktreeRead.Wait()
	if err := cmp.Or(branchErr, worktreeErr); err != nil {
		return nil, resolvedBase, err
	}
	addPaths(branchFiles)
	addPaths(worktreeFiles)

	return sortedKeys(seen), resolvedBase, nil
}

func resolveBase(ctx context.Context, repoRoot string, named string) (string, error) {
	if named != "" {
		return resolveNamedBase(ctx, repoRoot, named)
	}
	detected := detectBaseRef(ctx, repoRoot)
	if detected == "" && refExists(ctx, repoRoot, "HEAD") {
		return "", errNoBase()
	}
	return detected, nil
}

func resolveNamedBase(ctx context.Context, repoRoot string, named string) (string, error) {
	branch := strings.TrimPrefix(named, originPrefix)
	candidates := slices.Compact([]string{named, originPrefix + branch})
	for _, candidate := range candidates {
		if refExists(ctx, repoRoot, candidate) {
			return candidate, nil
		}
	}
	if _, err := runGit(ctx, repoRoot, "rev-parse", "--git-dir"); err != nil {
		return "", fmt.Errorf("git rev-parse --git-dir: %w", err)
	}
	return "", errBaseNotFound(candidates, branch)
}

func readBranchChanges(ctx context.Context, repoRoot string, base string) ([]string, error) {
	if base == "" || !refExists(ctx, repoRoot, "HEAD") {
		return nil, nil
	}
	files, err := gitNullList(ctx, repoRoot, "diff", "--name-only", "-z", base+"...HEAD")
	if err != nil {
		return nil, fmt.Errorf("git diff %s...HEAD: %w", base, err)
	}
	return files, nil
}

func readWorktreeChanges(ctx context.Context, repoRoot string) ([]string, error) {
	entries, err := gitNullList(ctx, repoRoot, "--no-optional-locks", "status", "--porcelain", "--untracked-files=all", "-z")
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	var files []string
	for i := 0; i < len(entries); i++ {
		state, file := entries[i][:statusPrefixLength], entries[i][statusPrefixLength:]
		files = append(files, file)
		if strings.ContainsAny(state, renamedOrCopied) {
			i++
		}
	}
	return files, nil
}

func (d *GitChangeDetector) AllTrackedFiles(ctx context.Context, repoRoot string) ([]string, error) {
	files, err := gitNullList(ctx, repoRoot, "ls-files", "-z")
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	seen := make(map[string]struct{}, len(files))
	for _, f := range files {
		if norm := normalizeRepoPath(f); norm != "" {
			seen[norm] = struct{}{}
		}
	}
	return sortedKeys(seen), nil
}

func (d *GitChangeDetector) ResolveSlug(ctx context.Context, repoRoot string) (string, error) {
	out, err := runGit(ctx, repoRoot, "remote", "get-url", "origin")
	if err != nil {
		return "", fmt.Errorf("git remote get-url origin: %w", err)
	}
	host, slug, ok := domain.NormalizeRepoSlug(out)
	if !ok {
		return "", fmt.Errorf("unable to parse origin remote URL %q", strings.TrimSpace(out))
	}
	if host != "" && !strings.EqualFold(host, "github.com") {
		return host + "/" + slug, nil
	}
	return slug, nil
}

func detectBaseRef(ctx context.Context, repoRoot string) string {
	out, err := runGit(ctx, repoRoot, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
	if err == nil {
		trimmed := strings.TrimSpace(out)
		if trimmed != "" && refExists(ctx, repoRoot, trimmed) {
			return trimmed
		}
	}
	for _, candidate := range defaultBaseCandidates {
		if refExists(ctx, repoRoot, candidate) {
			return candidate
		}
	}
	return ""
}

func refExists(ctx context.Context, repoRoot string, ref string) bool {
	_, err := runGit(ctx, repoRoot, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return err == nil
}

func gitNullList(ctx context.Context, repoRoot string, args ...string) ([]string, error) {
	out, err := runGit(ctx, repoRoot, args...)
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	parts := strings.Split(out, "\x00")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			result = append(result, p)
		}
	}
	return result, nil
}

func runGit(ctx context.Context, repoRoot string, args ...string) (string, error) {
	fullArgs := append([]string{"-C", repoRoot}, args...)
	cmd := exec.CommandContext(ctx, gitBinary, fullArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return "", fmt.Errorf("%w: %s", err, detail)
		}
		return "", err
	}
	return stdout.String(), nil
}

func normalizeRepoPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	return filepath.ToSlash(trimmed)
}

func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
