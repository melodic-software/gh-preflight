package dispatch_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/dispatch"
)

func TestDispatchWatchIntervalAndDuration(t *testing.T) {
	repoDir := t.TempDir()
	userDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoDir, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".github", "workflows", "worker.yml"), []byte(sampleWorkflowYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "automation.json"), []byte(`{
  "schemaVersion": 1,
  "capabilities": {
    "code-audit": { "enabled": true, "allowedEffects": ["read-only"] }
  }
}`), 0o600); err != nil {
		t.Fatal(err)
	}

	newLoader := func() *configloader.Loader {
		return &configloader.Loader{
			UserConfigPath: filepath.Join(userDir, "nonexistent.json"),
			EnvLookup:      func(string) string { return "" },
		}
	}

	makeClock := func(step time.Duration) func() time.Time {
		base := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		calls := 0
		return func() time.Time {
			ts := base.Add(time.Duration(calls) * step)
			calls++
			return ts
		}
	}

	t.Run("defaults interval to 90s and records DurationMs on completion", func(t *testing.T) {
		disp := &fakeDispatcher{
			runURL: "https://github.com/acme/widget/actions/runs/556680",
			watchResult: domain.WatchRunResult{
				Status:     "completed",
				Conclusion: "success",
				ExitCode:   0,
			},
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml", "--capability", "code-audit",
			"--watch", "--json",
		}, dispatch.CommandDeps{
			Describer:       newLoader(),
			RemoteDescriber: newLoader(),
			SlugResolver:    fakeSlugResolver{slug: "acme/widget"},
			Dispatcher:      disp,
			Renderer:        renderer.New(),
			Stdin:           strings.NewReader(""),
			Stdout:          &stdout,
			Stderr:          &stderr,
			WorkDir:         repoDir,
			Now:             makeClock(1500 * time.Millisecond),
		})
		if code != domain.ExitOK {
			t.Fatalf("default watch interval exit=%d stderr=%s", code, stderr.String())
		}
		if len(disp.watched) != 1 || disp.watched[0].Interval != 90*time.Second {
			t.Fatalf("expected default 90s interval, got %+v", disp.watched)
		}
		var rep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if rep.WatchInterval != "1m30s" || rep.DurationMs != 1500 {
			t.Fatalf("expected WatchInterval=1m30s DurationMs=1500, got %+v", rep)
		}
	})

	t.Run("honors config.json watchInterval and records DurationMs on timeout", func(t *testing.T) {
		cfgUserDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(cfgUserDir, "config.json"), []byte(`{"watchInterval":"45s"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfgLoader := &configloader.Loader{
			UserConfigPath: filepath.Join(cfgUserDir, "config.json"),
			EnvLookup:      func(string) string { return "" },
		}
		dispTimeout := &fakeDispatcher{
			runURL:   "https://github.com/acme/widget/actions/runs/556681",
			watchErr: context.DeadlineExceeded,
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml", "--capability", "code-audit",
			"--watch", "--watch-timeout", "10s", "--json",
		}, dispatch.CommandDeps{
			Describer:       cfgLoader,
			RemoteDescriber: cfgLoader,
			SlugResolver:    fakeSlugResolver{slug: "acme/widget"},
			Dispatcher:      dispTimeout,
			Renderer:        renderer.New(),
			Stdin:           strings.NewReader(""),
			Stdout:          &stdout,
			Stderr:          &stderr,
			WorkDir:         repoDir,
			Now:             makeClock(10 * time.Second),
		})
		if code != domain.ExitFindings {
			t.Fatalf("timeout exit=%d, want ExitFindings", code)
		}
		if len(dispTimeout.watched) != 1 || dispTimeout.watched[0].Interval != 45*time.Second {
			t.Fatalf("expected config.json 45s interval, got %+v", dispTimeout.watched)
		}
		var timeoutRep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &timeoutRep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if timeoutRep.WatchInterval != "45s" || timeoutRep.DurationMs != 10_000 || timeoutRep.WatchStatus != "timed_out" {
			t.Fatalf("unexpected timeout report: %+v", timeoutRep)
		}
	})

	t.Run("CLI --watch-interval overrides config.json and records DurationMs on failed run", func(t *testing.T) {
		cfgUserDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(cfgUserDir, "config.json"), []byte(`{"watchInterval":"45s"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfgLoader := &configloader.Loader{
			UserConfigPath: filepath.Join(cfgUserDir, "config.json"),
			EnvLookup:      func(string) string { return "" },
		}
		dispOverride := &fakeDispatcher{
			runURL: "https://github.com/acme/widget/actions/runs/556682",
			watchResult: domain.WatchRunResult{
				Status:     "completed",
				Conclusion: "failure",
				ExitCode:   1,
			},
		}
		var stdout, stderr bytes.Buffer
		code := dispatch.RunCLI(context.Background(), []string{
			"--workflow", "worker.yml", "--capability", "code-audit",
			"--watch", "--watch-interval", "1m", "--json",
		}, dispatch.CommandDeps{
			Describer:       cfgLoader,
			RemoteDescriber: cfgLoader,
			SlugResolver:    fakeSlugResolver{slug: "acme/widget"},
			Dispatcher:      dispOverride,
			Renderer:        renderer.New(),
			Stdin:           strings.NewReader(""),
			Stdout:          &stdout,
			Stderr:          &stderr,
			WorkDir:         repoDir,
			Now:             makeClock(2250 * time.Millisecond),
		})
		if code != domain.ExitFindings {
			t.Fatalf("failed run exit=%d, want ExitFindings", code)
		}
		if len(dispOverride.watched) != 1 || dispOverride.watched[0].Interval != time.Minute {
			t.Fatalf("expected 1m CLI override interval, got %+v", dispOverride.watched)
		}
		var failRep domain.DispatchReport
		if err := json.Unmarshal(stdout.Bytes(), &failRep); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if failRep.WatchInterval != "1m0s" || failRep.DurationMs != 2250 || failRep.WatchConclusion != "failure" {
			t.Fatalf("unexpected failed watch report: %+v", failRep)
		}
	})

	t.Run("rejects invalid --watch-interval values", func(t *testing.T) {
		for _, bad := range []string{"0s", "-5s", "500ms", "1500ms", "bogus"} {
			var stdout, stderr bytes.Buffer
			code := dispatch.RunCLI(context.Background(), []string{
				"--workflow", "worker.yml", "--capability", "code-audit",
				"--watch", "--watch-interval", bad,
			}, dispatch.CommandDeps{
				Describer:  newLoader(),
				Dispatcher: &fakeDispatcher{},
				Renderer:   renderer.New(),
				Stdin:      strings.NewReader(""),
				Stdout:     &stdout,
				Stderr:     &stderr,
				WorkDir:    repoDir,
			})
			if code != domain.ExitConfigError {
				t.Fatalf("bad interval %q exit=%d, want ExitConfigError", bad, code)
			}
			if !strings.Contains(stderr.String(), "--watch-interval") {
				t.Fatalf("expected --watch-interval error for %q, got %q", bad, stderr.String())
			}
		}
	})
}
