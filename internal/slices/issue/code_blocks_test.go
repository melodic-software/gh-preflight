package issue_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/issue"
)

const codeBlockBodyStart = "## Acceptance criteria\n\nPasses.\n\n## Context\n\n"

func runWithShellParser(t *testing.T, parser domain.ShellParser, args ...string) (int, string, *fakeWorkItemStore) {
	t.Helper()
	tmp := t.TempDir()
	store := newFakeStore()
	var output bytes.Buffer
	args = append(args, "--contract", writeContractFile(t, tmp, sampleIssueContractJSON))
	code := issue.RunCLI(context.Background(), args, issue.CommandDeps{
		SlugResolver: fakeSlugResolver{slug: "acme/widget"},
		Store:        store,
		ShellParser:  parser,
		Renderer:     renderer.New(),
		Stdin:        strings.NewReader(""),
		Stdout:       &output,
		Stderr:       &output,
		WorkDir:      tmp,
	})
	return code, output.String(), store
}

func issueArgs(t *testing.T, subcommand, body string) []string {
	t.Helper()
	if subcommand != "tree" {
		return []string{subcommand, "--type", "task", "--title", "Show it", "--body", body}
	}
	plan, err := json.Marshal(domain.IssueTreePlan{Items: []domain.IssueTreeItem{{ID: "a", Type: "task", Title: "Show it", Body: body}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(path, plan, 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{"tree", "--file", path}
}

func TestCodeBlockFindings(t *testing.T) {
	atLimit := strings.Repeat("ä", 80)
	for name, tc := range map[string]struct {
		block    string
		want     string
		line     int
		severity domain.Severity
	}{
		"language":                       {block: "```json\n{}\n```\n"},
		"no language":                    {block: "```\n{}\n```\n", want: issue.RuleCodeBlockLanguageMissing, line: 7, severity: domain.SeverityError},
		"no language, in a list":         {block: "- a\n\n  ```\n  {}\n  ```\n", want: issue.RuleCodeBlockLanguageMissing, line: 9, severity: domain.SeverityError},
		"on the line of a list marker":   {block: "- ```sh\n  a\n\n  b\n  ```\n"},
		"80 characters":                  {block: "```text\n" + atLimit + "\n```\n"},
		"81 characters":                  {block: "```text\na\n" + atLimit + "b\n```\n", want: issue.RuleCodeBlockLineTooLong, line: 9, severity: domain.SeverityInfo},
		"81 characters outside a block":  {block: atLimit + "b\n"},
		"valid shell":                    {block: "```sh\necho a \\\n  b\n```\n"},
		"shell syntax error":             {block: "```bash\necho a\nfi\n```\n", want: issue.RuleCodeBlockShellSyntax, line: 9, severity: domain.SeverityError},
		"shell block without its end":    {block: "```shell\nif true; then\n  echo a\n```\n", want: issue.RuleCodeBlockShellSyntax, line: 9, severity: domain.SeverityError},
		"syntax error in another format": {block: "```console\n$ fi\n```\n"},
	} {
		t.Run(name, func(t *testing.T) {
			diags, err := issue.ValidateCodeBlocks(context.Background(), codeBlockBodyStart+tc.block, stdtools.BashParser{})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" && len(diags) == 0 {
				return
			}
			if len(diags) != 1 || diags[0].Rule != tc.want || diags[0].Line != tc.line || diags[0].Severity != tc.severity {
				t.Errorf("diagnostics = %+v, want one %s %s at line %d", diags, tc.severity, tc.want, tc.line)
			}
		})
	}
}

func TestIssueCommandsCheckCodeBlocks(t *testing.T) {
	long := "```text\n" + strings.Repeat("a", 81) + "\n```\n"
	for _, subcommand := range []string{"validate", "create", "tree"} {
		for name, tc := range map[string]struct {
			block    string
			parser   domain.ShellParser
			wantCode int
			want     string
		}{
			"error":              {"```sh\nfi\n```\n", stdtools.BashParser{}, domain.ExitFindings, issue.RuleCodeBlockShellSyntax},
			"only a hint":        {long, stdtools.BashParser{}, domain.ExitOK, "[info] "},
			"bash is missing":    {"```sh\ntrue\n```\n", stdtools.BashParser{Binary: "no-such-bash"}, domain.ExitUnverified, "Install bash"},
			"bash is not needed": {"```json\n{}\n```\n", stdtools.BashParser{Binary: "no-such-bash"}, domain.ExitOK, ""},
		} {
			t.Run(subcommand+" "+name, func(t *testing.T) {
				code, output, store := runWithShellParser(t, tc.parser, issueArgs(t, subcommand, codeBlockBodyStart+tc.block)...)
				requireExit(t, code, tc.wantCode, output, "")
				if !strings.Contains(output, tc.want) {
					t.Fatalf("output = %s, want %q", output, tc.want)
				}
				if tc.wantCode != domain.ExitOK {
					requireNothingCreated(t, store)
				}
			})
		}
	}
}

func TestIssueCommandsAcceptABlockThatShowsAnotherBlock(t *testing.T) {
	body := `## Goal

Show a list with a command.

## Acceptance criteria

- [ ] It works. Proof: a test.

## Context

§§§md
- Step one:

    §§§sh
    echo a
    §§§
§§§
`
	for _, subcommand := range []string{"validate", "create", "tree"} {
		t.Run(subcommand, func(t *testing.T) {
			code, output, _ := runWithShellParser(t, stdtools.BashParser{}, issueArgs(t, subcommand, strings.ReplaceAll(body, "§", "`"))...)
			requireExit(t, code, domain.ExitOK, output, "")
			if findings := strings.Count(output, "code-block-"); findings != 0 {
				t.Fatalf("output = %s, want 0 findings about a code block, got %d", output, findings)
			}
		})
	}
}

func TestIssueValidateNeverRunsAShellBlock(t *testing.T) {
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := codeBlockBodyStart + "```sh\nrm -f '" + victim + "'\n```\n"
	code, output, _ := runWithShellParser(t, stdtools.BashParser{}, issueArgs(t, "validate", body)...)
	requireExit(t, code, domain.ExitOK, output, "")
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("the shell block was run: %v", err)
	}
}
