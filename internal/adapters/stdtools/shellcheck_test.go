package stdtools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestShellCheckFollowsSourcedFiles(t *testing.T) {
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Skip("shellcheck is not on PATH")
	}
	repo := t.TempDir()
	scripts := filepath.Join(repo, "scripts")
	if err := os.MkdirAll(scripts, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"lib.sh": "#!/usr/bin/env bash\ngreeting=hello\nexport greeting\n",
		"followed.sh": "#!/usr/bin/env bash\ndir=$(dirname \"$0\")\n" +
			"# shellcheck source=lib.sh\nsource \"$dir/lib.sh\"\necho \"$greeting\"\n",
		"missing.sh": "#!/usr/bin/env bash\ndir=$(dirname \"$0\")\n" +
			"# shellcheck source=absent.sh\nsource \"$dir/absent.sh\"\n",
	} {
		if err := os.WriteFile(filepath.Join(scripts, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(file string) []domain.Diagnostic {
		t.Helper()
		diags, err := NewShellCheckProvider("", "").Run(
			context.Background(), []string{file}, domain.RepoContext{RepoRoot: repo})
		if err != nil {
			t.Fatal(err)
		}
		return diags
	}

	if diags := run("scripts/followed.sh"); len(diags) != 0 {
		t.Errorf("a sourced file that exists must be followed, got %+v", diags)
	}
	if diags := run("scripts/missing.sh"); len(diags) != 1 || diags[0].Rule != "SC1091" {
		t.Errorf("a sourced file that is missing must still be reported as SC1091, got %+v", diags)
	}
}

func TestShellCheckPolicyAgainstInstalledShellCheck(t *testing.T) {
	version, err := exec.Command("shellcheck", "--help").CombinedOutput()
	if errors.Is(err, exec.ErrNotFound) {
		t.Skip("shellcheck is not on PATH")
	}
	if !strings.Contains(string(version), "--rcfile") {
		t.Skip("shellcheck is older than 0.10.0 and has no --rcfile")
	}
	repo := t.TempDir()
	policy := filepath.Join(t.TempDir(), "shellcheckrc")
	for path, body := range map[string]string{
		filepath.Join(repo, "a.sh"): "#!/usr/bin/env bash\necho '$HOME'\necho \"$HOME\"\n",
		policy:                      "disable=SC2016\nenable=require-variable-braces\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(policyPath string) []domain.Diagnostic {
		t.Helper()
		diags, err := NewShellCheckProvider("", policyPath).Run(
			context.Background(), []string{"a.sh"}, domain.RepoContext{RepoRoot: repo})
		if err != nil {
			t.Fatal(err)
		}
		return diags
	}
	if diags := run(""); len(diags) != 1 || diags[0].Rule != "SC2016" {
		t.Fatalf("expected SC2016 without the policy, got %+v", diags)
	}
	if diags := run(policy); len(diags) != 1 || diags[0].Rule != "SC2250" {
		t.Fatalf("expected the policy to disable SC2016 and enable SC2250, got %+v", diags)
	}
	if diags := run(policy + ".missing"); len(diags) == 0 {
		t.Fatal("expected an error for a missing policy file")
	}
}

func TestShellCheckRunsFilesAtTheSameTimeAndKeepsTheirOrder(t *testing.T) {
	dir := t.TempDir()
	bin := writeStub(t, dir, `for file; do :; done
case "$file" in
first.sh) read -r _ < second-started ;;
second.sh) echo > second-started ;;
esac
echo "{\"comments\":[{\"file\":\"$file\",\"line\":1,\"code\":2086,\"message\":\"m\"}]}"
exit 1`)
	if err := exec.Command("mkfifo", filepath.Join(dir, "second-started")).Run(); err != nil {
		t.Fatal(err)
	}
	files := []string{"first.sh", "second.sh"}
	for _, file := range files {
		writeFixture(t, dir, file, "echo $x\n")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	provider := NewShellCheckProvider("", "")
	provider.Binary = bin
	diags, err := provider.Run(ctx, files, domain.RepoContext{RepoRoot: dir, ProcessLimit: 2})
	if err != nil || len(diags) != 2 || diags[0].File != files[0] || diags[1].File != files[1] {
		t.Fatalf("Run() = %+v, %v, want one finding for each of %q in this order", diags, err, files)
	}
}

func TestShellCheckReportsEachFailureOnceAndTheFindingsOfTheOtherFiles(t *testing.T) {
	dir := t.TempDir()
	provider := NewShellCheckProvider("", "")
	provider.Binary = writeStub(t, dir, `for file; do :; done
if [ "$file" != last.sh ]; then echo "no policy" >&2; exit 2; fi
echo '{"comments":[{"file":"last.sh","line":1,"code":2086,"message":"m"}]}'
exit 1`)
	files := []string{"first.sh", "second.sh", "last.sh"}
	for _, file := range files {
		writeFixture(t, dir, file, "echo $x\n")
	}
	diags := runProvider(t, provider.Run, dir, files...)
	if len(diags) != 2 || !strings.Contains(diags[0].Message, "no policy") || diags[1].File != "last.sh" {
		t.Fatalf("Run() = %+v, want the failure once and then the finding in last.sh", diags)
	}
}

func TestShellCheckPolicyFallback(t *testing.T) {
	got := verifyPolicyFallback(t, policyFallbackCase{
		file:       "s%d.sh",
		candidates: []string{".shellcheckrc", "shellcheckrc"},
		flag:       []string{"--rcfile=/policies/shellcheckrc"},
		run: func(bin string) providerRun {
			p := NewShellCheckProvider("", "/policies/shellcheckrc")
			p.Binary = bin
			return p.Run
		},
	})
	if got != 3 {
		t.Fatalf("checked %d cases, want 3", got)
	}
}
