package markdown

import (
	"encoding/json"
	"html"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/yuin/goldmark/v2/ast"
)

type codeInHTML struct {
	language string
	content  string
}

var codeBlockInHTML = regexp.MustCompile(`(?s)<pre><code(?: class="language-([^"]*)")?>(.*?)</code></pre>`)

// The expected HTML does not say which code block is fenced. So the indented ones, which it also shows, are added to
// the fenced ones in the order of the text. A block of the wrong kind has other content and differs.
func codeBlocks(t *testing.T, markdown string) []codeInHTML {
	t.Helper()
	document := Parse(markdown)
	fenced := document.FencedCodeBlocks()
	root, _ := parseTree(document.source)
	var found []codeInHTML
	_ = ast.Walk(root, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		block, isCode := node.(*ast.CodeBlock)
		if !entering || !isCode {
			return ast.WalkContinue, nil
		}
		if block.CodeBlockKind == ast.CodeBlockKindIndented {
			found = append(found, codeInHTML{content: block.Value.Str(document.source)})
			return ast.WalkContinue, nil
		}
		if len(fenced) == 0 {
			t.Fatal("a fenced code block of the syntax tree is missing in FencedCodeBlocks")
		}
		content := strings.Join(fenced[0].Lines, "\n")
		if len(fenced[0].Lines) > 0 {
			content += "\n"
		}
		found = append(found, codeInHTML{fenced[0].Language, content})
		fenced = fenced[1:]
		return ast.WalkContinue, nil
	})
	if len(fenced) > 0 {
		t.Fatalf("FencedCodeBlocks has %d blocks too many", len(fenced))
	}
	return found
}

func TestCodeBlocksOfTheCommonMarkSpecification(t *testing.T) {
	raw, err := os.ReadFile("testdata/vendor/commonmark-0.31.2/spec.json")
	if err != nil {
		t.Fatal(err)
	}
	var examples []struct {
		Example  int    `json:"example"`
		Markdown string `json:"markdown"`
		HTML     string `json:"html"`
	}
	if err := json.Unmarshal(raw, &examples); err != nil {
		t.Fatal(err)
	}
	if len(examples) != 652 {
		t.Fatalf("got %d examples, want the 652 of version 0.31.2", len(examples))
	}
	for _, example := range examples {
		var want []codeInHTML
		for _, match := range codeBlockInHTML.FindAllStringSubmatch(example.HTML, -1) {
			want = append(want, codeInHTML{strings.ToLower(html.UnescapeString(match[1])), html.UnescapeString(match[2])})
		}
		if got := codeBlocks(t, example.Markdown); !reflect.DeepEqual(got, want) {
			t.Errorf("example %d, %q: code blocks = %q, want %q", example.Example, example.Markdown, got, want)
		}
	}
}
