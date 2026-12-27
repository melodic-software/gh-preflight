package prcontract_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/prcontract"
)

type stubDescriber struct {
	cfg     domain.PreflightConfig
	lastDir string
}

func (s *stubDescriber) Load(repoRoot string) (domain.PreflightConfig, error) {
	s.lastDir = repoRoot
	return s.cfg, nil
}

func TestRunScaffoldCLITextJSONAndChDir(t *testing.T) {
	base := t.TempDir()
	wt := filepath.Join(base, "worktree")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}

	contract := domain.DefaultPullRequestContract()
	contract.Body.RequiredSections = []string{"Summary", "Verification"}
	contract.Body.TemplateSource = "policy.json"

	desc := &stubDescriber{
		cfg: domain.PreflightConfig{
			RepoRoot: wt,
			Contract: contract,
		},
	}

	var out, errBuf bytes.Buffer
	code := prcontract.RunScaffoldCLI([]string{"-C", "worktree", "--json"}, prcontract.ScaffoldDeps{
		Describer: desc,
		Renderer:  renderer.New(),
		Stdout:    &out,
		Stderr:    &errBuf,
		WorkDir:   base,
	})
	if code != domain.ExitOK {
		t.Fatalf("RunScaffoldCLI exit=%d stderr=%s", code, errBuf.String())
	}
	if desc.lastDir != wt {
		t.Fatalf("Describer.Load dir = %q, want %q", desc.lastDir, wt)
	}

	var report domain.PullRequestScaffoldReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode scaffold JSON: %v\n%s", err, out.String())
	}
	if report.TemplateSource != "policy.json" {
		t.Fatalf("TemplateSource = %q, want policy.json", report.TemplateSource)
	}
	if !strings.Contains(report.Body, "## Summary") || !strings.Contains(report.Body, "## Verification") {
		t.Fatalf("unexpected scaffold body:\n%s", report.Body)
	}
}
