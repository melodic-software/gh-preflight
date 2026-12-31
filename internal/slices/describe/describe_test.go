package describe_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/adapters/gitdiff"
	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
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

func TestDescribeShowsOneCheck(t *testing.T) {
	repo := t.TempDir()
	deps := func(stdout, stderr *bytes.Buffer) describe.CommandDeps {
		return describe.CommandDeps{
			Describer: &configloader.Loader{
				UserConfigPath: filepath.Join(repo, "nonexistent-user.json"),
				EnvLookup:      func(string) string { return "" },
			},
			BuildProvider: func(_ domain.PreflightConfig, _ domain.RepoContext) []domain.CheckProvider {
				return []domain.CheckProvider{gitdiff.NewLineEndingsProvider(), stdtools.NewJSONSyntaxProvider()}
			},
			Renderer: renderer.New(),
			Stdout:   stdout,
			Stderr:   stderr,
			WorkDir:  repo,
		}
	}

	var stdout, stderr bytes.Buffer
	if code := describe.RunCLI([]string{"--check", "line-endings", "--json"}, deps(&stdout, &stderr)); code != domain.ExitOK {
		t.Fatalf("describe --check line-endings: exit=%d stderr=%s", code, stderr.String())
	}
	var report domain.DescribeReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid describe JSON: %v", err)
	}
	if len(report.Providers) != 1 || report.Providers[0].ID != "line-endings" {
		t.Fatalf("expected only line-endings, got %+v", report.Providers)
	}

	stdout.Reset()
	if code := describe.RunCLI([]string{"--check", "nosuch"}, deps(&stdout, &stderr)); code != domain.ExitConfigError {
		t.Fatalf("describe --check nosuch: exit=%d", code)
	}
	if !strings.Contains(stderr.String(), `"nosuch"`) {
		t.Fatalf("the error does not name the ID: %s", stderr.String())
	}
}

func TestDescribeProjectsAutomationAndBindings(t *testing.T) {
	repo := t.TempDir()
	userDir := t.TempDir()
	automation := `{
  "schemaVersion": 1,
  "workTracking": { "provider": "github-issues", "statusField": "Status" },
  "workAdmission": { "enabled": true, "lowWater": 2, "highWater": 8, "bypassTags": ["hotfix"] },
  "stages": { "review": { "enabled": true, "mode": "enforcing" } },
  "capabilities": {
    "code-worker": { "enabled": true, "allowedEffects": ["read-only", "branch-push"] }
  }
}`
	if err := os.WriteFile(filepath.Join(repo, "automation.json"), []byte(automation), 0o600); err != nil {
		t.Fatal(err)
	}
	userCfgPath := filepath.Join(userDir, "config.json")
	userCfg := `{
  "issueBodyContract": "issue-body.json",
  "dispatchBindings": {
    "audit": { "provider": "actions", "workflow": "audit.yml" }
  }
}`
	if err := os.WriteFile(userCfgPath, []byte(userCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := &configloader.Loader{
		UserConfigPath: userCfgPath,
		EnvLookup:      func(string) string { return "" },
	}

	var stdout, stderr bytes.Buffer
	code := describe.RunCLI([]string{"--repo", repo, "--json"}, describe.CommandDeps{
		Describer: loader,
		Renderer:  renderer.New(),
		Stdout:    &stdout,
		Stderr:    &stderr,
		WorkDir:   repo,
	})
	if code != domain.ExitOK {
		t.Fatalf("describe --json exit=%d stderr=%s", code, stderr.String())
	}

	var report domain.DescribeReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid describe JSON: %v", err)
	}
	if report.Automation == nil || !report.Automation.Present {
		t.Fatalf("expected automation in JSON report")
	}
	if report.Automation.WorkTracking == nil || report.Automation.WorkTracking.StatusField != "Status" {
		t.Fatalf("unexpected workTracking: %+v", report.Automation.WorkTracking)
	}
	if report.Automation.WorkAdmission == nil || *report.Automation.WorkAdmission.HighWater != 8 {
		t.Fatalf("unexpected workAdmission: %+v", report.Automation.WorkAdmission)
	}
	if _, ok := report.DispatchBindings["audit"]; !ok {
		t.Fatalf("expected dispatchBindings.audit in JSON report")
	}

	stdout.Reset()
	code = describe.RunCLI([]string{"--repo", repo}, describe.CommandDeps{
		Describer: loader,
		Renderer:  renderer.New(),
		Stdout:    &stdout,
		Stderr:    &stderr,
		WorkDir:   repo,
	})
	if code != domain.ExitOK {
		t.Fatalf("describe text exit=%d stderr=%s", code, stderr.String())
	}
	text := stdout.String()
	for _, want := range []string{"Automation", "workTracking: provider=github-issues, statusField=Status", "workAdmission: enabled=true, lowWater=2, highWater=8, bypassTags=hotfix", "code-worker: enabled (effects: read-only, branch-push)", "audit -> audit.yml"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q in text output:\n%s", want, text)
		}
	}
}

func TestDescribeRendersAcceptsRevertDisallowedAndHonorsDepsTrust(t *testing.T) {
	repo := t.TempDir()
	preflightJSON := `{
  "schemaVersion": "preflight.provider.v1",
  "prContract": {
    "types": ["feat", "fix"],
    "acceptsRevert": false
  },
  "providers": [
    { "id": "repo-custom", "command": ["true"], "matchGlobs": ["**/*"] }
  ]
}`
	if err := os.WriteFile(filepath.Join(repo, ".preflight.json"), []byte(preflightJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := &configloader.Loader{
		UserConfigPath: filepath.Join(repo, "nonexistent-user.json"),
		EnvLookup:      func(string) string { return "" },
	}
	var capturedTrust bool
	builder := func(_ domain.PreflightConfig, repoCtx domain.RepoContext) []domain.CheckProvider {
		capturedTrust = repoCtx.TrustRepoProviders
		return nil
	}

	var stdout, stderr bytes.Buffer
	code := describe.RunCLI([]string{"--repo", repo}, describe.CommandDeps{
		Describer:          loader,
		BuildProvider:      builder,
		Renderer:           renderer.New(),
		Stdout:             &stdout,
		Stderr:             &stderr,
		WorkDir:            repo,
		TrustRepoProviders: true,
	})
	if code != domain.ExitOK {
		t.Fatalf("describe exit=%d stderr=%s", code, stderr.String())
	}
	if !capturedTrust {
		t.Fatalf("expected TrustRepoProviders=true from CommandDeps propagated to RepoContext")
	}
	if !strings.Contains(stdout.String(), `Revert "..." disallowed`) {
		t.Fatalf("expected Revert disallowed in describe output:\n%s", stdout.String())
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
