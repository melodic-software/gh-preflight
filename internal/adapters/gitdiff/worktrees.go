package gitdiff

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const localWorktreeConcurrency = 4

type porcelainWorktree struct {
	Path     string
	HeadOID  string
	Branch   string
	Detached bool
	Bare     bool
	Prunable bool
}

// InspectLocalWorktrees discovers all local linked worktrees for repoRoot via
// `git worktree list --porcelain` (natively covering external worktree roots),
// collects read-only branch/dirty/ahead/behind status for each worktree, and
// computes local origin/HEAD freshness for repoRoot.
func (d *GitChangeDetector) InspectLocalWorktrees(ctx context.Context, repoRoot string) ([]domain.WorkspaceEntry, *domain.FreshnessStatus, error) {
	trimmedRoot := strings.TrimSpace(repoRoot)
	if trimmedRoot == "" {
		return nil, nil, nil
	}

	out, err := runReadOnlyGit(ctx, trimmedRoot, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, nil, fmt.Errorf("git worktree list --porcelain: %w", err)
	}

	rawWorktrees := parseWorktreePorcelain(out)
	repoSlug, _ := d.ResolveSlug(ctx, trimmedRoot)
	targetCanon := canonicalFSPath(trimmedRoot)

	var nonBare []porcelainWorktree
	for _, wt := range rawWorktrees {
		if wt.Bare || wt.Prunable || strings.TrimSpace(wt.Path) == "" {
			continue
		}
		nonBare = append(nonBare, wt)
	}

	entries := make([]domain.WorkspaceEntry, len(nonBare))
	workerCount := min(localWorktreeConcurrency, len(nonBare))
	if workerCount > 0 {
		jobs := make(chan int, len(nonBare))
		for i := range nonBare {
			jobs <- i
		}
		close(jobs)

		var wg sync.WaitGroup
		wg.Add(workerCount)
		for range workerCount {
			go func() {
				defer wg.Done()
				for idx := range jobs {
					entries[idx] = inspectOneWorktree(ctx, nonBare[idx], repoSlug, targetCanon)
				}
			}()
		}
		wg.Wait()
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].CurrentTarget != entries[j].CurrentTarget {
			return entries[i].CurrentTarget
		}
		return entries[i].Path < entries[j].Path
	})

	freshness := inspectLocalFreshness(ctx, trimmedRoot)
	return entries, freshness, nil
}

func inspectOneWorktree(ctx context.Context, wt porcelainWorktree, repoSlug string, targetCanon string) domain.WorkspaceEntry {
	canon := canonicalFSPath(wt.Path)
	isLinked := isLinkedWorktreeDir(wt.Path)
	entry := domain.WorkspaceEntry{
		Host:          "local",
		Path:          filepath.ToSlash(wt.Path),
		RepoSlug:      repoSlug,
		Branch:        wt.Branch,
		IsWorktree:    isLinked,
		IsDetached:    wt.Detached,
		CurrentTarget: targetCanon != "" && canon == targetCanon,
	}
	if entry.Branch == "" {
		if wt.Detached {
			entry.Branch = "(detached)"
		} else {
			entry.Branch = "(unknown)"
		}
	}

	statusOut, err := runReadOnlyGit(ctx, wt.Path, "status", "--porcelain=v2", "--branch", "--ignore-submodules=all")
	if err != nil {
		entry.Error = err.Error()
		return entry
	}
	applyPorcelainV2Status(&entry, statusOut)
	return entry
}

