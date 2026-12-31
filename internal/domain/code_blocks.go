package domain

import "strings"

type CodeBlock struct {
	Language  string
	FenceLine int
	Lines     []string
}

func FencedCodeBlocks(markdown string) []CodeBlock {
	// Why: a fence in a nested list is indented by four or more spaces and still opens a block.
	state := markdownMask{keepShownPaths: true}
	lines := splitLines(markdown)
	var blocks []CodeBlock
	indent := 0
	for i, line := range lines {
		wasOpen := state.fence != nil
		state.renderLine(lines, i)
		switch {
		case !wasOpen && state.fence != nil:
			fence := strings.TrimLeft(line, " \t")
			indent = len(line) - len(fence)
			blocks = append(blocks, CodeBlock{Language: fenceLanguage(fence), FenceLine: i + 1})
		case wasOpen && state.fence != nil:
			block := &blocks[len(blocks)-1]
			block.Lines = append(block.Lines, trimIndent(line, indent))
		}
	}
	return blocks
}

func fenceLanguage(fence string) string {
	words := strings.Fields(strings.TrimLeft(fence, fence[:1]))
	if len(words) == 0 {
		return ""
	}
	return strings.ToLower(words[0])
}

func trimIndent(line string, limit int) string {
	content := strings.TrimLeft(line, " \t")
	return line[min(limit, len(line)-len(content)):]
}
