package markdown

import (
	"bytes"
	"regexp"
	"slices"
	"strings"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/text"
)

type Part int

const (
	Comment Part = iota
	FencedCode
	IndentedCode
	CodeSpanWithSpace
	CodeSpanWithoutSpace
	FoldTag
)

var (
	foldTagPattern       = regexp.MustCompile(`(?i)^</?details[\s>]`)
	foldedHeadingPattern = regexp.MustCompile(`(?i)<details[^>]*>\s*<summary>[^\n]*</summary>\s*$`)
)

type CodeBlock struct {
	Language  string
	FenceLine int
	Lines     []string
}

type Document struct {
	source     []byte
	codeBlocks []CodeBlock
	headings   []heading
	parts      []part
}

type span struct{ start, stop int }

type part struct {
	kind Part
	span
}

type heading struct {
	level int
	title span
	line  span
	fold  int
}

func Parse(markdown string) *Document {
	d := &Document{source: []byte(strings.ReplaceAll(markdown, "\r\n", "\n"))}
	root, ends := parseTree(d.source)
	_ = ast.Walk(root, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			d.add(node, ends)
		}
		return ast.WalkContinue, nil
	})
	return d
}

func (d *Document) FencedCodeBlocks() []CodeBlock {
	return d.codeBlocks
}

func (d *Document) add(node ast.Node, ends codeEnds) {
	switch n := node.(type) {
	case *ast.CodeBlock:
		d.addCodeBlock(n, ends)
	case *ast.CodeSpan:
		kind := CodeSpanWithoutSpace
		if bytes.ContainsAny(n.Value.Bytes(d.source), " \t\n") {
			kind = CodeSpanWithSpace
		}
		d.addPart(kind, ends.spansWithTicks[n])
	case *ast.RawHTML:
		indices := n.Value.Indices()
		tag := span{indices[0].Start, indices[len(indices)-1].Stop}
		if isComment(d.source[tag.start:tag.stop]) {
			d.addPart(Comment, tag)
		} else if foldTagPattern.Match(d.source[tag.start:tag.stop]) {
			d.addPart(FoldTag, tag)
		}
	case *ast.HTMLBlock:
		d.addTagsOfUnparsedHTML(n.Value.Segments())
	case *ast.Heading:
		d.addHeading(n)
	}
}

func (d *Document) addPart(kind Part, s span) {
	d.parts = append(d.parts, part{kind, s})
}

func (d *Document) addCodeBlock(n *ast.CodeBlock, ends codeEnds) {
	block := span{n.Pos(), d.lineAt(n.Pos()).stop}
	content := n.Value.Segments()
	if len(content) > 0 {
		block.stop = content[len(content)-1].Stop
	}
	if end, closed := ends.closingFenceStops[n]; closed {
		block.stop = end
	}
	block.start = len(bytes.TrimRight(d.source[:block.start], " \t"))
	if n.CodeBlockKind != ast.CodeBlockKindFenced {
		d.addPart(IndentedCode, block)
		return
	}
	d.addPart(FencedCode, block)
	language, _ := n.Language(d.source)
	found := CodeBlock{
		Language:  strings.ToLower(language),
		FenceLine: 1 + bytes.Count(d.source[:n.Pos()], []byte("\n")),
	}
	for _, line := range content {
		found.Lines = append(found.Lines, strings.TrimSuffix(line.Str(d.source), "\n"))
	}
	d.codeBlocks = append(d.codeBlocks, found)
}

func (d *Document) addTagsOfUnparsedHTML(htmlBlock []text.Segment) {
	reader := text.NewBlockReader(d.source, htmlBlock, text.IdentityDecoder)
	tags, state := parser.NewRawHTMLParser(), parser.NewContext()
	for {
		line, _ := reader.PeekLine()
		if line == nil {
			return
		}
		tag := bytes.IndexByte(line, '<')
		if tag < 0 {
			reader.AdvanceLine()
			continue
		}
		reader.Advance(tag)
		_, position := reader.Position()
		if node := tags.Parse(nil, reader, state); node != nil {
			d.add(node, codeEnds{})
			continue
		}
		if isComment(line[tag:]) {
			d.addPart(Comment, span{position.Start, htmlBlock[len(htmlBlock)-1].Stop})
			return
		}
		reader.Advance(1)
	}
}

func isComment(html []byte) bool {
	return bytes.HasPrefix(html, []byte("<!--"))
}

