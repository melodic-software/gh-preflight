package stdtools_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestShfmtProviderDescriptorAndMatching(t *testing.T) {
	t.Parallel()

	p := stdtools.NewShfmtProvider("")
	desc := p.Descriptor()
	if desc.ID != "shfmt" {
		t.Fatalf("Descriptor().ID = %q, want shfmt", desc.ID)
	}
	if desc.External || !desc.Trusted {
		t.Fatalf("unexpected trust metadata: %+v", desc)
	}

	matched := p.MatchFiles([]string{
		"scripts/pre-pr-check.sh",
		"hooks/setup.bash",
		"README.md",
		"cmd/main.go",
	})
	if len(matched) != 2 || matched[0] != "scripts/pre-pr-check.sh" || matched[1] != "hooks/setup.bash" {
		t.Fatalf("MatchFiles() = %v", matched)
	}
}

func TestShfmtProviderProbe(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir := t.TempDir()

	falseVal := false
	disabledCtx := domain.RepoContext{
		RepoRoot: repoDir,
		Checks: &domain.AutomationChecksPolicy{
			RunChecks: &domain.AutomationRunChecksPolicy{
				Shfmt: &falseVal,
			},
		},
	}
	if probe := stdtools.NewShfmtProvider("").Probe(ctx, disabledCtx); probe.Available || !strings.Contains(probe.Reason, "disabled") {
		t.Fatalf("expected shfmt disabled by automation config, got %+v", probe)
	}

	missingProvider := &stdtools.ShfmtProvider{Binary: "nonexistent-shfmt-binary-for-test"}
	probe := missingProvider.Probe(ctx, domain.RepoContext{RepoRoot: repoDir})
	if probe.Available || !strings.Contains(probe.Reason, domain.CapabilityReasonUnavailable) {
		t.Fatalf("expected capability-unavailable when binary missing, got %+v", probe)
	}
	_, runErr := missingProvider.Run(ctx, []string{"scripts/a.sh"}, domain.RepoContext{RepoRoot: repoDir})
	if runErr == nil {
		t.Fatalf("expected CapabilityUnavailableError when binary missing")
	}
	var capErr *domain.CapabilityUnavailableError
	if !errors.As(runErr, &capErr) {
		t.Fatalf("expected CapabilityUnavailableError, got %T: %v", runErr, runErr)
	}
}

func TestParseShfmtOutput(t *testing.T) {
	t.Parallel()

	stdout := strings.Join([]string{
		"diff scripts/a.sh.orig scripts/a.sh",
		"--- scripts/a.sh.orig",
		"+++ scripts/a.sh",
		"@@ -2,3 +2,3 @@",
		" if true; then",
		"-echo hi",
		"+  echo hi",
		" fi",
		"diff dir/my script.sh.orig dir/my script.sh",
		"--- dir/my script.sh.orig",
		"+++ dir/my script.sh",
		"@@ -10,2 +10,2 @@",
		"-echo x",
		"+  echo x",
	}, "\n")
	stderr := "./broken.sh:4:9: `then` must be followed by a statement list\n"

	diags := stdtools.ParseShfmtOutput(stdout, stderr)
	if len(diags) != 3 {
		t.Fatalf("ParseShfmtOutput() len = %d, want 3: %+v", len(diags), diags)
	}
	if diags[0].Rule != "shfmt-format" || diags[0].File != "scripts/a.sh" || diags[0].Line != 2 {
		t.Fatalf("unexpected first diagnostic: %+v", diags[0])
	}
	if diags[1].Rule != "shfmt-format" || diags[1].File != "dir/my script.sh" || diags[1].Line != 10 {
		t.Fatalf("unexpected second diagnostic (space in path): %+v", diags[1])
	}
	if diags[2].Rule != "shfmt-syntax" || diags[2].File != "broken.sh" || diags[2].Line != 4 || !strings.Contains(diags[2].Message, "statement list") {
		t.Fatalf("unexpected syntax diagnostic: %+v", diags[2])
	}

	if empty := stdtools.ParseShfmtOutput("", ""); len(empty) != 0 {
		t.Fatalf("expected empty diagnostics, got %+v", empty)
	}
}

