package stdtools_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func jsonSyntaxPolicy(root string, tool domain.StaticAnalysisToolPolicy) domain.RepoContext {
	return domain.RepoContext{RepoRoot: root, Checks: &domain.AutomationChecksPolicy{StaticAnalysis: &domain.StaticAnalysisPolicy{
		Tools: map[string]domain.StaticAnalysisToolPolicy{"json-syntax": tool},
	}}}
}

func TestJSONSyntaxDescriptorAndMatching(t *testing.T) {
	p := stdtools.NewJSONSyntaxProvider()
	d := p.Descriptor()
	if d.ID != "json-syntax" || d.External || !d.Trusted || d.Source != "built-in" ||
		!slices.Equal(d.Profiles, []domain.Profile{domain.ProfileFast, domain.ProfileFull}) {
		t.Fatalf("unexpected descriptor %+v", d)
	}
	matches := []string{"automation.json", "src/vendor2/a.json", ".github/b.json"}
	misses := []string{"a.jsonc", "a.json5", "a.json.in", "a.yaml"}
	for _, dir := range []string{"node_modules", "vendor", "fixtures", "testdata", "__snapshots__", "__pycache__", ".venv", ".git"} {
		misses = append(misses, dir+"/a.json", "src/"+dir+"/deep/a.json")
	}
	if got := p.MatchFiles(slices.Concat(matches, misses)); !slices.Equal(got, matches) {
		t.Fatalf("MatchFiles = %q, want %q", got, matches)
	}
}

func TestJSONSyntaxAcceptsOneValue(t *testing.T) {
	repo := t.TempDir()
	for name, content := range map[string]string{
		"object":             `{"a": [1, 2.5e3, null], "b": {"c": "\u00e9"}}`,
		"array":              "[]\n",
		"string":             `"text"`,
		"number":             "42",
		"boolean":            "true",
		"null":               "null",
		"replacement rune":   `"\uFFFD"`,
		"BOM":                "\xEF\xBB\xBF{}",
		"outer whitespace":   " \t\r\n{}\r\n\t ",
		"BOM and whitespace": "\xEF\xBB\xBF\n[1]\n",
	} {
		t.Run(name, func(t *testing.T) {
			writeLintFile(t, repo, "a.json", content)
			got, err := stdtools.NewJSONSyntaxProvider().Run(context.Background(), []string{"a.json"}, domain.RepoContext{RepoRoot: repo})
			if err != nil || len(got) != 0 {
				t.Fatalf("Run = %+v, %v", got, err)
			}
		})
	}
}

func TestJSONSyntaxReportsPosition(t *testing.T) {
	repo := t.TempDir()
	for _, tc := range []struct {
		name, content string
		line, column  int
		message       string
	}{
		{"trailing comma", "{\n  \"a\": 1,\n}\n", 3, 1, "invalid character '}'"},
		{"missing value", "{\n  \"a\": ,\n  \"b\": 2\n}", 2, 8, "invalid character ','"},
		{"CRLF lines", "{\r\n  \"a\": x\r\n}", 2, 8, "invalid character 'x'"},
		{"comment", "// note\n{}", 1, 1, "invalid character '/'"},
		{"characters before the fault", `{"é": x}`, 1, 7, "invalid character 'x'"},
		{"fault after BOM", "\xEF\xBB\xBF{x}", 1, 2, "invalid character 'x'"},
		{"second BOM", "\xEF\xBB\xBF\xEF\xBB\xBF{}", 1, 1, "invalid character"},
		{"truncated", "{\n  \"a\": [1\n\n", 4, 1, "unexpected end of JSON input"},
		{"truncated with CRLF", "{\r\n  \"a\": [1\r\n", 3, 1, "unexpected end of JSON input"},
		{"truncated without a final newline", "{\n  \"é\": [1", 2, 10, "unexpected end of JSON input"},
		{"invalid UTF-8 in a string", "{\n  \"é\": \"x\xFFy\"\n}", 2, 10, "invalid UTF-8 byte 0xff"},
		{"stray UTF-8 continuation byte", "{\"a\": \"\x80\"}", 1, 8, "invalid UTF-8 byte 0x80"},
		{"cut-off UTF-8 character", "[\"\uFFFD\xC3\"]", 1, 4, "invalid UTF-8 byte 0xc3"},
		{"second value", "{} {}", 1, 4, "unexpected '{' after the root JSON value"},
		{"trailing text", "{\n}\n  trailing", 3, 3, "unexpected 't' after the root JSON value"},
		{"unfinished second value", "[1]\n[", 2, 1, "unexpected '[' after the root JSON value"},
		{"adjacent bracket", "{}}", 1, 3, "unexpected '}' after the root JSON value"},
		{"empty", "", 1, 1, "file is empty"},
		{"only BOM", "\xEF\xBB\xBF", 1, 1, "file is empty"},
		{"only whitespace", "\n \n", 1, 1, "file is empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeLintFile(t, repo, "dir/a.json", tc.content)
			got := singleFinding(t, stdtools.NewJSONSyntaxProvider(), repo, "dir/a.json")
			if got.CheckID != "json-syntax" || got.Rule != "invalid-json" || got.Severity != domain.SeverityError ||
				got.File != "dir/a.json" || got.Remediation == "" {
				t.Errorf("unexpected finding %+v", got)
			}
			if got.Line != tc.line || got.Column != tc.column || !strings.Contains(got.Message, tc.message) {
				t.Errorf("finding = %d:%d %q, want %d:%d %q", got.Line, got.Column, got.Message, tc.line, tc.column, tc.message)
			}
		})
	}
}

