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

func MaskNonRendered(text string) string {
	return maskMarkdown(text, markdownMask{})
}

func maskMarkdown(text string, state markdownMask) string {
	lines := splitLines(text)
	output := make([]string, 0, len(lines))

	for i := range lines {
		output = append(output, state.renderLine(lines, i))
	}
	return strings.Join(output, "\n")
}

type markdownMask struct {
	commentOpen    bool
	fence          *activeFence
	inlineTicks    int
	keepShownPaths bool
}

func (m *markdownMask) renderLine(lines []string, lineIdx int) string {
	line := lines[lineIdx]
	if m.maskCodeBlock(line) {
		return ""
	}
	var rendered strings.Builder
	for idx := 0; idx < len(line); {
		switch {
		case m.commentOpen:
			idx = m.commentEnd(line, idx)
		case line[idx] == '`':
			end := tickRunEnd(line, idx)
			if spanEnd := m.shownPathEnd(line, idx, end); spanEnd > 0 {
				rendered.WriteString(line[idx:spanEnd])
				idx = spanEnd
				continue
			}
			if !m.isCodeDelimiter(lines, lineIdx, end, end-idx) {
				rendered.WriteString(line[idx:end])
			}
			idx = end
		case m.inlineTicks > 0:
			idx++
		case strings.HasPrefix(line[idx:], "<!--"):
			m.commentOpen = true
			idx += len("<!--")
		default:
			rendered.WriteByte(line[idx])
			idx++
		}
	}
	return rendered.String()
}

func (m *markdownMask) commentEnd(line string, start int) int {
	length := strings.Index(line[start:], "-->")
	if length == -1 {
		return len(line)
	}
	m.commentOpen = false
	return start + length + len("-->")
}

func (m *markdownMask) shownPathEnd(line string, start, end int) int {
	if !m.keepShownPaths || m.inlineTicks > 0 {
		return 0
	}
	ticks := line[start:end]
	length := strings.Index(line[end:], ticks)
	if length == -1 || strings.ContainsAny(line[end:end+length], " \t") {
		return 0
	}
	return end + length + len(ticks)
}

func (m *markdownMask) isCodeDelimiter(lines []string, lineIdx, end, ticks int) bool {
	if m.inlineTicks > 0 {
		if ticks == m.inlineTicks {
			m.inlineTicks = 0
		}
		return true
	}
	if !hasClosingTickRun(lines, lineIdx, end, ticks) {
		return false
	}
	m.inlineTicks = ticks
	return true
}

func (m *markdownMask) maskCodeBlock(line string) bool {
	if m.commentOpen || m.inlineTicks != 0 {
		return false
	}
	if m.keepShownPaths {
		line = strings.TrimLeft(line, " \t")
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
