package prcreate_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/gitdiff"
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

func TestParseCreateFlagsForwardsShortFlagsAsWritten(t *testing.T) {
	args := []string{"positional", "-", "-dFbody.md", "-dt", "feat: x", "-C", "/repo", "-zF", "ignored"}
	parsed, err := prcreate.ParseCreateFlags(args)
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.Draft || parsed.BodyFile != "body.md" || parsed.Title != "feat: x" || parsed.ChDir != "/repo" {
		t.Errorf("parsed = %+v", parsed)
	}
	parsed.RewriteBodyFile("/tmp/buffered.md")
	want := []string{"positional", "-", "-dF/tmp/buffered.md", "-dt", "feat: x", "-zF", "ignored"}
	if !reflect.DeepEqual(parsed.ForwardArgs, want) {
		t.Errorf("ForwardArgs = %q, want %q", parsed.ForwardArgs, want)
	}

	if _, err := prcreate.ParseCreateFlags([]string{"-dF"}); err == nil || err.Error() != "flag -F requires a value" {
		t.Errorf("err = %v, want that -F requires a value", err)
	}
}

type fakeGateway struct {
	called          bool
	capturedWorkDir string
	capturedArgs    []string
	bodyFileText    string
	exitCode        int
}

func (f *fakeGateway) Create(_ context.Context, req domain.PullRequestCreateRequest) (int, error) {
	f.called = true
	f.capturedWorkDir = req.WorkDir
	f.capturedArgs = append([]string(nil), req.Args...)
	for i := 0; i < len(req.Args)-1; i++ {
		if req.Args[i] == "-F" || req.Args[i] == "--body-file" {
			if raw, err := os.ReadFile(req.Args[i+1]); err == nil {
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

type fakeSlugResolver struct {
	slug string
	err  error
}

func (f fakeSlugResolver) ResolveSlug(_ context.Context, _ string) (string, error) {
	return f.slug, f.err
}

type trackingDetector struct {
	called bool
}

func (d *trackingDetector) ChangedFiles(_ context.Context, _ string, base string) ([]string, string, error) {
	d.called = true
	return nil, base, nil
}

func (d *trackingDetector) AllTrackedFiles(_ context.Context, _ string) ([]string, error) {
	d.called = true
	return nil, nil
}

type fakeRemoteDescriber struct {
	calledRepo string
	cfg        domain.PreflightConfig
	err        error
}

func (f *fakeRemoteDescriber) LoadRemote(_ context.Context, repo string, _ string, _ domain.RemoteFileReader) (domain.PreflightConfig, error) {
	f.calledRepo = repo
	return f.cfg, f.err
}

type noopRemoteReader struct{}

func (noopRemoteReader) ReadRepoFile(_ context.Context, _ string, _ string, _ string) ([]byte, bool, error) {
	return nil, false, nil
}

func TestPRCreateRepoOverrideMismatchUsesRemoteContractAndSkipsCwdChecks(t *testing.T) {
	cwdDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwdDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	cwdContract := domain.DefaultPullRequestContract()
	cwdContract.Body.RequiredSections = []string{"CwdOnlySection"}

	remoteContract := domain.DefaultPullRequestContract()
	remoteContract.Body.RequiredSections = []string{"TargetSummary"}
	remoteContract.Lifecycle.Draft = domain.DraftPolicyRefuse

	detector := &trackingDetector{}
	remoteDesc := &fakeRemoteDescriber{
		cfg: domain.PreflightConfig{Contract: remoteContract},
	}
	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	code := prcreate.RunCLI(
		context.Background(),
		[]string{"-R", "acme/target-app", "--title", "feat: add endpoint", "--body", "## TargetSummary\n\nCloses #12\n"},
		prcreate.CommandDeps{
			Describer:       staticDescriber{cfg: domain.PreflightConfig{RepoRoot: cwdDir, Contract: cwdContract}},
			RemoteDescriber: remoteDesc,
			RemoteReader:    noopRemoteReader{},
			SlugResolver:    fakeSlugResolver{slug: "acme/unrelated-hub"},
			Detector:        detector,
			BuildProvider:   func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return nil },
			Gateway:         gw,
			Renderer:        renderer.New(),
			Stdin:           strings.NewReader(""),
			Stdout:          &stdout,
			Stderr:          &stderr,
			WorkDir:         cwdDir,
		},
	)
	if code != domain.ExitOK {
		t.Fatalf("expected ExitOK for remote-valid PR, got %d; stderr=%s", code, stderr.String())
	}
	if detector.called {
		t.Fatalf("local cwd git ChangeDetector MUST NOT run when -R targets a different repository")
	}
	if !strings.Contains(stderr.String(), "skipped local git diff checks") {
		t.Fatalf("expected stderr notice explaining local checks were skipped, got: %s", stderr.String())
	}
	if remoteDesc.calledRepo != "acme/target-app" {
		t.Fatalf("expected RemoteDescriber called with acme/target-app, got %q", remoteDesc.calledRepo)
	}
	if !gw.called {
		t.Fatalf("expected gateway to be called with -R forwarded")
	}

	gw = &fakeGateway{exitCode: 0}
	stderr.Reset()
	code = prcreate.RunCLI(
		context.Background(),
		[]string{"-R", "acme/target-app", "--draft", "--title", "feat: add endpoint", "--body", "## TargetSummary\n\nCloses #12\n"},
		prcreate.CommandDeps{
			Describer:       staticDescriber{cfg: domain.PreflightConfig{RepoRoot: cwdDir, Contract: cwdContract}},
			RemoteDescriber: remoteDesc,
			RemoteReader:    noopRemoteReader{},
			SlugResolver:    fakeSlugResolver{slug: "acme/unrelated-hub"},
			Detector:        detector,
			BuildProvider:   func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return nil },
			Gateway:         gw,
			Renderer:        renderer.New(),
			Stdin:           strings.NewReader(""),
			Stdout:          &stdout,
			Stderr:          &stderr,
			WorkDir:         cwdDir,
		},
	)
	if code != domain.ExitFindings || gw.called {
		t.Fatalf("expected ExitFindings without calling gateway on remote draft=refuse, code=%d called=%t", code, gw.called)
	}
	if !strings.Contains(stderr.String(), "draft-refused") {
		t.Fatalf("expected draft-refused diagnostic in stderr:\n%s", stderr.String())
	}
}

func TestPRCreateRepoOverrideMatchingLocalRunsLocalChecks(t *testing.T) {
	repoDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	detector := &trackingDetector{}
	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	code := prcreate.RunCLI(
		context.Background(),
		[]string{"--repo", "github.com/acme/widget", "--title", "fix: patch bug", "--body", "Fixes #9"},
		prcreate.CommandDeps{
			Describer:     staticDescriber{cfg: domain.PreflightConfig{RepoRoot: repoDir, Contract: domain.DefaultPullRequestContract()}},
			SlugResolver:  fakeSlugResolver{slug: "acme/widget"},
			Detector:      detector,
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return nil },
			Gateway:       gw,
			Renderer:      renderer.New(),
			Stdin:         strings.NewReader(""),
			Stdout:        &stdout,
			Stderr:        &stderr,
			WorkDir:       repoDir,
		},
	)
	if code != domain.ExitOK || !detector.called || !gw.called {
		t.Fatalf("expected local checks + gateway when -R matches local checkout; code=%d detector=%t gw=%t stderr=%s",
			code, detector.called, gw.called, stderr.String())
	}
}

type fileRecorder struct {
	unverifiedProvider
	files []string
}

func (r *fileRecorder) MatchFiles(files []string) []string {
	r.files = files
	return nil
}

func repoAheadOfOriginRelease(t *testing.T) string {
	t.Helper()
	repoDir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		config := []string{"-C", repoDir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}
		if out, err := exec.Command("git", append(config, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "--quiet", "--initial-branch", "topic")
	git("commit", "--quiet", "--allow-empty", "--message", "initial")
	git("update-ref", "refs/remotes/origin/release", "HEAD")
	if err := os.WriteFile(filepath.Join(repoDir, "changed.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "--quiet", "--message", "change")
	return repoDir
}

func assertStoppedOverBase(t *testing.T, code int, gatewayCalled bool, stderr string, wantErrs []string) {
	t.Helper()
	if code != domain.ExitConfigError || gatewayCalled || strings.Contains(stderr, "--base") {
		t.Errorf("exit = %d, gateway called = %t, stderr = %s; want exit %d without advice on --base", code, gatewayCalled, stderr, domain.ExitConfigError)
	}
	for _, want := range wantErrs {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %s, want %q", stderr, want)
		}
	}
}

func TestPRCreateComparesWithItsBaseOrStops(t *testing.T) {
	repoDir := repoAheadOfOriginRelease(t)

	for name, tc := range map[string]struct {
		baseArgs  []string
		wantFiles []string
		wantErrs  []string
	}{
		"no base": {wantErrs: []string{"no base to compare with"}},
		"base that exists nowhere": {
			baseArgs: []string{"--base", "nosuch"},
			wantErrs: []string{"this clone has no nosuch or origin/nosuch", "git fetch origin +refs/heads/nosuch:refs/remotes/origin/nosuch", "git fetch <remote> nosuch:nosuch"},
		},
		"base only on origin": {baseArgs: []string{"--base", "release"}, wantFiles: []string{"changed.txt"}},
	} {
		t.Run(name, func(t *testing.T) {
			gw := &fakeGateway{}
			recorder := &fileRecorder{}
			var stdout, stderr bytes.Buffer
			args := append([]string{"--title", "fix: patch bug", "--body", "Fixes #9"}, tc.baseArgs...)

			code := prcreate.RunCLI(t.Context(), args, prcreate.CommandDeps{
				Describer: staticDescriber{cfg: domain.PreflightConfig{RepoRoot: repoDir, Contract: domain.DefaultPullRequestContract()}},
				Detector:  gitdiff.NewGitChangeDetector(),
				BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider {
					return []domain.CheckProvider{recorder}
				},
				Gateway:  gw,
				Renderer: renderer.New(),
				Stdin:    strings.NewReader(""),
				Stdout:   &stdout,
				Stderr:   &stderr,
				WorkDir:  repoDir,
			})

			if !reflect.DeepEqual(recorder.files, tc.wantFiles) {
				t.Errorf("checked files = %q, want %q", recorder.files, tc.wantFiles)
			}
			if tc.wantErrs == nil {
				if code != domain.ExitOK || !reflect.DeepEqual(gw.capturedArgs, args) {
					t.Errorf("exit = %d, gateway args = %q, stderr = %s; want exit 0 and args %q", code, gw.capturedArgs, stderr.String(), args)
				}
				return
			}
			assertStoppedOverBase(t, code, gw.called, stderr.String(), tc.wantErrs)
		})
	}
}

func TestPRCreateExplicitRepoDirMismatchFailsFast(t *testing.T) {
	otherDir := t.TempDir()
	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	code := prcreate.RunCLI(
		context.Background(),
		[]string{"-R", "acme/target-app", "--repo-dir", otherDir, "--title", "feat: demo", "--body", "Closes #1"},
		prcreate.CommandDeps{
			Describer:    staticDescriber{cfg: domain.PreflightConfig{RepoRoot: otherDir, Contract: domain.DefaultPullRequestContract()}},
			SlugResolver: fakeSlugResolver{slug: "acme/different-repo"},
			Gateway:      gw,
			Renderer:     renderer.New(),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			WorkDir:      otherDir,
		},
	)
	if code != domain.ExitConfigError || gw.called {
		t.Fatalf("expected ExitConfigError when --repo-dir mismatches -R, code=%d called=%t", code, gw.called)
	}
	if !strings.Contains(stderr.String(), "does not match -R/--repo") {
		t.Fatalf("expected mismatch error in stderr, got: %s", stderr.String())
	}
}

func TestPRCreateRemoteErrorFailsClosed(t *testing.T) {
	cwdDir := t.TempDir()
	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	code := prcreate.RunCLI(
		context.Background(),
		[]string{"-R", "acme/target-app", "--title", "feat: demo", "--body", "Closes #1"},
		prcreate.CommandDeps{
			Describer:       staticDescriber{cfg: domain.PreflightConfig{RepoRoot: cwdDir, Contract: domain.DefaultPullRequestContract()}},
			RemoteDescriber: &fakeRemoteDescriber{err: errors.New("api timeout")},
			RemoteReader:    noopRemoteReader{},
			SlugResolver:    fakeSlugResolver{slug: "acme/unrelated-hub"},
			Gateway:         gw,
			Renderer:        renderer.New(),
			Stdin:           strings.NewReader(""),
			Stdout:          &stdout,
			Stderr:          &stderr,
			WorkDir:         cwdDir,
		},
	)
	if code != domain.ExitConfigError || gw.called {
		t.Fatalf("expected ExitConfigError on remote load error, code=%d called=%t", code, gw.called)
	}
}

func TestPRCreateRewritesRelativeBodyFileBeforeSwitchingToRepoDir(t *testing.T) {
	callerDir := t.TempDir()
	targetRepoDir := t.TempDir()

	bodyText := "Closes #55\n\nRelative body content.\n"
	relFile := "pr-body.md"
	absFile := filepath.Join(callerDir, relFile)
	if err := os.WriteFile(absFile, []byte(bodyText), 0o600); err != nil {
		t.Fatal(err)
	}

	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	code := prcreate.RunCLI(
		context.Background(),
		[]string{"--repo-dir", targetRepoDir, "--title", "feat: rewrite relative body file", "-F", relFile},
		prcreate.CommandDeps{
			Describer:     staticDescriber{cfg: domain.PreflightConfig{RepoRoot: targetRepoDir, Contract: domain.DefaultPullRequestContract()}},
			Detector:      staticDetector{},
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return nil },
			Gateway:       gw,
			Renderer:      renderer.New(),
			Stdin:         strings.NewReader(""),
			Stdout:        &stdout,
			Stderr:        &stderr,
			WorkDir:       callerDir,
		},
	)
	if code != domain.ExitOK || !gw.called {
		t.Fatalf("expected ExitOK and gateway call, code=%d called=%t stderr=%s", code, gw.called, stderr.String())
	}
	if gw.capturedWorkDir != targetRepoDir {
		t.Fatalf("gateway WorkDir = %q, want %q", gw.capturedWorkDir, targetRepoDir)
	}
	wantArgs := []string{"--title", "feat: rewrite relative body file", "-F", absFile}
	if !reflect.DeepEqual(gw.capturedArgs, wantArgs) {
		t.Fatalf("gateway args = %v, want %v", gw.capturedArgs, wantArgs)
	}
	if gw.bodyFileText != bodyText {
		t.Fatalf("gateway read body = %q, want %q", gw.bodyFileText, bodyText)
	}
}

func TestPRCreateChDirFlagIsNotForwarded(t *testing.T) {
	base := t.TempDir()
	wt := filepath.Join(base, "wt-feature")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}

	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	code := prcreate.RunCLI(
		context.Background(),
		[]string{"-C", "wt-feature", "--title", "feat: add chdir support", "--body", "No linked issue\n"},
		prcreate.CommandDeps{
			Describer:     staticDescriber{cfg: domain.PreflightConfig{RepoRoot: wt, Contract: domain.DefaultPullRequestContract()}},
			Detector:      staticDetector{},
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return nil },
			Gateway:       gw,
			Renderer:      renderer.New(),
			Stdin:         strings.NewReader(""),
			Stdout:        &stdout,
			Stderr:        &stderr,
			WorkDir:       base,
		},
	)
	if code != domain.ExitOK || !gw.called {
		t.Fatalf("expected ExitOK and gateway call, code=%d called=%t stderr=%s", code, gw.called, stderr.String())
	}
	if gw.capturedWorkDir != wt {
		t.Fatalf("gateway WorkDir = %q, want %q", gw.capturedWorkDir, wt)
	}
	wantArgs := []string{"--title", "feat: add chdir support", "--body", "No linked issue\n"}
	if !reflect.DeepEqual(gw.capturedArgs, wantArgs) {
		t.Fatalf("gateway args = %v, want %v (-C must never be forwarded)", gw.capturedArgs, wantArgs)
	}
}

