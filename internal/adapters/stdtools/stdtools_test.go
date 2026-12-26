package stdtools_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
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

	probes := []struct {
		name  string
		probe domain.CapabilityProbe
	}{
		{name: "actions-lock", probe: stdtools.NewActionsLockProvider().Probe(ctx, repoCtx)},
		{name: "ast-grep", probe: stdtools.NewAstGrepProvider().Probe(ctx, repoCtx)},
		{name: "markdownlint", probe: stdtools.NewMarkdownlintProvider().Probe(ctx, repoCtx)},
		{name: "editorconfig", probe: stdtools.NewEditorConfigProvider().Probe(ctx, repoCtx)},
	}
	for _, tc := range probes {
		if tc.probe.Available {
			t.Fatalf("expected %s unavailable without repo config, got %+v", tc.name, tc.probe)
		}
		if !strings.HasPrefix(tc.probe.Reason, "not-applicable") {
			t.Fatalf("expected %s not-applicable reason, got %+v", tc.name, tc.probe)
		}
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

func TestNonzeroToolExitWithEmptyStdoutFailsClosed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture uses POSIX sh")
	}
	tmp := t.TempDir()
	wfDir := filepath.Join(tmp, ".github", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, "ci.yml"), []byte("name: ci\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "sgconfig.yml"), []byte("ruleDirs: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Fake tool that handles --version cleanly (for ast-grep probe) and fails on scan/run with empty stdout + stderr message.
	fakeFailBin := filepath.Join(tmp, "fake-tool")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'ast-grep 0.50.0'; exit 0; fi\necho 'fatal config error' >&2\nexit 2\n"
	if err := os.WriteFile(fakeFailBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	// Fake non-ast-grep binary (simulating Linux /usr/bin/sg).
	fakeOtherSG := filepath.Join(tmp, "fake-shadow-sg")
	if err := os.WriteFile(fakeOtherSG, []byte("#!/bin/sh\necho 'Usage: sg [-c command]' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	repoCtx := domain.RepoContext{RepoRoot: tmp}
	ctx := context.Background()

	if diags, err := (&stdtools.ActionlintProvider{Binary: fakeFailBin}).Run(ctx, []string{".github/workflows/ci.yml"}, repoCtx); err != nil || len(diags) != 1 || diags[0].Severity != domain.SeverityError {
		t.Fatalf("actionlint nonzero empty-stdout should fail closed, got diags=%+v err=%v", diags, err)
	}
	if diags, err := (&stdtools.ZizmorProvider{Binary: fakeFailBin}).Run(ctx, []string{".github/workflows/ci.yml"}, repoCtx); err != nil || len(diags) != 1 || diags[0].Severity != domain.SeverityError {
		t.Fatalf("zizmor nonzero empty-stdout should fail closed, got diags=%+v err=%v", diags, err)
	}
	if diags, err := (&stdtools.AstGrepProvider{Binaries: []string{fakeFailBin}}).Run(ctx, []string{"main.go"}, repoCtx); err != nil || len(diags) != 1 || diags[0].Severity != domain.SeverityError {
		t.Fatalf("ast-grep nonzero empty-stdout should fail closed, got diags=%+v err=%v", diags, err)
	}
	if probe := (&stdtools.AstGrepProvider{Binaries: []string{fakeOtherSG}}).Probe(ctx, repoCtx); probe.Available {
		t.Fatalf("expected non-ast-grep sg binary to be rejected by Probe, got %+v", probe)
	}
}

func TestParseFastBuiltInLintersAndZizmorFastProfile(t *testing.T) {
	zDesc := stdtools.NewZizmorProvider().Descriptor()
	hasFast := false
	for _, p := range zDesc.Profiles {
		if p == domain.ProfileFast {
			hasFast = true
		}
	}
	if !hasFast {
		t.Fatalf("expected zizmor to run in fast profile, got %v", zDesc.Profiles)
	}

	typoWord := "t" + "eh"
	typoDiags := stdtools.ParseTyposJSON(`{"type":"typo","path":"./README.md","line_num":4,"typo":"` + typoWord + `","corrections":["the"]}`)
	if len(typoDiags) != 1 || typoDiags[0].File != "README.md" || typoDiags[0].Line != 4 {
		t.Fatalf("unexpected typos diagnostics: %+v", typoDiags)
	}

	scDiags, ok := stdtools.ParseShellCheckJSON1(`{"comments":[{"file":"./run.sh","line":7,"level":"warning","code":2086,"message":"Double quote."}]}`)
	if !ok || len(scDiags) != 1 || scDiags[0].Rule != "SC2086" || scDiags[0].File != "run.sh" {
		t.Fatalf("unexpected shellcheck diagnostics: ok=%t %+v", ok, scDiags)
	}

	mdDiags := stdtools.ParseMarkdownlintOutput(`docs/guide.md:12 error MD040/fenced-code-language Fenced code blocks should have a language specified`)
	if len(mdDiags) != 1 || mdDiags[0].File != "docs/guide.md" || mdDiags[0].Line != 12 || mdDiags[0].Rule != "MD040/fenced-code-language" {
		t.Fatalf("unexpected markdownlint diagnostics: %+v", mdDiags)
	}

	ecDiags := stdtools.ParseEditorConfigGCC(`pkg/app.go:9:1: error: Wrong indent`)
	if len(ecDiags) != 1 || ecDiags[0].File != "pkg/app.go" || ecDiags[0].Line != 9 {
		t.Fatalf("unexpected editorconfig diagnostics: %+v", ecDiags)
	}
}

func TestRunChecksExclusionsAndDisableToggles(t *testing.T) {
	kept := stdtools.FilterExcludedGlobs(
		[]string{
			"README.md",
			"components/glossary-policy/fixtures/bad/format-violations/GLOSSARY.md",
			"components/glossary-policy/README.md",
		},
		[]string{"components/**/fixtures/bad/**"},
	)
	if len(kept) != 2 || kept[0] != "README.md" || kept[1] != "components/glossary-policy/README.md" {
		t.Fatalf("FilterExcludedGlobs() = %v", kept)
	}

	dirKept := stdtools.FilterExcludedGlobs(
		[]string{"components/a/fixtures/bad/sample.txt", "components/a/good.txt"},
		[]string{"components/*/fixtures/bad/"},
	)
	if len(dirKept) != 1 || dirKept[0] != "components/a/good.txt" {
		t.Fatalf("FilterExcludedGlobs(dir suffix) = %v", dirKept)
	}

	repoDir := t.TempDir()
	badMd := filepath.Join(repoDir, "components", "x", "fixtures", "bad", "sample.md")
	if err := os.MkdirAll(filepath.Dir(badMd), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badMd, []byte("# bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".markdownlint-cli2.jsonc"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	falseVal := false
	disabledCtx := domain.RepoContext{
		RepoRoot: repoDir,
		Checks: &domain.AutomationChecksPolicy{
			RunChecks: &domain.AutomationRunChecksPolicy{
				Markdown:     &falseVal,
				Typos:        &falseVal,
				Editorconfig: &falseVal,
				Shellcheck:   &falseVal,
			},
		},
	}
	ctx := context.Background()
	if probe := stdtools.NewMarkdownlintProvider().Probe(ctx, disabledCtx); probe.Available {
		t.Fatalf("expected markdownlint disabled by automation config, got %+v", probe)
	}
	if probe := stdtools.NewTyposProvider().Probe(ctx, disabledCtx); probe.Available {
		t.Fatalf("expected typos disabled by automation config, got %+v", probe)
	}
	if probe := stdtools.NewEditorConfigProvider().Probe(ctx, disabledCtx); probe.Available {
		t.Fatalf("expected editorconfig disabled by automation config, got %+v", probe)
	}
	if probe := stdtools.NewShellCheckProvider().Probe(ctx, disabledCtx); probe.Available {
		t.Fatalf("expected shellcheck disabled by automation config, got %+v", probe)
	}

	// Excluded files short-circuit before running the binary, so a failing stub must never be invoked.
	if runtime.GOOS == "windows" {
		return
	}
	failBin := filepath.Join(repoDir, "fail-bin")
	if err := os.WriteFile(failBin, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	excludedCtx := domain.RepoContext{
		RepoRoot: repoDir,
		Checks: &domain.AutomationChecksPolicy{
			RunChecks: &domain.AutomationRunChecksPolicy{
				MarkdownExtraGlobs:  "!components/**/fixtures/bad/**",
				TyposExclude:        "components/*/fixtures/bad/",
				EditorconfigExclude: "components/[^/]+/fixtures/bad/",
			},
		},
	}
	badRel := "components/x/fixtures/bad/sample.md"
	if diags, err := (&stdtools.MarkdownlintProvider{Binary: failBin}).Run(ctx, []string{badRel}, excludedCtx); err != nil || len(diags) != 0 {
		t.Fatalf("markdownlint should exclude fixture file, got diags=%+v err=%v", diags, err)
	}
	if diags, err := (&stdtools.TyposProvider{Binary: failBin}).Run(ctx, []string{badRel}, excludedCtx); err != nil || len(diags) != 0 {
		t.Fatalf("typos should exclude fixture file, got diags=%+v err=%v", diags, err)
	}
	if diags, err := (&stdtools.EditorConfigProvider{Binary: failBin}).Run(ctx, []string{badRel}, excludedCtx); err != nil || len(diags) != 0 {
		t.Fatalf("editorconfig should exclude fixture file, got diags=%+v err=%v", diags, err)
	}
}