func (d *Document) addHeading(n *ast.Heading) {
	line := d.lineAt(n.Pos())
	startsItsLine := len(bytes.TrimSpace(d.source[line.start:n.Pos()])) == 0
	if n.HeadingKind != ast.HeadingKindATX || !startsItsLine {
		return
	}
	found := heading{level: n.Level, line: line, fold: line.start}
	if opening := foldedHeadingPattern.FindIndex(d.source[:line.start]); opening != nil {
		found.fold = opening[0]
	}
	if title := n.Source(); len(title) > 0 {
		found.title = span{title[0].Start, title[0].Stop}
	}
	d.headings = append(d.headings, found)
}

func (d *Document) lineAt(position int) span {
	line := span{1 + bytes.LastIndexByte(d.source[:position], '\n'), len(d.source)}
	if length := bytes.IndexByte(d.source[position:], '\n'); length >= 0 {
		line.stop = position + length
	}
	return line
}

type View struct {
	document *Document
	hidden   []span
}

type Section struct {
	Title string
	body  span
}

func (d *Document) Without(kinds ...Part) View {
	v := View{document: d}
	for _, p := range d.parts {
		if slices.Contains(kinds, p.kind) {
			v.hidden = append(v.hidden, p.span)
		}
	}
	return v
}

func (v View) String() string {
	return v.text(span{0, len(v.document.source)})
}

func (v View) SectionText(section Section) string {
	return strings.TrimSpace(v.text(section.body))
}

func (v View) Sections(levels ...int) []Section {
	var sections []Section
	headings := v.document.headings
	for i, h := range headings {
		if !slices.Contains(levels, h.level) {
			continue
		}
		body := span{h.line.stop, len(v.document.source)}
		for _, next := range headings[i+1:] {
			if next.level <= h.level {
				body.stop = max(body.start, next.fold)
				break
			}
		}
		sections = append(sections, Section{Title: strings.TrimSpace(v.text(h.title)), body: body})
	}
	return sections
}

func (v View) Section(title string, levels ...int) (Section, bool) {
	title = strings.TrimSpace(title)
	for _, section := range v.Sections(levels...) {
		if strings.EqualFold(section.Title, title) {
			return section, true
		}
	}
	return Section{}, false
}

func (d *Document) SplitAtLabels(section Section, labels []string) []Section {
	if len(labels) == 0 {
		return []Section{section}
	}
	alternatives := make([]string, len(labels))
	for i, label := range labels {
		alternatives[i] = regexp.QuoteMeta(label)
	}
	pattern := regexp.MustCompile(`(?i)^[ \t]*(?:[-*+][ \t]+)?\*\*(` + strings.Join(alternatives, "|") + `)(?::\*\*|\*\*:)`)

	parts := []Section{{body: section.body}}
	for start := section.body.start; start < section.body.stop; start = d.lineAt(start).stop + 1 {
		line := d.source[start:min(d.lineAt(start).stop, section.body.stop)]
		label := pattern.FindSubmatchIndex(line)
		if label == nil || d.hasPartAt(start) {
			continue
		}
		parts[len(parts)-1].body.stop = min(parts[len(parts)-1].body.stop, start)
		content := span{start + label[1], section.body.stop}
		for _, next := range d.headings {
			if next.line.start > start {
				content.stop = min(content.stop, max(content.start, next.fold))
				break
			}
		}
		parts = append(parts, Section{Title: string(line[label[2]:label[3]]), body: content})
	}
	return parts
}

func (d *Document) hasPartAt(position int) bool {
	return slices.ContainsFunc(d.parts, func(p part) bool {
		return p.start <= position && position < p.stop
	})
}

func (v View) WithoutLastLines(hide func(line string) bool) View {
	shown := View{document: v.document, hidden: slices.Clone(v.hidden)}
	for stop := len(v.document.source); stop > 0; {
		line := span{1 + bytes.LastIndexByte(v.document.source[:stop], '\n'), stop}
		if !hide(strings.TrimSpace(v.text(line))) {
			break
		}
		shown.hidden = append(shown.hidden, line)
		stop = line.start - 1
	}
	slices.SortFunc(shown.hidden, func(a, b span) int { return a.start - b.start })
	return shown
}

func (v View) text(s span) string {
	var shown strings.Builder
	source, position := v.document.source, s.start
	for _, h := range v.hidden {
		if h.stop <= position || h.start >= s.stop {
			continue
		}
		start, stop := max(h.start, position), min(h.stop, s.stop)
		shown.Write(source[position:start])
		hiddenLineEnds := bytes.Count(source[start:stop], []byte("\n"))
		shown.WriteString(strings.Repeat("\n", hiddenLineEnds))
		position = stop
	}
	shown.Write(source[position:s.stop])
	return shown.String()
}
