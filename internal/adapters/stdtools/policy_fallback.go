package stdtools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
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

func validatePolicyFile(checkID, policy string) []domain.Diagnostic {
	info, err := os.Stat(policy)
	if err == nil && !info.IsDir() {
		return nil
	}
	detail := fmt.Sprintf("%v", err)
	if err == nil {
		detail = fmt.Sprintf("%s is a directory", policy)
	}
	return []domain.Diagnostic{{
		CheckID:     checkID,
		Severity:    domain.SeverityError,
		Message:     fmt.Sprintf("failed to read %s policy: %s", checkID, detail),
		Remediation: fmt.Sprintf("Verify the checkPolicies.%s path points to an existing file.", checkID),
	}}
}
