package stdtools_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func checkStaticProvider(t *testing.T, p *stdtools.StaticAnalysisProvider, id string, matches, misses []string) {
	t.Helper()
	d := p.Descriptor()
	if d.ID != id || d.External || !d.Trusted || !slices.Equal(d.Profiles, []domain.Profile{domain.ProfileFast, domain.ProfileFull}) {
		t.Fatalf("unexpected descriptor %+v", d)
	}
	for _, dir := range []string{"node_modules", "vendor", "fixtures", "testdata", "__snapshots__", "__pycache__", ".venv", ".git"} {
		misses = append(misses, dir+"/"+matches[0], "src/"+dir+"/"+matches[0])
	}
	if got := p.MatchFiles(slices.Concat(matches, misses)); !slices.Equal(got, matches) {
		t.Fatalf("MatchFiles = %q, want %q", got, matches)
	}

	ctx := context.Background()
	p.Binary = filepath.Join(t.TempDir(), "missing")
	repo := domain.RepoContext{RepoRoot: t.TempDir()}
	if probe := p.Probe(ctx, repo); probe.Available || !strings.HasPrefix(probe.Reason, domain.CapabilityReasonUnavailable) || probe.Remediation == "" {
		t.Fatalf("missing binary probe = %+v", probe)
	}
	var unavailable *domain.CapabilityUnavailableError
	if _, err := p.Run(ctx, matches, repo); !errors.As(err, &unavailable) {
		t.Fatalf("missing binary error = %v", err)
	}
	repo.Checks = &domain.AutomationChecksPolicy{StaticAnalysis: &domain.StaticAnalysisPolicy{
		Tools: map[string]domain.StaticAnalysisToolPolicy{id: {Enabled: new(false)}},
	}}
	if probe := p.Probe(ctx, repo); probe.Available || !strings.Contains(probe.Reason, "disabled") {
		t.Fatalf("disabled probe = %+v", probe)
	}
}

func writeLintFile(t *testing.T, root, name, content string) string {
	t.Helper()
	file := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func lintStub(t *testing.T, repo, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stub requires POSIX")
	}
	bin := writeLintFile(t, repo, "scanner", "#!/bin/sh\nset -eu\nprintf '%s\\n' \"$@\" >> args.log\n"+script+"\n")
	if err := os.Chmod(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func assertLintFile(t *testing.T, repo, name, want string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repo, name))
	if err != nil || string(b) != want {
		t.Fatalf("%s = %q, err %v, want %q", name, b, err, want)
	}
}

type cleanScan struct {
	file, content, script string
	args                  []string
}

func checkCleanRun(t *testing.T, p *stdtools.StaticAnalysisProvider, repo string, scan cleanScan) {
	t.Helper()
	writeLintFile(t, repo, scan.file, scan.content)
	p.Binary = lintStub(t, repo, scan.script)
	ctx := context.Background()
	rc := domain.RepoContext{RepoRoot: repo}
	if probe := p.Probe(ctx, rc); !probe.Available {
		t.Fatalf("probe = %+v", probe)
	}
	diags, err := p.Run(ctx, []string{scan.file, "deleted"}, rc)
	if err != nil || len(diags) != 0 {
		t.Fatalf("clean scan = %+v, %v", diags, err)
	}
	assertLintFile(t, repo, "args.log", strings.Join(append(scan.args, "--", scan.file), "\n")+"\n")
	assertLintFile(t, repo, scan.file, scan.content)
}

func singleFinding(t *testing.T, p domain.CheckProvider, repo, file string) domain.Diagnostic {
	t.Helper()
	got, err := p.Run(context.Background(), []string{file}, domain.RepoContext{RepoRoot: repo})
	if err != nil || len(got) != 1 {
		t.Fatalf("Run = %+v, %v", got, err)
	}
	return got[0]
}

func TestStaticAnalysisRequiresSharedPolicy(t *testing.T) {
	repo := t.TempDir()
	for _, p := range []*stdtools.StaticAnalysisProvider{stdtools.NewYamllintProvider(""), stdtools.NewHadolintProvider("")} {
		name := "." + p.Descriptor().ID + ".yaml"
		writeLintFile(t, repo, name, "ignored: []")
		writeLintFile(t, repo, "Dockerfile", "FROM alpine")
		p.Binary = lintStub(t, repo, "exit 0")
		_, err := p.Run(context.Background(), []string{name, "Dockerfile"}, domain.RepoContext{RepoRoot: repo})
		if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "STANDARDS_DIR") {
			t.Errorf("expected missing shared policy error for %s, got %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, "args.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("ran without shared config")
	}
}

func TestStaticAnalysisScannerErrorsBlockEvenInAdvisoryMode(t *testing.T) {
	repo := t.TempDir()
	writeLintFile(t, repo, "bad.toml", "key = 1")
	rc := domain.RepoContext{RepoRoot: repo, Checks: &domain.AutomationChecksPolicy{StaticAnalysis: &domain.StaticAnalysisPolicy{Mode: "advisory"}}}
	for _, script := range []string{"echo 'config error' >&2; exit 1", "echo '::error file=bad.toml,line=1::invalid'; exit 2"} {
		p := stdtools.NewTombiProvider()
		p.Binary = lintStub(t, repo, script)
		diags, err := p.Run(context.Background(), []string{"bad.toml"}, rc)
		if err != nil || len(diags) != 1 || diags[0].Severity != domain.SeverityError || !strings.Contains(diags[0].Message, "failed") {
			t.Errorf("scanner failure = %+v, %v", diags, err)
		}
	}
}

func TestStaticAnalysisExclusionBracesAreLiteral(t *testing.T) {
	files := []string{"conf/a.toml", "conf/b.toml", "conf/é.toml", "conf/{a,b}.toml", "conf/{a,é}.toml"}
	for _, tc := range []struct{ name, glob, excluded string }{
		{"ASCII", "conf/{a,b}.toml", "conf/{a,b}.toml"},
		{"Unicode", "conf/{a,é}.toml", "conf/{a,é}.toml"},
		{"leading dot slash", "./conf/{a,b}.toml", "conf/{a,b}.toml"},
		{"backslashes", `.\conf\{a,b}.toml`, "conf/{a,b}.toml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			for _, file := range files {
				writeLintFile(t, repo, file, "key = 1\n")
			}
			p := stdtools.NewTombiProvider()
			p.Binary = lintStub(t, repo, "exit 0")
			rc := domain.RepoContext{RepoRoot: repo, Checks: &domain.AutomationChecksPolicy{StaticAnalysis: &domain.StaticAnalysisPolicy{
				Tools: map[string]domain.StaticAnalysisToolPolicy{"tombi": {Exclude: []domain.StaticAnalysisExclusion{{Glob: tc.glob}}}},
			}}}
			if diags, err := p.Run(context.Background(), files, rc); err != nil || len(diags) != 0 {
				t.Fatalf("Run = %+v, %v", diags, err)
			}
			log, err := os.ReadFile(filepath.Join(repo, "args.log"))
			if err != nil {
				t.Fatal(err)
			}
			_, scanned, _ := strings.Cut(string(log), "--\n")
			want := slices.DeleteFunc(slices.Clone(files), func(file string) bool { return file == tc.excluded })
			if got := strings.Split(strings.TrimSpace(scanned), "\n"); !slices.Equal(got, want) {
				t.Fatalf("scanned files = %q, want %q", got, want)
			}
		})
	}
}
