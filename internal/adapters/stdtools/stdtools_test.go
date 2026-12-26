package stdtools_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestMatchGlobs(t *testing.T) {
	files := []string{
		".github/workflows/ci.yml",
		".github/workflows/release.yaml",
		".github/workflows/actions.lock",
		".github/actions/setup/action.yml",
		"scripts/build.ps1",
		"internal/app/main.go",
		"README.md",
	}

	got := stdtools.MatchGlobs(files, []string{
		".github/workflows/*.{yml,yaml}",
		".github/actions/**/action.{yml,yaml}",
	})
	want := []string{
		".github/workflows/ci.yml",
		".github/workflows/release.yaml",
		".github/actions/setup/action.yml",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MatchGlobs() = %v, want %v", got, want)
	}

	psGot := stdtools.MatchGlobs(files, []string{"**/*.{ps1,psm1,psd1}"})
	if !reflect.DeepEqual(psGot, []string{"scripts/build.ps1"}) {
		t.Fatalf("pssa glob = %v, want [scripts/build.ps1]", psGot)
	}
}

func TestCapabilityUnavailableDegradation(t *testing.T) {
	tmp := t.TempDir()
	// Create actions.lock and sgconfig.yml so not-applicable is bypassed and binary lookup runs.
	if err := os.MkdirAll(filepath.Join(tmp, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".github", "workflows", "actions.lock"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "sgconfig.yml"), []byte("ruleDirs: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	repoCtx := domain.RepoContext{RepoRoot: tmp}

	providers := []domain.CheckProvider{
		&stdtools.ActionsLockProvider{Binary: "nonexistent-gh-binary-xyz"},
		&stdtools.ActionlintProvider{Binary: "nonexistent-actionlint-xyz"},
		&stdtools.ZizmorProvider{Binary: "nonexistent-zizmor-xyz"},
		&stdtools.AstGrepProvider{Binaries: []string{"nonexistent-sg-xyz"}},
		&stdtools.PowerShellAnalyzerProvider{Binary: "nonexistent-pwsh-xyz"},
	}

	for _, p := range providers {
		probe := p.Probe(ctx, repoCtx)
		if probe.Available {
			t.Fatalf("%s: expected Available=false for missing binary", p.Descriptor().ID)
		}
		if !strings.HasPrefix(probe.Reason, domain.CapabilityReasonUnavailable) {
			t.Fatalf("%s: expected reason prefixed with %q, got %q", p.Descriptor().ID, domain.CapabilityReasonUnavailable, probe.Reason)
		}
		if strings.Contains(probe.Reason, "exec:") || strings.Contains(probe.Reason, "no such file") {
			t.Fatalf("%s: probe leaked raw OS error: %q", p.Descriptor().ID, probe.Reason)
		}
	}
}

func TestNotApplicableWithoutRepoConfig(t *testing.T) {
	emptyRepo := t.TempDir()
	ctx := context.Background()
	repoCtx := domain.RepoContext{RepoRoot: emptyRepo}

	if probe := stdtools.NewActionsLockProvider().Probe(ctx, repoCtx); probe.Available || !strings.HasPrefix(probe.Reason, "not-applicable") {
		t.Fatalf("expected actions-lock not-applicable without actions.lock, got %+v", probe)
	}
	if probe := stdtools.NewAstGrepProvider().Probe(ctx, repoCtx); probe.Available || !strings.HasPrefix(probe.Reason, "not-applicable") {
		t.Fatalf("expected ast-grep not-applicable without sgconfig.yml, got %+v", probe)
	}
}

func TestStdtoolsParsers(t *testing.T) {
	alDiags, ok := stdtools.ParseActionlintJSON(`[{"message":"unknown field","filepath":".github/workflows/ci.yml","line":12,"column":3,"kind":"syntax-check"}]`)
	if !ok || len(alDiags) != 1 || alDiags[0].Line != 12 || alDiags[0].Rule != "syntax-check" {
		t.Fatalf("ParseActionlintJSON got ok=%t diags=%+v", ok, alDiags)
	}

	zizDiags, ok := stdtools.ParseZizmorJSON(`[{"ident":"unpinned-uses","desc":"unpinned action","url":"https://example.invalid/z","determinations":{"severity":"High"},"locations":[{"symbolic":{"key":{"Local":{"verbatim_path":".github/workflows/ci.yml"}}},"concrete":{"location":{"start_point":{"row":9}}}}]}]`)
	if !ok || len(zizDiags) != 1 || zizDiags[0].Line != 10 || zizDiags[0].Severity != domain.SeverityError {
		t.Fatalf("ParseZizmorJSON got ok=%t diags=%+v", ok, zizDiags)
	}

	sgDiags, ok := stdtools.ParseAstGrepJSON(`[{"ruleId":"no-eval","severity":"warning","message":"avoid eval","file":"src/app.js","range":{"start":{"line":4}}}]`)
	if !ok || len(sgDiags) != 1 || sgDiags[0].Line != 5 || sgDiags[0].Severity != domain.SeverityWarning {
		t.Fatalf("ParseAstGrepJSON got ok=%t diags=%+v", ok, sgDiags)
	}

	pssaDiags, err := stdtools.ParsePSSAJSON(`[{"file":"/abs/scripts/a.ps1","line":3,"rule":"PSAvoidUsingWriteHost","severity":"Warning","message":"Avoid Write-Host"}]`, map[string]string{"/abs/scripts/a.ps1": "scripts/a.ps1"})
	if err != nil || len(pssaDiags) != 1 || pssaDiags[0].File != "scripts/a.ps1" || pssaDiags[0].Line != 3 {
		t.Fatalf("ParsePSSAJSON got err=%v diags=%+v", err, pssaDiags)
	}

	lockDiags := stdtools.ParseActionsLockOutput(`{"valid":false,"findings":[{"workflow":".github/workflows/ci.yml","category":"unpinned-action","severity":"error","dependency":"actions/checkout@main","detail":"missing lock entry","remediation":"run gh actions-lock"}]}`, "", 1)
	if len(lockDiags) != 1 || lockDiags[0].File != ".github/workflows/ci.yml" || lockDiags[0].Rule != "unpinned-action" || !strings.Contains(lockDiags[0].Message, "actions/checkout@main") {
		t.Fatalf("ParseActionsLockOutput got %+v", lockDiags)
	}
}
