package domain

import (
	"regexp"
	"strings"
)

func MatchGlobs(files []string, patterns []string) []string {
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, pat := range patterns {
		if re, err := CompileGlob(pat); err == nil {
			compiled = append(compiled, re)
		}
	}
	var matched []string
	for _, f := range files {
		norm := normalizeSlashPath(f)
		for _, re := range compiled {
			if re.MatchString(norm) {
				matched = append(matched, norm)
				break
			}
		}
	}
	return matched
}

func CompileGlob(pattern string) (*regexp.Regexp, error) {
	rest := normalizeSlashPath(strings.TrimSpace(pattern))
	expression := "^"
	for rest != "" {
		part, length := globPrefixExpression(rest)
		expression += part
		rest = rest[length:]
	}
	return regexp.Compile(expression + "$")
}

func globPrefixExpression(glob string) (expression string, length int) {
	switch {
	case strings.HasPrefix(glob, "**/"):
		return "(?:.*/)?", 3
	case strings.HasPrefix(glob, "**"):
		return ".*", 2
	case glob[0] == '*':
		return "[^/]*", 1
	case glob[0] == '?':
		return "[^/]", 1
	}
	if end := strings.IndexByte(glob, '}'); glob[0] == '{' && end > 0 {
		alternatives := regexp.QuoteMeta(glob[1:end])
		return "(?:" + strings.ReplaceAll(alternatives, ",", "|") + ")", end + 1
	}
	return regexp.QuoteMeta(glob[:1]), 1
}

func normalizeSlashPath(raw string) string {
	return strings.ReplaceAll(raw, `\`, "/")
}