func TestShfmtProviderRunArgContractAndReadOnly(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell stub test is POSIX-only")
	}

	repoDir := t.TempDir()
	scriptRel := "scripts/sample.sh"
	scriptPath := filepath.Join(repoDir, filepath.FromSlash(scriptRel))
	if err := os.MkdirAll(filepath.Dir(scriptPath), 0o755); err != nil {
		t.Fatal(err)
	}
	originalContent := "#!/usr/bin/env bash\nif true; then\necho hi\nfi\n"
	if err := os.WriteFile(scriptPath, []byte(originalContent), 0o600); err != nil {
		t.Fatal(err)
	}

	argsLog := filepath.Join(repoDir, "args.log")
	stubBin := filepath.Join(repoDir, "fake-shfmt")
	stubScript := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"" + argsLog + "\"\n" +
		"cat <<'EOF'\n" +
		"diff scripts/sample.sh.orig scripts/sample.sh\n" +
		"--- scripts/sample.sh.orig\n" +
		"+++ scripts/sample.sh\n" +
		"@@ -1,4 +1,4 @@\n" +
		" #!/usr/bin/env bash\n" +
		" if true; then\n" +
		"-echo hi\n" +
		"+  echo hi\n" +
		" fi\n" +
		"EOF\n" +
		"exit 1\n"
	if err := os.WriteFile(stubBin, []byte(stubScript), 0o700); err != nil {
		t.Fatal(err)
	}

	p := &stdtools.ShfmtProvider{Binary: stubBin}
	diags, err := p.Run(context.Background(), []string{scriptRel}, domain.RepoContext{RepoRoot: repoDir})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(diags) != 1 || diags[0].File != scriptRel || diags[0].Rule != "shfmt-format" {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}

	rawArgs, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read args log: %v", err)
	}
	gotArgs := strings.Split(strings.TrimSpace(string(rawArgs)), "\n")
	wantArgs := []string{"-d", "--", scriptRel}
	if len(gotArgs) != len(wantArgs) {
		t.Fatalf("shfmt args = %v, want %v (must not pass printer flags like -i/-ci/-bn)", gotArgs, wantArgs)
	}
	for i := range wantArgs {
		if gotArgs[i] != wantArgs[i] {
			t.Fatalf("shfmt arg[%d] = %q, want %q", i, gotArgs[i], wantArgs[i])
		}
	}

	afterBytes, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBytes) != originalContent {
		t.Fatalf("shfmt provider mutated file on disk")
	}
}

func TestShfmtProviderRunWithRealBinaryRespectsEditorConfig(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("shfmt"); err != nil {
		t.Skip("shfmt not installed on PATH")
	}

	repoDir := t.TempDir()
	editorconfig := "root = true\n\n[*.sh]\nindent_style = space\nindent_size = 2\n"
	if err := os.WriteFile(filepath.Join(repoDir, ".editorconfig"), []byte(editorconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	goodContent := "#!/usr/bin/env bash\nif true; then\n  echo ok\nfi\n"
	badContent := "#!/usr/bin/env bash\nif true; then\necho bad\nfi\n"
	if err := os.WriteFile(filepath.Join(repoDir, "good.sh"), []byte(goodContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "bad.sh"), []byte(badContent), 0o600); err != nil {
		t.Fatal(err)
	}

	p := stdtools.NewShfmtProvider("")
	repoCtx := domain.RepoContext{RepoRoot: repoDir}

	diags, err := p.Run(context.Background(), []string{"good.sh"}, repoCtx)
	if err != nil || len(diags) != 0 {
		t.Fatalf("expected 0 diagnostics for editorconfig-formatted script, got diags=%+v err=%v", diags, err)
	}

	diags, err = p.Run(context.Background(), []string{"bad.sh"}, repoCtx)
	if err != nil {
		t.Fatalf("Run(bad.sh) err = %v", err)
	}
	if len(diags) != 1 || diags[0].File != "bad.sh" || diags[0].Rule != "shfmt-format" {
		t.Fatalf("expected 1 shfmt-format diagnostic for bad.sh, got %+v", diags)
	}
	afterBad, err := os.ReadFile(filepath.Join(repoDir, "bad.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBad) != badContent {
		t.Fatalf("real shfmt run must stay read-only, file content changed")
	}
}

func TestParseShfmtOutputReadsOnlyTheHeaderOfEachDiff(t *testing.T) {
	stdout := strings.Join([]string{
		"diff no-header.sh.orig no-header.sh",
		"diff a.sh.orig a.sh",
		"--- a.sh.orig\t2026-12-30",
		"+++ a.sh\t2026-12-30",
		"@@ -7,2 +7,2 @@",
		"-  ++ x",
		"+++ x",
		"@@ -20,2 +20,2 @@",
	}, "\r\n")
	diags := stdtools.ParseShfmtOutput(stdout, "")
	if len(diags) != 1 || diags[0].File != "a.sh" || diags[0].Line != 7 {
		t.Fatalf("got %+v, want one finding at a.sh:7", diags)
	}
}