func TestPRCreateScaffoldPrintsBodyAndSupportsEditorMode(t *testing.T) {
	repoDir := t.TempDir()
	contract := domain.DefaultPullRequestContract()
	contract.Body.RequiredSections = []string{"Summary", "Fix", "Verification", "Related"}
	contract.Body.SectionGuidance = map[string]string{"Fix": "Explain the concrete change."}

	t.Run("non-interactive prints scaffold without invoking gateway", func(t *testing.T) {
		gw := &fakeGateway{exitCode: 0}
		var stdout, stderr bytes.Buffer
		code := prcreate.RunCLI(
			context.Background(),
			[]string{"--scaffold"},
			prcreate.CommandDeps{
				Describer: staticDescriber{cfg: domain.PreflightConfig{RepoRoot: repoDir, Contract: contract}},
				Gateway:   gw,
				Renderer:  renderer.New(),
				Stdin:     strings.NewReader(""),
				Stdout:    &stdout,
				Stderr:    &stderr,
				WorkDir:   repoDir,
			},
		)
		if code != domain.ExitOK || gw.called {
			t.Fatalf("expected ExitOK without gateway call; code=%d called=%t stderr=%s", code, gw.called, stderr.String())
		}
		if !strings.Contains(stdout.String(), "## Fix\n\n<!-- Explain the concrete change. -->") {
			t.Fatalf("unexpected scaffold output:\n%s", stdout.String())
		}
	})

	t.Run("editor mode forwards scaffolded temp body file", func(t *testing.T) {
		gw := &fakeGateway{exitCode: 0}
		var stdout, stderr bytes.Buffer
		code := prcreate.RunCLI(
			context.Background(),
			[]string{"--scaffold", "--editor", "--title", "feat: open editor with scaffold"},
			prcreate.CommandDeps{
				Describer:     staticDescriber{cfg: domain.PreflightConfig{RepoRoot: repoDir, Contract: contract}},
				Detector:      staticDetector{},
				BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return nil },
				Gateway:       gw,
				Renderer:      renderer.New(),
				Stdin:         strings.NewReader(""),
				Stdout:        &stdout,
				Stderr:        &stderr,
				WorkDir:       repoDir,
			},
		)
		if code != domain.ExitOK || !gw.called {
			t.Fatalf("expected ExitOK and gateway call; code=%d called=%t stderr=%s", code, gw.called, stderr.String())
		}
		if !strings.Contains(gw.bodyFileText, "## Related") {
			t.Fatalf("expected temp scaffold body file passed to gateway, got: %q", gw.bodyFileText)
		}
		for _, a := range gw.capturedArgs {
			if a == "--scaffold" {
				t.Fatalf("--scaffold must not be forwarded to gh pr create: %v", gw.capturedArgs)
			}
		}
	})
}

