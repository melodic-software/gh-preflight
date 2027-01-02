package stdtools_test

import (
	"context"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestYamllintProvider(t *testing.T) {
	checkStaticProvider(t, stdtools.NewYamllintProvider(""), "yamllint",
		[]string{"data.yml", ".github/workflows/build.yaml", "src/vendor2/a.yml", "setup.winget", ".config/configuration.winget"},
		[]string{"data.YML", "file.yaml.in", ".yamllint", "data.toml"})

	repo := t.TempDir()
	config := writeLintFile(t, t.TempDir(), ".yamllint.yaml", "extends: default")
	p := stdtools.NewYamllintProvider(config)
	checkCleanRun(t, p, repo, cleanScan{
		file: "--sample file.yaml", content: "key: value\n", script: "exit 0",
		args: []string{"-f", "parsable", "--config-file", config},
	})

	writeLintFile(t, repo, "bad.yaml", "k: value  \n")
	p.Binary = lintStub(t, repo, "echo './bad.yaml:1:9: [error] trailing spaces (trailing-spaces)'; exit 1")
	want := domain.Diagnostic{
		CheckID: "yamllint", File: "bad.yaml", Line: 1, Rule: "trailing-spaces",
		Message: "trailing spaces", Severity: domain.SeverityError,
	}
	if got := singleFinding(t, p, repo, want.File); got != want {
		t.Fatalf("finding = %+v, want %+v", got, want)
	}
}

func TestYamllintExclusionsAndWarnings(t *testing.T) {
	repo := t.TempDir()
	config := writeLintFile(t, t.TempDir(), ".yamllint.yaml", "extends: default")
	p := stdtools.NewYamllintProvider(config)
	for _, file := range []string{"generated/a.yml", "dir/a.yml"} {
		writeLintFile(t, repo, file, "x: yes\n")
	}
	rc := domain.RepoContext{RepoRoot: repo, Checks: &domain.AutomationChecksPolicy{StaticAnalysis: &domain.StaticAnalysisPolicy{
		Tools: map[string]domain.StaticAnalysisToolPolicy{"yamllint": {Exclude: []domain.StaticAnalysisExclusion{
			{Glob: "generated/**"}, {Glob: "**/*.yml", Rule: "document-start"},
		}}},
	}}}
	for _, exit := range []string{"0", "2"} {
		p.Binary = lintStub(t, repo, `echo 'dir/a.yml:1:1: [warning] missing document start "---" (document-start)'
echo 'dir/a.yml:1:4: [warning] truthy value should be one of [false, true] (truthy)'
exit `+exit)
		got, err := p.Run(context.Background(), []string{"generated/a.yml", "dir/a.yml"}, rc)
		if err != nil || len(got) != 1 || got[0].Rule != "truthy" || got[0].Severity != domain.SeverityError {
			t.Fatalf("warnings on exit %s = %+v, %v", exit, got, err)
		}
	}
	args := "-f\nparsable\n--config-file\n" + config + "\n--\ndir/a.yml\n"
	assertLintFile(t, repo, "args.log", args+args)
}
