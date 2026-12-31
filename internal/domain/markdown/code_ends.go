package markdown

import (
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"
)

// The syntax tree has the position of the content of code, not of the marks around it. codeEnds notes where the
// parser finds them.
type codeEnds struct {
	spans  map[ast.Node]span
	fences map[ast.Node]int
}

func parseTree(source []byte) (ast.Node, codeEnds) {
	ends := codeEnds{map[ast.Node]span{}, map[ast.Node]int{}}
	const beforeDefaultParsers = 0
	tree := parser.New(
		parser.WithInlineParsers(util.Prioritized[parser.InlineParser](spanParser{parser.NewCodeSpanParser(), ends}, beforeDefaultParsers)),
		parser.WithBlockParsers(util.Prioritized[parser.BlockParser](fenceParser{parser.NewFencedCodeBlockParser(), ends}, beforeDefaultParsers)),
	).Parse(source)
	return tree, ends
}

type spanParser struct {
	parser.InlineParser
	ends codeEnds
}

func (p spanParser) Parse(parent ast.Node, block text.Reader, state parser.Context) ast.Node {
	_, opening := block.Position()
	node := p.InlineParser.Parse(parent, block, state)
	if node != nil && node.Kind() == ast.KindCodeSpan {
		_, rest := block.Position()
		p.ends.spans[node] = span{opening.Start, rest.Start}
	}
	return node
}

type fenceParser struct {
	parser.BlockParser
	ends codeEnds
}

func (p fenceParser) Continue(node ast.Node, reader text.Reader, state parser.Context) parser.State {
	_, line := reader.PeekLine()
	result := p.BlockParser.Continue(node, reader, state)
	if result == parser.Close {
		p.ends.fences[node] = line.Stop
	}
	return result
}
