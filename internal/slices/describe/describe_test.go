package describe_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/adapters/gitdiff"
	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/describe"
)

func TestDescribeCLIJSONAndText(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".github", "PULL_REQUEST_TEMPLATE.md"), []byte("## Summary\n\n## Verification\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := &configloader.Loader{
		UserConfigPath: filepath.Join(repo, "nonexistent-user.json"),
		EnvLookup:      func(string) string { return "" },
	}
	builder := func(_ domain.PreflightConfig, _ domain.RepoContext) []domain.CheckProvider {
		return []domain.CheckProvider{gitdiff.NewLineEndingsProvider()}
	}

	var stdout, stderr bytes.Buffer
	code := describe.RunCLI([]string{"--repo", repo, "--json"}, describe.CommandDeps{
		Describer:     loader,
		BuildProvider: builder,
		Renderer:      renderer.New(),
		Stdout:        &stdout,
		Stderr:        &stderr,
		WorkDir:       repo,
	})
	if code != domain.ExitOK {
		t.Fatalf("expected ExitOK, got %d; stderr=%s", code, stderr.String())
	}

	var report domain.DescribeReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid describe JSON: %v", err)
	}
	if len(report.Contract.Body.RequiredSections) != 2 || report.Contract.Body.RequiredSections[0] != "Summary" {
		t.Fatalf("unexpected sections: %+v", report.Contract.Body.RequiredSections)
	}
	if len(report.Providers) != 1 || report.Providers[0].ID != "line-endings" {
		t.Fatalf("unexpected providers: %+v", report.Providers)
	}

	// Text mode.
	stdout.Reset()
	code = describe.RunCLI([]string{"--repo", repo}, describe.CommandDeps{
		Describer:     loader,
		BuildProvider: builder,
		Renderer:      renderer.New(),
		Stdout:        &stdout,
		Stderr:        &stderr,
		WorkDir:       repo,
	})
	if code != domain.ExitOK || stdout.Len() == 0 {
		t.Fatalf("expected non-empty text output, code=%d", code)
	}
}

func BenchmarkDescribe(b *testing.B) {
	repo := b.TempDir()
	_ = os.MkdirAll(filepath.Join(repo, ".github"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, ".github", "PULL_REQUEST_TEMPLATE.md"), []byte("## Summary\n\n## Verification\n\n## Related\n"), 0o600)

	loader := &configloader.Loader{
		UserConfigPath: filepath.Join(repo, "nonexistent-user.json"),
		EnvLookup:      func(string) string { return "" },
	}
	builder := func(_ domain.PreflightConfig, _ domain.RepoContext) []domain.CheckProvider {
		return []domain.CheckProvider{gitdiff.NewLineEndingsProvider()}
	}
	r := renderer.New()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var out bytes.Buffer
		_ = describe.RunCLI([]string{"--repo", repo, "--json"}, describe.CommandDeps{
			Describer:     loader,
			BuildProvider: builder,
			Renderer:      r,
			Stdout:        &out,
			Stderr:        &out,
			WorkDir:       repo,
		})
	}
}
