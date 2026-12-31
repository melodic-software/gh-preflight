package domain

import (
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain/markdown"
)

type CodeBlock = markdown.CodeBlock

func FencedCodeBlocks(text string) []CodeBlock {
	return markdown.Parse(text).FencedCodeBlocks()
}

func MaskNonRendered(text string) string {
	return withoutCode(markdown.Parse(text)).String()
}

func withoutCode(document *markdown.Document) markdown.View {
	return document.Without(
		markdown.Comment,
		markdown.FencedCode,
		markdown.IndentedCode,
		markdown.CodeSpanWithSpace,
		markdown.CodeSpanWithoutSpace,
	)
}

func ExtractTemplateSections(template string) []string {
	seen := make(map[string]struct{})
	var titles []string
	for _, section := range withoutCode(markdown.Parse(template)).Sections(pullRequestSectionLevel) {
		key := strings.ToLower(section.Title)
		if _, exists := seen[key]; exists || key == "" {
			continue
		}
		seen[key] = struct{}{}
		titles = append(titles, section.Title)
	}
	return titles
}
