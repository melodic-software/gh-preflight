package domain

import (
	"regexp"
	"strings"
)

// MatchGlobs returns slash-normalized files matching at least one of the provided glob patterns.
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

// CompileGlob compiles a slash-delimited glob with *, **, ?, and {a,b} braces into a regexp.
func CompileGlob(pattern string) (*regexp.Regexp, error) {
	norm := normalizeSlashPath(strings.TrimSpace(pattern))
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(norm); {
		switch norm[i] {
		case '*':
			if i+1 < len(norm) && norm[i+1] == '*' {
				if i+2 < len(norm) && norm[i+2] == '/' {
					b.WriteString("(?:.*/)?")
					i += 3
					continue
				}
				b.WriteString(".*")
				i += 2
				continue
			}
			b.WriteString("[^/]*")
			i++
		case '?':
			b.WriteString("[^/]")
			i++
		case '{':
			closeIdx := strings.IndexByte(norm[i+1:], '}')
			if closeIdx == -1 {
				b.WriteString(`\{`)
				i++
				continue
			}
			inner := norm[i+1 : i+1+closeIdx]
			parts := strings.Split(inner, ",")
			b.WriteString("(?:")
			for pi, part := range parts {
				if pi > 0 {
					b.WriteByte('|')
				}
				b.WriteString(regexp.QuoteMeta(part))
			}
			b.WriteString(")")
			i += closeIdx + 2
		default:
			b.WriteString(regexp.QuoteMeta(string(norm[i])))
			i++
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

func normalizeSlashPath(raw string) string {
	return strings.ReplaceAll(raw, `\`, "/")
}