func TestJSONSyntaxSkipsMissingAndNonRegularFiles(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, "folder.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	files := []string{"deleted.json", "folder.json"}
	target := writeLintFile(t, t.TempDir(), "outside.json", "{")
	if err := os.Symlink(target, filepath.Join(repo, "link.json")); err == nil {
		files = append(files, "link.json")
	}
	got, err := stdtools.NewJSONSyntaxProvider().Run(context.Background(), files, domain.RepoContext{RepoRoot: repo})
	if err != nil || len(got) != 0 {
		t.Fatalf("Run = %+v, %v", got, err)
	}
}

func TestJSONSyntaxReadErrorHidesRepositoryRoot(t *testing.T) {
	repo := t.TempDir()
	if err := os.Chmod(writeLintFile(t, repo, "dir/a.json", "{}"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(filepath.Join(repo, "dir/a.json")); err == nil {
		t.Skip("file modes do not restrict this user")
	}
	_, err := stdtools.NewJSONSyntaxProvider().Run(context.Background(), []string{"dir/a.json"}, domain.RepoContext{RepoRoot: repo})
	if !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "dir/a.json") || strings.Contains(err.Error(), repo) {
		t.Fatalf("Run error = %v, want a permission error that names only dir/a.json", err)
	}
}

type contextDeletingFileWhenChecked struct {
	context.Context
	file string
}

func (c contextDeletingFileWhenChecked) Err() error {
	_ = os.Remove(c.file)
	return c.Context.Err()
}

func TestJSONSyntaxSkipsFileDeletedAfterFiltering(t *testing.T) {
	repo := t.TempDir()
	ctx := contextDeletingFileWhenChecked{context.Background(), writeLintFile(t, repo, "a.json", "{")}
	writeLintFile(t, repo, "b.json", "{")
	got, err := stdtools.NewJSONSyntaxProvider().Run(ctx, []string{"a.json", "b.json"}, domain.RepoContext{RepoRoot: repo})
	if err != nil || len(got) != 1 || got[0].File != "b.json" {
		t.Fatalf("Run = %+v, %v, want one finding in b.json", got, err)
	}
}

func TestJSONSyntaxRepositoryPolicy(t *testing.T) {
	ctx, repo, p := context.Background(), t.TempDir(), stdtools.NewJSONSyntaxProvider()
	files := []string{"bad.json", "templates/bad.json"}
	for _, file := range files {
		writeLintFile(t, repo, file, "{")
	}

	for _, rc := range []domain.RepoContext{{RepoRoot: repo}, jsonSyntaxPolicy(repo, domain.StaticAnalysisToolPolicy{Enabled: new(true)})} {
		if probe := p.Probe(ctx, rc); !probe.Available {
			t.Errorf("enabled probe = %+v", probe)
		}
	}
	if probe := p.Probe(ctx, jsonSyntaxPolicy(repo, domain.StaticAnalysisToolPolicy{Enabled: new(false)})); probe.Available || !strings.Contains(probe.Reason, "disabled") {
		t.Errorf("disabled probe = %+v", probe)
	}

	for _, exclusion := range []domain.StaticAnalysisExclusion{{Glob: "templates/**"}, {Glob: "templates/**", Rule: "invalid-json"}} {
		rc := jsonSyntaxPolicy(repo, domain.StaticAnalysisToolPolicy{Mode: "advisory", Exclude: []domain.StaticAnalysisExclusion{exclusion}})
		got, err := p.Run(ctx, files, rc)
		if err != nil || len(got) != 1 || got[0].File != "bad.json" || got[0].Severity != domain.SeverityWarning {
			t.Errorf("advisory run excluding %+v = %+v, %v", exclusion, got, err)
		}
	}
}

func TestJSONSyntaxStopsWhenCanceled(t *testing.T) {
	repo := t.TempDir()
	writeLintFile(t, repo, "a.json", "{}")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := stdtools.NewJSONSyntaxProvider().Run(ctx, []string{"a.json"}, domain.RepoContext{RepoRoot: repo})
	if !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("Run = %+v, %v, want context canceled", got, err)
	}
}
