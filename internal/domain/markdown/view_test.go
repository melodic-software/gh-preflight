package markdown

import "testing"

func TestViewWithoutCommentsAndCode(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "unterminated HTML comment masks to EOF",
			input: "Before\n<!--\nCloses #12\nRefs: #13",
			want:  "Before\n\n\n",
		},
		{
			name:  "backtick fenced block",
			input: "Top\n```markdown\nCloses #12\n```\nBottom",
			want:  "Top\n\n\n\nBottom",
		},
		{
			name:  "tilde fenced block with info string",
			input: "Top\n~~~text\nCloses #12\n~~~\nBottom",
			want:  "Top\n\n\n\nBottom",
		},
		{
			name:  "unterminated fence masks to EOF",
			input: "Top\n```\nCloses #12",
			want:  "Top\n\n",
		},
		{
			name:  "4-space and tab indented code blocks",
			input: "    Closes #12\n\tRefs: #13\nVisible",
			want:  "\n\nVisible",
		},
		{
			name:  "inline backtick code span single and double",
			input: "See `Closes #12` and ``Fixes #13`` here",
			want:  "See  and  here",
		},
		{
			name:  "fence and its end in a quote",
			input: "> ```\n> Closes #12\n> ```\nAfter",
			want:  ">\n\n\nAfter",
		},
		{
			name:  "text after a block whose quote ends",
			input: "> ```\n> Closes #12\n\nAfter",
			want:  ">\n\n\nAfter",
		},
		{
			name:  "code span over two lines of a list item",
			input: "- See ``Closes\n  #12\n  `` here",
			want:  "- See \n\n here",
		},
		{
			name:  "comment in an HTML block",
			input: "<div title=\"<!--\">\n<!-- Closes\n#12 -->Shown\n</div>",
			want:  "<div title=\"<!--\">\n\nShown\n</div>",
		},
		{
			name:  "comment without an end in an HTML block",
			input: "<div>\na < b <!-- Closes #12\n</div>\n\nAfter",
			want:  "<div>\na < b \n\n\nAfter",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Parse(tc.input).Without(Comment, FencedCode, IndentedCode, CodeSpanWithSpace, CodeSpanWithoutSpace).String()
			if got != tc.want {
				t.Fatalf("String() = %q, want %q", got, tc.want)
			}
		})
	}
}
