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
	file       string // fmt pattern for the matched files
	candidates []string
	flag       []string // arguments that carry the policy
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

// assertPolicyFallback checks that every batch carries the policy flag, and that each
// repository config file suppresses it.
func assertPolicyFallback(t *testing.T, tc policyFallbackCase) {
	t.Helper()
	for _, own := range append([]string{""}, tc.candidates...) {
		t.Run("repo config "+own, func(t *testing.T) {
			tmp := t.TempDir()
			files := make([]string, commandBatchSize+1)
			for i := range files {
				files[i] = fmt.Sprintf(tc.file, i)
				writeFixture(t, tmp, files[i], "x\n")
			}
			if own != "" {
				writeFixture(t, tmp, own, "\n")
			}
			recorded := filepath.Join(tmp, "recorded-args")
			// One line of arguments per batch; exit 0 with an empty JSON list.
			stub := writeStub(t, tmp, "echo \"$*\" >> \""+recorded+"\"\necho '[]'")
			runProvider(t, tc.run(stub), tmp, files...)

			raw, err := os.ReadFile(recorded)
			if err != nil {
				t.Fatal(err)
			}
			batches := strings.Split(strings.TrimSpace(string(raw)), "\n")
			if len(batches) != 2 {
				t.Fatalf("got %d batches, want 2", len(batches))
			}
			flag := strings.Join(tc.flag, " ")
			for _, batch := range batches {
				args := strings.Fields(batch)
				before := args[:slices.Index(args, "--")]
				if got := strings.Contains(strings.Join(before, " "), flag); got != (own == "") {
					t.Errorf("policy flag %q present=%t in %q", flag, got, before)
				}
			}
		})
	}
}
