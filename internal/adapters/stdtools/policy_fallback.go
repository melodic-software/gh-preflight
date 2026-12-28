package stdtools

import (
	"os"
	"path/filepath"
	"strings"
)

func findRepoFile(repoRoot string, candidates []string) string {
	for _, candidate := range candidates {
		full := filepath.Join(repoRoot, filepath.FromSlash(candidate))
		if info, err := os.Stat(full); err == nil && !info.IsDir() {
			return full
		}
	}
	return ""
}

func resolveFallbackPolicy(repoRoot string, repoCandidates []string, policyPath string) string {
	if findRepoFile(repoRoot, repoCandidates) != "" {
		return ""
	}
	return strings.TrimSpace(policyPath)
}
