package stdtools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

type providerRun func(context.Context, []string, domain.RepoContext) ([]domain.Diagnostic, error)

type policyFallbackCase struct {
	file       string
	candidates []string
	flag       []string
	run        func(bin string) providerRun
}

func writeFixture(t *testing.T, root string, name string, body string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return full
}

func writeStub(t *testing.T, dir string, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script stub uses POSIX sh")
	}
	stub := filepath.Join(dir, "stub-tool")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return stub
}

func runProvider(t *testing.T, run providerRun, root string, files ...string) []domain.Diagnostic {
	t.Helper()
	diags, err := run(context.Background(), files, domain.RepoContext{RepoRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	return diags
}

func verifyPolicyFallback(t *testing.T, tc policyFallbackCase) int {
	t.Helper()
	ownConfigs := append([]string{""}, tc.candidates...)
	for _, own := range ownConfigs {
		t.Run("repo config "+own, func(t *testing.T) { verifyPolicyFlag(t, tc, own) })
	}
	return len(ownConfigs)
}

func verifyPolicyFlag(t *testing.T, tc policyFallbackCase, ownConfig string) {
	t.Helper()
	tmp := t.TempDir()
	files := make([]string, commandBatchSize+1)
	for i := range files {
		files[i] = fmt.Sprintf(tc.file, i)
		writeFixture(t, tmp, files[i], "x\n")
	}
	if ownConfig != "" {
		writeFixture(t, tmp, ownConfig, "\n")
	}
	recorded := filepath.Join(tmp, "recorded-args")
	stub := writeStub(t, tmp, "echo \"$*\" >> \""+recorded+"\"\necho '[]'")
	runProvider(t, tc.run(stub), tmp, files...)

	raw, err := os.ReadFile(recorded)
	if err != nil {
		t.Fatal(err)
	}
	batches := strings.Split(strings.TrimSpace(string(raw)), "\n")
	flag := strings.Join(tc.flag, " ")
	var checkedFiles []string
	for _, batch := range batches {
		options, batchFiles, _ := strings.Cut(batch, " -- ")
		checkedFiles = append(checkedFiles, strings.Fields(batchFiles)...)
		if got := strings.Contains(options, flag); got != (ownConfig == "") {
			t.Errorf("policy flag %q present=%t in %q", flag, got, options)
		}
	}
	slices.Sort(files)
	slices.Sort(checkedFiles)
	if len(batches) < 2 || !slices.Equal(checkedFiles, files) {
		t.Fatalf("%d batches got %d files, want each of the %d files once in at least 2 batches", len(batches), len(checkedFiles), len(files))
	}
}