type countingDescriber struct {
	cfg   domain.PreflightConfig
	calls int
}

func (c *countingDescriber) Load(_ string) (domain.PreflightConfig, error) {
	c.calls++
	return c.cfg, nil
}

func TestPRCreateLoadsConfigExactlyOnceAndPropagatesDepsTrust(t *testing.T) {
	repoDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	desc := &countingDescriber{
		cfg: domain.PreflightConfig{
			RepoRoot: repoDir,
			Contract: domain.DefaultPullRequestContract(),
		},
	}
	detector := &trackingDetector{}
	var capturedTrust bool
	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	code := prcreate.RunCLI(
		context.Background(),
		[]string{"--title", "feat: load config once", "--body", "Closes #1"},
		prcreate.CommandDeps{
			Describer: desc,
			Detector:  detector,
			BuildProvider: func(_ domain.PreflightConfig, repoCtx domain.RepoContext) []domain.CheckProvider {
				capturedTrust = repoCtx.TrustRepoProviders
				return nil
			},
			Gateway:            gw,
			Renderer:           renderer.New(),
			Stdin:              strings.NewReader(""),
			Stdout:             &stdout,
			Stderr:             &stderr,
			WorkDir:            repoDir,
			TrustRepoProviders: true,
		},
	)
	if code != domain.ExitOK || !gw.called {
		t.Fatalf("expected ExitOK and gateway call; code=%d called=%t stderr=%s", code, gw.called, stderr.String())
	}
	if !detector.called {
		t.Fatalf("expected local ChangeDetector to run when .git directory is present")
	}
	if desc.calls != 1 {
		t.Fatalf("Describer.Load called %d times, want exactly 1", desc.calls)
	}
	if !capturedTrust {
		t.Fatalf("expected TrustRepoProviders=true from CommandDeps propagated to checkrunner")
	}
}

