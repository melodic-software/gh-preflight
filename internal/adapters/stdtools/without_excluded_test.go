package stdtools_test

import (
	"reflect"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestExcludedAndDeletedFilesNeedNoTool(t *testing.T) {
	repo := t.TempDir()
	files := []string{"kept.md", "left-out.md", "deleted.md"}
	writeLintFile(t, repo, "kept.md", "")
	writeLintFile(t, repo, "left-out.md", "")
	ctx := domain.RepoContext{RepoRoot: repo, Checks: &domain.AutomationChecksPolicy{
		RunChecks: &domain.AutomationRunChecksPolicy{
			TyposExclude:        "left-out.md",
			MarkdownExtraGlobs:  "!left-out.md",
			EditorconfigExclude: "^left-out",
		},
		StaticAnalysis: &domain.StaticAnalysisPolicy{Tools: map[string]domain.StaticAnalysisToolPolicy{
			"tombi": {Exclude: []domain.StaticAnalysisExclusion{{Glob: "left-out.md"}}},
		}},
	}}
	providers := map[string]domain.ExclusionFilter{
		"typos":        stdtools.NewTyposProvider(""),
		"markdownlint": stdtools.NewMarkdownlintProvider(""),
		"editorconfig": stdtools.NewEditorConfigProvider(""),
		"tombi":        stdtools.NewTombiProvider(),
		"actionlint":   stdtools.NewActionlintProvider(""),
		"zizmor":       stdtools.NewZizmorProvider(""),
		"shellcheck":   stdtools.NewShellCheckProvider(repo, ""),
		"shfmt":        stdtools.NewShfmtProvider(repo),
		"ast-grep":     stdtools.NewAstGrepProvider(),
		"powershell":   stdtools.NewPowerShellAnalyzerProvider(""),
	}
	got := map[string][]string{}
	for id, provider := range providers {
		got[id] = provider.WithoutExcluded(files, ctx)
	}
	want := map[string][]string{
		"typos":        {"kept.md"},
		"markdownlint": {"kept.md"},
		"editorconfig": {"kept.md"},
		"tombi":        {"kept.md"},
		"actionlint":   {"kept.md", "left-out.md"},
		"zizmor":       {"kept.md", "left-out.md"},
		"shellcheck":   {"kept.md", "left-out.md"},
		"shfmt":        {"kept.md", "left-out.md"},
		"ast-grep":     {"kept.md", "left-out.md"},
		"powershell":   {"kept.md", "left-out.md"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("files that need the tool = %v, want %v", got, want)
	}
}