func inspectLocalFreshness(ctx context.Context, repoRoot string) *domain.FreshnessStatus {
	localHead, err := runReadOnlyGit(ctx, repoRoot, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return nil
	}
	status := &domain.FreshnessStatus{
		LocalHeadOID: strings.TrimSpace(localHead),
	}

	originRef := detectOriginDefaultRef(ctx, repoRoot)
	if originRef == "" {
		return status
	}
	status.DefaultBranch = strings.TrimPrefix(originRef, "origin/")
	if oid, oidErr := runReadOnlyGit(ctx, repoRoot, "rev-parse", "--verify", "--quiet", originRef+"^{commit}"); oidErr == nil {
		status.OriginHeadOID = strings.TrimSpace(oid)
	}
	if counts, countErr := runReadOnlyGit(ctx, repoRoot, "rev-list", "--left-right", "--count", originRef+"...HEAD"); countErr == nil {
		fields := strings.Fields(strings.TrimSpace(counts))
		if len(fields) == 2 {
			if behind, parseErr := strconv.Atoi(fields[0]); parseErr == nil {
				status.Behind = behind
			}
			if ahead, parseErr := strconv.Atoi(fields[1]); parseErr == nil {
				status.Ahead = ahead
			}
		}
	}
	return status
}

func detectOriginDefaultRef(ctx context.Context, repoRoot string) string {
	if out, err := runReadOnlyGit(ctx, repoRoot, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		trimmed := strings.TrimSpace(out)
		if trimmed != "" && readOnlyRefExists(ctx, repoRoot, trimmed) {
			return trimmed
		}
	}
	for _, candidate := range []string{"origin/main", "origin/master"} {
		if readOnlyRefExists(ctx, repoRoot, candidate) {
			return candidate
		}
	}
	return ""
}

func readOnlyRefExists(ctx context.Context, repoRoot string, ref string) bool {
	_, err := runReadOnlyGit(ctx, repoRoot, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return err == nil
}

func parseWorktreePorcelain(out string) []porcelainWorktree {
	var result []porcelainWorktree
	var current *porcelainWorktree

	flush := func() {
		if current != nil && current.Path != "" {
			result = append(result, *current)
		}
		current = nil
	}

	for _, rawLine := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			current = &porcelainWorktree{Path: strings.TrimSpace(strings.TrimPrefix(line, "worktree "))}
		case current == nil:
			continue
		case strings.HasPrefix(line, "HEAD "):
			current.HeadOID = strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			current.Branch = strings.TrimPrefix(ref, "refs/heads/")
		case line == "detached":
			current.Detached = true
		case line == "bare":
			current.Bare = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			current.Prunable = true
		}
	}
	flush()
	return result
}

func applyPorcelainV2Status(entry *domain.WorkspaceEntry, out string) {
	for _, rawLine := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if rawLine == "" {
			continue
		}
		switch {
		case strings.HasPrefix(rawLine, "# branch.head "):
			head := strings.TrimSpace(strings.TrimPrefix(rawLine, "# branch.head "))
			if head != "" {
				entry.Branch = head
				entry.IsDetached = head == "(detached)"
			}
		case strings.HasPrefix(rawLine, "# branch.upstream "):
			entry.Upstream = strings.TrimSpace(strings.TrimPrefix(rawLine, "# branch.upstream "))
		case strings.HasPrefix(rawLine, "# branch.ab "):
			fields := strings.Fields(strings.TrimPrefix(rawLine, "# branch.ab "))
			for _, f := range fields {
				if strings.HasPrefix(f, "+") {
					if n, err := strconv.Atoi(strings.TrimPrefix(f, "+")); err == nil {
						entry.Ahead = n
					}
				} else if strings.HasPrefix(f, "-") {
					if n, err := strconv.Atoi(strings.TrimPrefix(f, "-")); err == nil {
						entry.Behind = n
					}
				}
			}
		case !strings.HasPrefix(rawLine, "#"):
			entry.DirtyCount++
		}
	}
}

func isLinkedWorktreeDir(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, ".git"))
	if err != nil {
		return false
	}
	return !info.IsDir()
}

func canonicalFSPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return filepath.Clean(trimmed)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func runReadOnlyGit(ctx context.Context, repoRoot string, args ...string) (string, error) {
	fullArgs := append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-C", repoRoot}, args...)
	cmd := exec.CommandContext(ctx, gitBinary, fullArgs...)
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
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