func TestPRCreateFailsFastOnInvalidJobsEnv(t *testing.T) {
	repoDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	code := prcreate.RunCLI(
		context.Background(),
		[]string{"--title", "feat: demo", "--body", "Closes #1"},
		prcreate.CommandDeps{
			Describer:     staticDescriber{cfg: domain.PreflightConfig{RepoRoot: repoDir, Contract: domain.DefaultPullRequestContract()}},
			Detector:      staticDetector{},
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider { return nil },
			Gateway:       gw,
			Renderer:      renderer.New(),
			Stdin:         strings.NewReader(""),
			Stdout:        &stdout,
			Stderr:        &stderr,
			WorkDir:       repoDir,
			EnvLookup: func(key string) string {
				if key == "GH_PREFLIGHT_JOBS" {
					return "0"
				}
				return ""
			},
		},
	)
	if code != domain.ExitConfigError || gw.called {
		t.Fatalf("expected ExitConfigError without calling gateway on invalid GH_PREFLIGHT_JOBS; code=%d called=%t stderr=%s", code, gw.called, stderr.String())
	}
	if !strings.Contains(stderr.String(), "GH_PREFLIGHT_JOBS") {
		t.Fatalf("expected GH_PREFLIGHT_JOBS in stderr, got: %s", stderr.String())
	}
}

