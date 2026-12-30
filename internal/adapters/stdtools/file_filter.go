package stdtools

import (
	"path/filepath"
	"regexp"
	"slices"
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

func FilterExcludedGlobs(files []string, patterns []string) []string {
	excluded := compileExcludedGlobs(patterns)
	return slices.DeleteFunc(slices.Clone(files), func(file string) bool {
		return slices.ContainsFunc(excluded, func(re *regexp.Regexp) bool {
			return re.MatchString(filepath.ToSlash(file))
		})
	})
}

func compileExcludedGlobs(patterns []string) []*regexp.Regexp {
	var compiled []*regexp.Regexp
	for _, raw := range patterns {
		pattern := strings.TrimSpace(raw)
		if pattern == "" {
			continue
		}
		if strings.HasSuffix(pattern, "/") {
			pattern += "**"
		}
		if re, err := domain.CompileGlob(pattern); err == nil {
			compiled = append(compiled, re)
		}
	}
	return compiled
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
