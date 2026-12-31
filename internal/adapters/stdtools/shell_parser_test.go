package stdtools_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestBashParserReportsTheSyntaxError(t *testing.T) {
	for name, tc := range map[string]struct {
		script   string
		wantLine int
		wantText string
	}{
		"valid":                      {script: "if true; then\n  echo a | tee b\nfi\n"},
		"empty":                      {script: "\n"},
		"extended pattern":           {script: "shopt -s extglob\nls !(a|b)\n"},
		"unexpected token":           {"echo a\nif true; do\n", 2, "syntax error near unexpected token `do'"},
		"placeholder at the end":     {"gh issue view <number>\n", 1, "syntax error near unexpected token `newline'"},
		"no end":                     {"if true; then\n  echo a\n", 3, "syntax error: unexpected end of file"},
		"unclosed here-doc and more": {"if true; then\ncat <<EOF\na\n", 4, "syntax error: unexpected end of file"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := stdtools.BashParser{}.ParseShell(context.Background(), tc.script)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantText == "" {
				if got != nil {
					t.Fatalf("syntax error = %+v, want none", *got)
				}
				return
			}
			if got == nil || got.Line != tc.wantLine || !strings.Contains(got.Message, tc.wantText) {
				t.Fatalf("syntax error = %+v, want line %d: %s", got, tc.wantLine, tc.wantText)
			}
		})
	}
}

func TestBashParserNeverRunsTheScript(t *testing.T) {
	dir := t.TempDir()
	victim, planted := filepath.Join(dir, "victim"), filepath.Join(dir, "planted")
	startup := filepath.Join(dir, "startup.sh")
	for path, content := range map[string]string{victim: "keep", startup: "touch '" + planted + "'\n"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("BASH_ENV", startup)
	for name, script := range map[string]string{
		"command":              "rm -f '" + victim + "'\n",
		"command substitution": "echo \"$(rm -f '" + victim + "')\" `touch '" + planted + "'`\n",
		"redirection":          ": > '" + victim + "'\n",
		"parsing switched off": "set +n\nrm -f '" + victim + "'\n",
		"trap":                 "trap \"touch '" + planted + "'\" EXIT DEBUG\nexit\n",
		"before a mistake":     "rm -f '" + victim + "'\nfi\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := (stdtools.BashParser{}).ParseShell(context.Background(), script); err != nil {
				t.Fatal(err)
			}
			if content, err := os.ReadFile(victim); err != nil || string(content) != "keep" {
				t.Fatalf("the script changed the file: content=%q err=%v", content, err)
			}
			if _, err := os.Stat(planted); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the script created a file: err=%v", err)
			}
		})
	}
}

func TestBashParserIgnoresInheritedShellOptions(t *testing.T) {
	t.Setenv("SHELLOPTS", "verbose")
	got, err := stdtools.BashParser{}.ParseShell(context.Background(), "echo 'a: line 9: b'\nfi\n")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Line != 2 || !strings.Contains(got.Message, "syntax error near unexpected token `fi'") {
		t.Fatalf("syntax error = %+v, want the error of line 2", got)
	}
}

func TestBashParserWithoutAnAnswerIsUnverified(t *testing.T) {
	broken := filepath.Join(t.TempDir(), "bash")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\necho 'no distribution' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ binary, want string }{
		"missing": {filepath.Join(t.TempDir(), "absent"), "not found"},
		"broken":  {broken, "no distribution"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := stdtools.BashParser{Binary: tc.binary}.ParseShell(context.Background(), "true\n")
			var unverified *domain.UnverifiedError
			if !errors.As(err, &unverified) || !strings.Contains(unverified.Reason, tc.want) {
				t.Fatalf("err = %v, want an unverified result with %q", err, tc.want)
			}
		})
	}
}
