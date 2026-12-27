package stdtools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestTyposProviderPassesExcludesAndBaselineToTypos(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stub uses POSIX sh")
	}
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "notes.txt"), []byte("notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recorded := filepath.Join(tmp, "recorded-args")
	stub := filepath.Join(tmp, "fake-typos")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"" + recorded + "\"\n"
	if err := os.WriteFile(stub, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		baseline string
		want     []string
	}{
		{"no baseline", "", []string{"--format", "json", "--force-exclude", "--", "notes.txt"}},
		{"baseline", "/policies/typos.toml", []string{"--format", "json", "--force-exclude", "--config", "/policies/typos.toml", "--", "notes.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := NewTyposProvider(tc.baseline)
			provider.Binary = stub
			diags, err := provider.Run(context.Background(), []string{"notes.txt"}, domain.RepoContext{RepoRoot: tmp})
			if err != nil || len(diags) != 0 {
				t.Fatalf("Run() = %+v, %v, want no findings", diags, err)
			}
			raw, err := os.ReadFile(recorded)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Split(strings.TrimSpace(string(raw)), "\n"); !slices.Equal(got, tc.want) {
				t.Errorf("typos arguments = %q, want %q", got, tc.want)
			}
		})
	}
}

// Runs the installed typos: a stub cannot show how typos treats a named file.
func TestTyposProviderAgainstInstalledTypos(t *testing.T) {
	if _, ok := lookupBinary(typosDefaultBin); !ok {
		t.Skip("typos is not on PATH")
	}
	misspelled := "t" + "eh"
	tmp := t.TempDir()
	write := func(name string, body string) string {
		t.Helper()
		full := filepath.Join(tmp, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return full
	}
	write("_typos.toml", "[files]\nextend-exclude = [\"generated/\"]\n")
	write("generated/out.ts", "// "+misspelled+"\n")
	write("picture.png", "\x89PNG\r\n\x1a\n\x00\x00 "+misspelled+" \x00")
	write("src/app.ts", "// "+misspelled+"\n")
	write(".hidden/app.ts", "// "+misspelled+"\n")
	files := []string{".hidden/app.ts", "generated/out.ts", "picture.png", "src/app.ts"}
	allowing := write("policies/allowing.toml", "[default.extend-words]\n"+misspelled+" = \""+misspelled+"\"\n")

	run := func(baseline string) []domain.Diagnostic {
		t.Helper()
		diags, err := NewTyposProvider(baseline).Run(context.Background(), files, domain.RepoContext{RepoRoot: tmp})
		if err != nil {
			t.Fatal(err)
		}
		return diags
	}

	var found []string
	for _, diag := range run("") {
		found = append(found, diag.File)
	}
	if want := []string{".hidden/app.ts", "src/app.ts"}; !slices.Equal(found, want) {
		t.Errorf("findings in %q, want %q", found, want)
	}
	if diags := run(allowing); len(diags) != 0 {
		t.Errorf("the baseline allows the word, got %+v", diags)
	}
	for _, baseline := range []string{filepath.Join(tmp, "missing.toml"), write("policies/broken.toml", "[files\n")} {
		diags := run(baseline)
		if len(diags) != 1 || diags[0].Severity != domain.SeverityError || !strings.Contains(diags[0].Message, "typos failed") {
			t.Errorf("baseline %s: got %+v, want one error", filepath.Base(baseline), diags)
		}
	}
}
