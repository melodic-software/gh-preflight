package prcreate_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/prcreate"
)

func TestParseCreateFlags(t *testing.T) {
	args := []string{
		"-t", "feat: add parser",
		"-F", "-",
		"-B", "main",
		"-R", "org/repo",
		"-df",
		"--label=bug",
		"--trust-repo-providers",
		"--",
		"extra",
	}

	parsed, err := prcreate.ParseCreateFlags(args)
	if err != nil {
		t.Fatalf("ParseCreateFlags() error: %v", err)
	}
	if !parsed.TitleSet || parsed.Title != "feat: add parser" {
		t.Fatalf("Title = %q (set=%t)", parsed.Title, parsed.TitleSet)
	}
	if !parsed.BodyFileSet || parsed.BodyFile != "-" {
		t.Fatalf("BodyFile = %q (set=%t)", parsed.BodyFile, parsed.BodyFileSet)
	}
	if parsed.Base != "main" || parsed.RepoOverride != "org/repo" {
		t.Fatalf("Base=%q Repo=%q", parsed.Base, parsed.RepoOverride)
	}
	if !parsed.Draft || !parsed.Fill || !parsed.TrustRepoProviders {
		t.Fatalf("Draft=%t Fill=%t Trust=%t", parsed.Draft, parsed.Fill, parsed.TrustRepoProviders)
	}

	parsed.RewriteBodyFile("/tmp/buffered.md")
	wantForward := []string{
		"-t", "feat: add parser",
		"-F", "/tmp/buffered.md",
		"-B", "main",
		"-R", "org/repo",
		"-df",
		"--label=bug",
		"--",
		"extra",
	}
	if !reflect.DeepEqual(parsed.ForwardArgs, wantForward) {
		t.Fatalf("ForwardArgs = %v, want %v", parsed.ForwardArgs, wantForward)
	}
}

type fakeGateway struct {
	called       bool
	capturedArgs []string
	bodyFileText string
	exitCode     int
}

func (f *fakeGateway) Create(_ context.Context, _ string, args []string, _ io.Reader, _ io.Writer, _ io.Writer) (int, error) {
	f.called = true
	f.capturedArgs = append([]string(nil), args...)
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "-F" || args[i] == "--body-file" {
			if raw, err := os.ReadFile(args[i+1]); err == nil {
				f.bodyFileText = string(raw)
			}
		}
	}
	return f.exitCode, nil
}

type staticDescriber struct {
	cfg domain.PreflightConfig
}

func (s staticDescriber) Load(_ string) (domain.PreflightConfig, error) {
	return s.cfg, nil
}

type staticDetector struct {
	files []string
}

func (s staticDetector) ChangedFiles(_ context.Context, _ string, base string) ([]string, string, error) {
	return s.files, base, nil
}

func (s staticDetector) AllTrackedFiles(_ context.Context, _ string) ([]string, error) {
	return s.files, nil
}

func TestPRCreateBuffersStdinAndCallsGatewayOnPass(t *testing.T) {
	tmp := t.TempDir()
	cfg := domain.PreflightConfig{
		RepoRoot: tmp,
		Contract: domain.DefaultPullRequestContract(),
	}
	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	bodyInput := "Closes #77\n\nEverything looks clean.\n"
	code := prcreate.RunCLI(
		context.Background(),
		[]string{"--title", "feat(cli): ship pr create", "-F", "-"},
		prcreate.CommandDeps{
			Describer:     staticDescriber{cfg: cfg},
			Detector:      staticDetector{},
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return nil },
			Gateway:       gw,
			Renderer:      renderer.New(),
			Stdin:         strings.NewReader(bodyInput),
			Stdout:        &stdout,
			Stderr:        &stderr,
			WorkDir:       tmp,
		},
	)

	if code != domain.ExitOK {
		t.Fatalf("expected ExitOK, got %d; stderr=%s", code, stderr.String())
	}
	if !gw.called {
		t.Fatalf("expected gateway to be invoked")
	}
	if gw.bodyFileText != bodyInput {
		t.Fatalf("gateway body file content = %q, want %q", gw.bodyFileText, bodyInput)
	}
	// Temp file should have been removed after RunCLI returned.
	for i := 0; i < len(gw.capturedArgs)-1; i++ {
		if gw.capturedArgs[i] == "-F" {
			if _, err := os.Stat(gw.capturedArgs[i+1]); !os.IsNotExist(err) {
				t.Fatalf("expected buffered temp file %s to be deleted", gw.capturedArgs[i+1])
			}
		}
	}
}

func TestPRCreateFailsFastWithoutCallingGateway(t *testing.T) {
	tmp := t.TempDir()
	contract := domain.DefaultPullRequestContract()
	contract.Lifecycle.Draft = domain.DraftPolicyRefuse
	cfg := domain.PreflightConfig{
		RepoRoot: tmp,
		Contract: contract,
	}
	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	code := prcreate.RunCLI(
		context.Background(),
		[]string{"--draft", "--title", "bad title", "--body", "This does not fix #12"},
		prcreate.CommandDeps{
			Describer:     staticDescriber{cfg: cfg},
			Detector:      staticDetector{},
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return nil },
			Gateway:       gw,
			Renderer:      renderer.New(),
			Stdin:         strings.NewReader(""),
			Stdout:        &stdout,
			Stderr:        &stderr,
			WorkDir:       tmp,
		},
	)

	if code != domain.ExitFindings {
		t.Fatalf("expected ExitFindings, got %d", code)
	}
	if gw.called {
		t.Fatalf("gateway MUST NOT be called when preflight fails")
	}
	errOut := stderr.String()
	for _, expected := range []string{"draft-refused", "title-not-conventional", "negated-closing-keyword"} {
		if !strings.Contains(errOut, expected) {
			t.Fatalf("expected batched diagnostic %q in stderr:\n%s", expected, errOut)
		}
	}
}

func TestPRCreateHelpPassthrough(t *testing.T) {
	tmp := t.TempDir()
	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	code := prcreate.RunCLI(
		context.Background(),
		[]string{"--help"},
		prcreate.CommandDeps{
			Gateway: gw,
			Stdin:   strings.NewReader(""),
			Stdout:  &stdout,
			Stderr:  &stderr,
			WorkDir: tmp,
		},
	)
	if code != domain.ExitOK || !gw.called {
		t.Fatalf("expected --help passthrough to gateway, code=%d called=%t", code, gw.called)
	}
}

func TestPRCreateShortEditorFlag(t *testing.T) {
	tmp := t.TempDir()
	cfg := domain.PreflightConfig{
		RepoRoot: tmp,
		Contract: domain.DefaultPullRequestContract(),
	}
	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	code := prcreate.RunCLI(
		context.Background(),
		[]string{"-e"},
		prcreate.CommandDeps{
			Describer:     staticDescriber{cfg: cfg},
			Detector:      staticDetector{},
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return nil },
			Gateway:       gw,
			Renderer:      renderer.New(),
			Stdin:         strings.NewReader(""),
			Stdout:        &stdout,
			Stderr:        &stderr,
			WorkDir:       tmp,
		},
	)
	if code != domain.ExitOK || !gw.called {
		t.Fatalf("expected -e editor flag to bypass empty title/body rejection and invoke gateway, code=%d called=%t stderr=%s", code, gw.called, stderr.String())
	}
}
