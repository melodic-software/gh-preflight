package stdtools_test

import (
	"context"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestTombiProvider(t *testing.T) {
	t.Parallel()
	checkStaticProvider(t, stdtools.NewTombiProvider(), "tombi",
		[]string{"a.toml", ".tombi.toml", "pyproject.toml", "nested/Cargo.toml"},
		[]string{"a.TOML", "tombi.toml.bak", "Cargo.lock"})

	repo := t.TempDir()
	p := stdtools.NewTombiProvider()
	checkCleanRun(t, p, repo, cleanScan{
		file: "--sample file.toml", content: "key = 1\n", script: "echo '1 file linted successfully' >&2",
		args: []string{"lint", "--offline", "--diagnostics-format", "github"},
	})

	writeLintFile(t, repo, "bad.toml", "key=1\nkey=2\n")
	p.Binary = lintStub(t, repo, `echo "::error file=$PWD/bad.toml,line=2,endLine=2,col=1,endColumn=4,title=tombi (syntax/duplicate-key)::bad.toml:2:1: duplicate key: key" >&2
exit 1`)
	want := domain.Diagnostic{
		CheckID: "tombi", File: "bad.toml", Line: 2, Rule: "syntax/duplicate-key",
		Message: "bad.toml:2:1: duplicate key: key", Severity: domain.SeverityError,
	}
	if got := singleFinding(t, p, repo, want.File); got != want {
		t.Fatalf("finding = %+v, want %+v", got, want)
	}
}

func TestTombiConfigStdin(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	configs := []string{"tombi.toml", ".tombi.toml", ".config/tombi.toml", "pyproject.toml"}
	const prefix = "lint\n--offline\n--diagnostics-format\ngithub\n"
	args := prefix + "--\nsub/pyproject.toml\ndata.toml\n"
	for _, file := range configs {
		writeLintFile(t, repo, file, "# "+file+"\n")
		args += prefix + "--stdin-filename\n" + file + "\n-\n"
	}
	for _, file := range []string{"sub/pyproject.toml", "data.toml"} {
		writeLintFile(t, repo, file, "key = 1\n")
	}
	p := stdtools.NewTombiProvider()
	p.Binary = lintStub(t, repo, `if [ "$5" = "--stdin-filename" ]; then
  test "$(cat)" = "# $6"
  echo "::warning file=$6,line=1::config diagnostic"
fi`)
	rc := domain.RepoContext{RepoRoot: repo, Checks: &domain.AutomationChecksPolicy{StaticAnalysis: &domain.StaticAnalysisPolicy{Mode: "advisory"}}}
	got, err := p.Run(context.Background(), append(configs, "sub/pyproject.toml", "data.toml"), rc)
	if err != nil || len(got) != len(configs) {
		t.Fatalf("config scans = %+v, %v", got, err)
	}
	for i, d := range got {
		if d.File != configs[i] || d.Rule != "tombi" || d.Severity != domain.SeverityWarning || !strings.Contains(d.Message, "config diagnostic") {
			t.Errorf("config diagnostic = %+v", d)
		}
		assertLintFile(t, repo, configs[i], "# "+configs[i]+"\n")
	}
	assertLintFile(t, repo, "args.log", args)
}
