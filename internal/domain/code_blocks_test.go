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

		"shows a block in a list":                                      {"```md\n- a\n\n    ```sh\n    b\n    ```\n```\n", []domain.CodeBlock{{Language: "md", FenceLine: 1, Lines: []string{"- a", "", "    ```sh", "    b", "    ```"}}}},
		"in a list, shows a block in a list":                           {"10. a\n\n    ```md\n    - b\n\n        ```sh\n        c\n        ```\n    ```\n", []domain.CodeBlock{{Language: "md", FenceLine: 3, Lines: []string{"- b", "", "    ```sh", "    c", "    ```"}}}},
		"end three spaces further in":                                  {"```sh\na\n   ```\n", []domain.CodeBlock{{Language: "sh", FenceLine: 1, Lines: []string{"a"}}}},
		"in a list, end three spaces further in":                       {"- a\n\n  ```sh\n  b\n     ```\n", []domain.CodeBlock{{Language: "sh", FenceLine: 3, Lines: []string{"b"}}}},
		"in a list, end four spaces further in is text":                {"- a\n\n  ```sh\n  b\n      ```\n  ```\n", []domain.CodeBlock{{Language: "sh", FenceLine: 3, Lines: []string{"b", "    ```"}}}},
		"start further in than its list, end is counted from the list": {"- a\n\n    ```sh\n      ```\n    ```\n", []domain.CodeBlock{{Language: "sh", FenceLine: 3, Lines: []string{"  ```"}}}},
		"after a list, end is counted from the page":                   {"- a\n\nb\n\n  ```sh\n    ```\n  ```\n", []domain.CodeBlock{{Language: "sh", FenceLine: 5, Lines: []string{"  ```"}}}},
		"list marker before a tab":                                     {"-\ta\n\n\t```sh\n\tb\n\t```\n", []domain.CodeBlock{{Language: "sh", FenceLine: 3, Lines: []string{"b"}}}},
		"two list markers in one line":                                 {"- 1. a\n\n     ```sh\n     b\n        ```\n", []domain.CodeBlock{{Language: "sh", FenceLine: 3, Lines: []string{"b"}}}},
		"list marker alone in its line":                                {"-\n  a\n\n  ```sh\n  b\n     ```\n", []domain.CodeBlock{{Language: "sh", FenceLine: 4, Lines: []string{"b"}}}},
		"code after a list marker":                                     {"-      a\n\n  ```sh\n  b\n     ```\n", []domain.CodeBlock{{Language: "sh", FenceLine: 3, Lines: []string{"b"}}}},
		"indented under a line of text, is text":                       {"a\n    ```sh\n    b\n    ```\n", nil},
		"starts on the line of a list marker":                          {"- ```sh\n  a\n\n  b\n  ```\n", []domain.CodeBlock{{Language: "sh", FenceLine: 1, Lines: []string{"a", "", "b"}}}},
		"in a quote":                                                   {"> ```sh\n> a\n> ```\n", []domain.CodeBlock{{Language: "sh", FenceLine: 1, Lines: []string{"a"}}}},
		"no language, in a list":                                       {"- a\n\n  ```\n  b\n  ```\n", []domain.CodeBlock{{FenceLine: 3, Lines: []string{"b"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := domain.FencedCodeBlocks(tc.markdown); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("blocks = %+v, want %+v", got, tc.want)
			}
		})
	}
}