type unverifiedProvider struct{}

func (unverifiedProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{ID: "slow", Profiles: []domain.Profile{domain.ProfileFast}}
}
func (unverifiedProvider) MatchFiles([]string) []string { return []string{"main.go"} }
func (unverifiedProvider) Probe(context.Context, domain.RepoContext) domain.CapabilityProbe {
	return domain.CapabilityProbe{Available: true}
}
func (unverifiedProvider) Run(context.Context, []string, domain.RepoContext) ([]domain.Diagnostic, error) {
	return nil, &domain.UnverifiedError{Reason: "timed out after 1s, not checked", Remediation: "run again"}
}

func TestPRCreateStopsOnUnverifiedCheck(t *testing.T) {
	repoDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	gw := &fakeGateway{exitCode: 0}
	var stdout, stderr bytes.Buffer

	code := prcreate.RunCLI(
		context.Background(),
		[]string{"--title", "fix: patch bug", "--body", "Fixes #9"},
		prcreate.CommandDeps{
			Describer: staticDescriber{cfg: domain.PreflightConfig{RepoRoot: repoDir, Contract: domain.DefaultPullRequestContract()}},
			Detector:  staticDetector{},
			BuildProvider: func(domain.PreflightConfig, domain.RepoContext) []domain.CheckProvider {
				return []domain.CheckProvider{unverifiedProvider{}}
			},
			Gateway:  gw,
			Renderer: renderer.New(),
			Stdin:    strings.NewReader(""),
			Stdout:   &stdout,
			Stderr:   &stderr,
			WorkDir:  repoDir,
		},
	)
	want := "gh-preflight pr: 0 finding(s), 1 unverified check(s)\n  [unverified] slow (timed out after 1s, not checked)\n    fix: run again\n"
	if code != domain.ExitUnverified || gw.called || stderr.String() != want {
		t.Fatalf("code=%d gateway called=%t stderr=%q, want %q", code, gw.called, stderr.String(), want)
	}
}

