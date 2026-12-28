package stdtools

import (
	"os"
	"path/filepath"
	"strings"
)

// findRepoFile returns the first candidate that exists as a non-directory under repoRoot, or empty.
func findRepoFile(repoRoot string, candidates []string) string {
	for _, candidate := range candidates {
		full := filepath.Join(repoRoot, filepath.FromSlash(candidate))
		if info, err := os.Stat(full); err == nil && !info.IsDir() {
			return full
		}
	}
	return ""
}

// resolveFallbackPolicy returns the shared policy file to pass to a tool, or empty when
// the repository commits its own config file, which wins, or no policy is configured.
func resolveFallbackPolicy(repoRoot string, repoCandidates []string, policyPath string) string {
	if findRepoFile(repoRoot, repoCandidates) != "" {
		return ""
	}
	return strings.TrimSpace(policyPath)
}
