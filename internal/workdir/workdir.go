package workdir

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateDir resolves dirArg relative to baseWorkDir and verifies it exists as a directory.
func ValidateDir(baseWorkDir string, dirArg string) (string, error) {
	trimmed := strings.TrimSpace(dirArg)
	if trimmed == "" {
		return "", fmt.Errorf("flag -C requires a non-empty directory path")
	}
	next := trimmed
	if !filepath.IsAbs(next) && baseWorkDir != "" {
		next = filepath.Join(baseWorkDir, next)
	}
	abs, err := filepath.Abs(next)
	if err != nil {
		return "", fmt.Errorf("cannot resolve -C directory %q: %w", dirArg, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("cannot change to %q: %w", dirArg, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("cannot change to %q: not a directory", dirArg)
	}
	return abs, nil
}

// ResolveFlag resolves a subcommand's `-C` or long directory flag (`--repo` / `--repo-dir`)
// against baseWorkDir. Passing both flags returns a conflict error.
func ResolveFlag(baseWorkDir string, chDir string, longDir string, longFlagName string) (string, error) {
	chDir = strings.TrimSpace(chDir)
	longDir = strings.TrimSpace(longDir)
	if chDir != "" && longDir != "" {
		return "", fmt.Errorf("pass at most one of -C or %s", longFlagName)
	}
	if chDir != "" {
		return ValidateDir(baseWorkDir, chDir)
	}
	if longDir == "" {
		return baseWorkDir, nil
	}
	if !filepath.IsAbs(longDir) && baseWorkDir != "" {
		return filepath.Join(baseWorkDir, longDir), nil
	}
	return longDir, nil
}

// ResolvePath resolves rawPath relative to baseDir when rawPath is not absolute.
func ResolvePath(baseDir string, rawPath string) string {
	if rawPath == "" || filepath.IsAbs(rawPath) || baseDir == "" {
		return rawPath
	}
	return filepath.Join(baseDir, rawPath)
}

// CanonicalPath returns an absolute, symlink-resolved, cleaned filesystem path
// suitable for trust comparisons.
func CanonicalPath(raw string) string {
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

// IsRepoTrusted reports whether repoRoot is explicitly trusted via trustRepoProviders
// or via a canonical-path match against trustedRepos.
func IsRepoTrusted(repoRoot string, trustRepoProviders bool, trustedRepos []string) bool {
	if trustRepoProviders {
		return true
	}
	targetRoot := CanonicalPath(repoRoot)
	if targetRoot == "" {
		return false
	}
	for _, allowed := range trustedRepos {
		if targetRoot == CanonicalPath(allowed) {
			return true
		}
	}
	return false
}