type outdatedRules struct {
	refreshed bool
	oldError  error
}

func (o *outdatedRules) version() string {
	if o.refreshed {
		return "new"
	}
	return "old"
}

func (o *outdatedRules) Hold(context.Context, string) (string, func()) {
	return o.version(), func() {}
}

func (o *outdatedRules) Refresh(context.Context, string) (string, error) {
	o.refreshed = true
	return o.version(), nil
}

func (o *outdatedRules) RefreshInBackground(string) error { return nil }

func (o *outdatedRules) Load(string) (domain.PreflightConfig, error) {
	contract := domain.DefaultPullRequestContract()
	if !o.refreshed {
		if o.oldError != nil {
			return domain.PreflightConfig{}, o.oldError
		}
		contract.Body.RequiredSections = []string{"## Dropped by the new rules"}
	}
	return domain.PreflightConfig{Contract: contract}, nil
}

func TestPRCreateValidatesAgainWithRefreshedRules(t *testing.T) {
	for name, rules := range map[string]*outdatedRules{
		"another contract":       {},
		"rules that cannot load": {oldError: errors.New("unsupported schemaVersion")},
	} {
		t.Run(name, func(t *testing.T) {
			gw := &fakeGateway{}
			var stderr bytes.Buffer
			code := prcreate.RunCLI(t.Context(), []string{"--title", "feat: current contract", "--body", "Closes #1"}, prcreate.CommandDeps{
				Describer: rules,
				Rules:     rules,
				Gateway:   gw,
				Renderer:  renderer.New(),
				Stdout:    &bytes.Buffer{},
				Stderr:    &stderr,
				WorkDir:   t.TempDir(),
			})
			if code != domain.ExitOK || !gw.called {
				t.Errorf("exit = %d, created = %t, stderr = %s", code, gw.called, stderr.String())
			}
		})
	}
}
