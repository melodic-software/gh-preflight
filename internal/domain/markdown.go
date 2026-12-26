package domain

import (
	"regexp"
	"strings"
)

var (
	fenceLinePattern    = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
	whitespaceOnlyRegex = regexp.MustCompile(`^\s*$`)
	trailingHashesRegex = regexp.MustCompile(`[ \t]+#+$`)
)

type activeFence struct {
	char   byte
	length int
}

// MaskNonRendered strips fenced code blocks, 4-space/tab indented code blocks,
// inline backtick code spans, and HTML comments from Markdown in a single pass
// while preserving line count and structure.
func MaskNonRendered(text string) string {
	lines := splitLines(text)
	output := make([]string, 0, len(lines))

	commentOpen := false
	var fence *activeFence
	inlineTicks := 0

	for lineIdx, line := range lines {
		if !commentOpen && inlineTicks == 0 {
			marker := fenceLinePattern.FindStringSubmatch(line)
			if fence != nil {
				output = append(output, "")
				if marker != nil &&
					marker[1][0] == fence.char &&
					len(marker[1]) >= fence.length &&
					whitespaceOnlyRegex.MatchString(marker[2]) {
					fence = nil
				}
				continue
			}
			if marker != nil && (marker[1][0] != '`' || !strings.ContainsRune(marker[2], '`')) {
				fence = &activeFence{
					char:   marker[1][0],
					length: len(marker[1]),
				}
				output = append(output, "")
				continue
			}
			if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
				output = append(output, "")
				continue
			}
		}

		var rendered strings.Builder
		for idx := 0; idx < len(line); {
			if commentOpen {
				closeIdx := strings.Index(line[idx:], "-->")
				if closeIdx == -1 {
					idx = len(line)
					continue
				}
				commentOpen = false
				idx += closeIdx + 3
				continue
			}

			if line[idx] == '`' {
				end := idx + 1
				for end < len(line) && line[end] == '`' {
					end++
				}
				ticks := end - idx
				wasInline := inlineTicks > 0
				if !wasInline && hasClosingTickRun(lines, lineIdx, end, ticks) {
					inlineTicks = ticks
				} else if inlineTicks == ticks {
					inlineTicks = 0
				}
				if !wasInline && inlineTicks == 0 {
					rendered.WriteString(line[idx:end])
				}
				idx = end
				continue
			}

			if inlineTicks == 0 && strings.HasPrefix(line[idx:], "<!--") {
				commentOpen = true
				idx += 4
				continue
			}

			if inlineTicks == 0 {
				rendered.WriteByte(line[idx])
			}
			idx++
		}
		output = append(output, rendered.String())
	}

	return strings.Join(output, "\n")
}

// ExtractTemplateSections parses rendered level-2 (`##`) Markdown headings in document order.
func ExtractTemplateSections(markdown string) []string {
	rendered := MaskNonRendered(markdown)
	seen := make(map[string]struct{})
	var sections []string

	for _, line := range strings.Split(rendered, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "##") {
			continue
		}
		rest := trimmed[2:]
		if len(rest) == 0 || (rest[0] != ' ' && rest[0] != '\t') {
			continue
		}
		heading := strings.TrimLeft(rest, " \t")
		heading = trailingHashesRegex.ReplaceAllString(heading, "")
		heading = strings.TrimSpace(heading)
		if heading == "" {
			continue
		}
		key := strings.ToLower(heading)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		sections = append(sections, heading)
	}
	return sections
}

func splitLines(text string) []string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	return strings.Split(normalized, "\n")
}

func hasClosingTickRun(lines []string, startLine int, startCol int, ticks int) bool {
	for li := startLine; li < len(lines); li++ {
		candidate := lines[li]
		if li > startLine && strings.TrimSpace(candidate) == "" {
			return false
		}
		col := 0
		if li == startLine {
			col = startCol
		}
		for i := col; i < len(candidate); {
			if candidate[i] != '`' {
				i++
				continue
			}
			end := i + 1
			for end < len(candidate) && candidate[end] == '`' {
				end++
			}
			if end-i == ticks {
				return true
			}
			i = end
		}
	}
	return false
}
