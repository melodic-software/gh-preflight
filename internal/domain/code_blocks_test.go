package domain_test

import (
	"reflect"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestFencedCodeBlocks(t *testing.T) {
	for name, tc := range map[string]struct {
		markdown string
		want     []domain.CodeBlock
	}{
		"language and line":       {"Text\n\n```Bash title=x\na\n\nb\n```\n", []domain.CodeBlock{{Language: "bash", FenceLine: 3, Lines: []string{"a", "", "b"}}}},
		"no language":             {"~~~\na\n~~~", []domain.CodeBlock{{FenceLine: 1, Lines: []string{"a"}}}},
		"Windows line ends":       {"```sh\r\na\r\n```\r\n", []domain.CodeBlock{{Language: "sh", FenceLine: 1, Lines: []string{"a"}}}},
		"in a nested list":        {"- a\n  - b\n\n    ```sh\n    a\n      b\n    ```\n", []domain.CodeBlock{{Language: "sh", FenceLine: 4, Lines: []string{"a", "  b"}}}},
		"shorter fence is text":   {"````md\n```\n````\n", []domain.CodeBlock{{Language: "md", FenceLine: 1, Lines: []string{"```"}}}},
		"two blocks":              {"```a\n```\n```b\n```\n", []domain.CodeBlock{{Language: "a", FenceLine: 1}, {Language: "b", FenceLine: 3}}},
		"without an end":          {"```sh\na", []domain.CodeBlock{{Language: "sh", FenceLine: 1, Lines: []string{"a"}}}},
		"in a comment":            {"<!--\n```\na\n```\n-->\n", nil},
		"three ticks in one line": {"```a```\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := domain.FencedCodeBlocks(tc.markdown); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("blocks = %+v, want %+v", got, tc.want)
			}
		})
	}
}
