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

	var state markdownMask
	for i := range lines {
		output = append(output, state.renderLine(lines, i))
	}
	return strings.Join(output, "\n")
}

type markdownMask struct {
	commentOpen bool
	fence       *activeFence
	inlineTicks int
}

func (m *markdownMask) renderLine(lines []string, lineIdx int) string {
	line := lines[lineIdx]
	if m.maskCodeBlock(line) {
		return ""
	}
	var rendered strings.Builder
	for idx := 0; idx < len(line); {
		if m.commentOpen {
			closeIdx := strings.Index(line[idx:], "-->")
			if closeIdx == -1 {
				break
			}
			m.commentOpen = false
			idx += closeIdx + 3
			continue
		}

		if line[idx] == '`' {
			end := tickRunEnd(line, idx)
			ticks := end - idx
			wasInline := m.inlineTicks > 0
			if !wasInline && hasClosingTickRun(lines, lineIdx, end, ticks) {
				m.inlineTicks = ticks
			} else if m.inlineTicks == ticks {
				m.inlineTicks = 0
			}
			if !wasInline && m.inlineTicks == 0 {
				rendered.WriteString(line[idx:end])
			}
			idx = end
			continue
		}

		if m.inlineTicks == 0 && strings.HasPrefix(line[idx:], "<!--") {
			m.commentOpen = true
			idx += 4
			continue
		}

		if m.inlineTicks == 0 {
			rendered.WriteByte(line[idx])
		}
		idx++
	}
	return rendered.String()
}

func (m *markdownMask) maskCodeBlock(line string) bool {
	if m.commentOpen || m.inlineTicks != 0 {
		return false
	}
	marker := fenceLinePattern.FindStringSubmatch(line)
	if m.fence != nil {
		if marker != nil &&
			marker[1][0] == m.fence.char &&
			len(marker[1]) >= m.fence.length &&
			whitespaceOnlyRegex.MatchString(marker[2]) {
			m.fence = nil
		}
		return true
	}
	if marker != nil && (marker[1][0] != '`' || !strings.ContainsRune(marker[2], '`')) {
		m.fence = &activeFence{
			char:   marker[1][0],
			length: len(marker[1]),
		}
		return true
	}
	return strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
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
			end := tickRunEnd(candidate, i)
			if end-i == ticks {
				return true
			}
			i = end
		}
	}
	return false
}

func tickRunEnd(line string, start int) int {
	end := start + 1
	for end < len(line) && line[end] == '`' {
		end++
	}
	return end
}
