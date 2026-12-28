package stdtools_test

import (
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestHadolintProvider(t *testing.T) {
	t.Parallel()
	checkStaticProvider(t, stdtools.NewHadolintProvider(""), "hadolint",
		[]string{"Dockerfile", "src/Dockerfile.dev", "app.Dockerfile", "build/app.dockerfile", "Dockerfile.ci.test"},
		[]string{"dockerfile", "Containerfile", ".Dockerfile", "Dockerfile.", "foo.DOCKERFILE", "Dockerfile.dev/x", "fooDockerfile"})

	repo := t.TempDir()
	config := writeLintFile(t, t.TempDir(), ".hadolint.yaml", "ignored: []")
	p := stdtools.NewHadolintProvider(config)
	checkCleanRun(t, p, repo, cleanScan{
		file: "--ignore=DL3006.Dockerfile", content: "FROM alpine:3.18\n", script: "echo '[]'",
		args: []string{"-f", "json", "--config", config},
	})

	writeLintFile(t, repo, "Dockerfile", "FROM alpine\n")
	p.Binary = lintStub(t, repo, `echo '[{"code":"DL3006","column":1,"file":"Dockerfile","level":"warning","line":1,"message":"Always tag the version of an image explicitly"}]'
exit 1`)
	want := domain.Diagnostic{
		CheckID: "hadolint", File: "Dockerfile", Line: 1, Rule: "DL3006",
		Message: "Always tag the version of an image explicitly", Severity: domain.SeverityError,
	}
	if got := singleFinding(t, p, repo, want.File); got != want {
		t.Fatalf("finding = %+v, want %+v", got, want)
	}
}
