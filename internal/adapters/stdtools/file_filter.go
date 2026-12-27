package stdtools

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const disabledByAutomationNote = "not-applicable: disabled by repository automation config"

func runChecksPolicy(repoCtx domain.RepoContext) *domain.AutomationRunChecksPolicy {
	if repoCtx.Checks == nil {
		return nil
	}
	return repoCtx.Checks.RunChecks
}

func isRunCheckDisabled(toggle *bool) bool {
	return toggle != nil && !*toggle
}

// FilterExcludedGlobs removes repo-relative file paths matching any exclusion glob pattern.
func FilterExcludedGlobs(files []string, patterns []string) []string {
	if len(files) == 0 || len(patterns) == 0 {
		return files
	}
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, raw := range patterns {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			continue
		}
		if strings.HasSuffix(pat, "/") {
			pat += "**"
		}
		if re, err := domain.CompileGlob(pat); err == nil {
			compiled = append(compiled, re)
		}
	}
	if len(compiled) == 0 {
		return files
	}
	kept := make([]string, 0, len(files))
	for _, f := range files {
		norm := filepath.ToSlash(f)
		excluded := false
		for _, re := range compiled {
			if re.MatchString(norm) {
				excluded = true
				break
			}
		}
		if !excluded {
			kept = append(kept, f)
		}
	}
	return kept
}

func parseNegatedGlobs(raw string) []string {
	var patterns []string
	for _, token := range strings.Fields(raw) {
		if strings.HasPrefix(token, "!") && len(token) > 1 {
			patterns = append(patterns, strings.TrimPrefix(token, "!"))
		}
	}
	return patterns
}

func filterExcludedRegex(files []string, rawPattern string) []string {
	pattern := strings.TrimSpace(rawPattern)
	if len(files) == 0 || pattern == "" {
		return files
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return files
	}
	kept := make([]string, 0, len(files))
	for _, f := range files {
		if !re.MatchString(filepath.ToSlash(f)) {
			kept = append(kept, f)
		}
	}
	return kept
}
