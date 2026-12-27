package stdtools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestMarkdownlintPartialOverlay(t *testing.T) {
	if _, ok := lookupBinary(markdownlintDefaultBin); !ok {
		t.Skip("markdownlint-cli2 is not on PATH")
	}
	repo := domain.RepoContext{RepoRoot: t.TempDir()}
	const name = ".markdownlint-cli2.jsonc"
	base := filepath.Join(t.TempDir(), name)
	const table = "| Name | Description |\n| --- | --- |\n| Entry | This row is longer than eighty characters so the default line length rule flags it. |\n"
	for path, content := range map[string]string{
		base:                                       "{\n// Shared rules\n\"config\": {\"MD013\": false}}",
		filepath.Join(repo.RepoRoot, name):         `{"ignores":["ignored.md"],"config":{"MD041":false}}`,
		filepath.Join(repo.RepoRoot, "table.md"):   table,
		filepath.Join(repo.RepoRoot, "ignored.md"): "#Missing space\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(policy string) []domain.Diagnostic {
		t.Helper()
		diags, err := NewMarkdownlintProvider(policy).Run(t.Context(), []string{"table.md", "ignored.md"}, repo)
		if err != nil {
			t.Fatal(err)
		}
		return diags
	}
	if got := run(""); len(got) != 1 || got[0].File != "table.md" || !strings.HasPrefix(got[0].Rule, "MD013/") {
		t.Fatalf("overlay alone: got %+v, want only a table line-length violation", got)
	}
	if got := run(base); len(got) != 0 {
		t.Errorf("shared rules plus overlay: got %+v, want no findings", got)
	}
	if got := run(filepath.Join(t.TempDir(), name)); len(got) != 1 || !strings.Contains(got[0].Message, "failed") {
		t.Errorf("missing policy: got %+v, want a tool failure", got)
	}
}

func TestMarkdownlintPassesBaselineToEachBatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stub uses POSIX sh")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "lint")
	const script = `#!/bin/sh
[ "$1" = --config ] && [ "$2" = "shared policy.jsonc" ] && [ "$3" = --no-globs ] && [ "$4" = table.md ]
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "table.md"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	provider := NewMarkdownlintProvider("shared policy.jsonc")
	provider.Binary = bin
	repo := domain.RepoContext{RepoRoot: dir}
	if probe := provider.Probe(t.Context(), repo); !probe.Available {
		t.Errorf("baseline alone should enable markdownlint: %+v", probe)
	}
	files := make([]string, commandBatchSize+1)
	for i := range files {
		files[i] = "table.md"
	}
	if got, err := provider.Run(t.Context(), files, repo); err != nil || len(got) != 0 {
		t.Fatalf("Run() = %+v, %v, want --config and file in every batch", got, err)
	}
}
