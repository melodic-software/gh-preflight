package dispatch_test

import (
	"context"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestDispatchWatchIntervalAndDuration(t *testing.T) {
	const runURL = "https://github.com/acme/widget/actions/runs/556680"

	for name, tc := range map[string]struct {
		userCfg        string
		flags          []string
		disp           fakeDispatcher
		clockStep      time.Duration
		wantExit       int
		wantTiming     watchTiming
		wantStatus     string
		wantConclusion string
	}{
		"defaults interval to 90s and records DurationMs on completion": {
			disp:           fakeDispatcher{runURL: runURL, watchResult: domain.WatchRunResult{Status: "completed", Conclusion: "success"}},
			clockStep:      1500 * time.Millisecond,
			wantExit:       domain.ExitOK,
			wantTiming:     watchTiming{90 * time.Second, "1m30s", 1500},
			wantStatus:     "completed",
			wantConclusion: "success",
		},
		"honors config.json watchInterval and records DurationMs on timeout": {
			userCfg:        `{"watchInterval":"45s"}`,
			flags:          []string{"--watch-timeout", "10s"},
			disp:           fakeDispatcher{runURL: runURL, watchErr: context.DeadlineExceeded},
			clockStep:      10 * time.Second,
			wantExit:       domain.ExitFindings,
			wantTiming:     watchTiming{45 * time.Second, "45s", 10_000},
			wantStatus:     "timed_out",
			wantConclusion: "timed_out",
		},
		"CLI --watch-interval overrides config.json and records DurationMs on failed run": {
			userCfg:        `{"watchInterval":"45s"}`,
			flags:          []string{"--watch-interval", "1m"},
			disp:           fakeDispatcher{runURL: runURL, watchResult: domain.WatchRunResult{Status: "completed", Conclusion: "failure", ExitCode: 1}},
			clockStep:      2250 * time.Millisecond,
			wantExit:       domain.ExitFindings,
			wantTiming:     watchTiming{time.Minute, "1m0s", 2250},
			wantStatus:     "completed",
			wantConclusion: "failure",
		},
	} {
		t.Run(name, func(t *testing.T) {
			repoDir, loader := setupDispatchFixture(t, tc.userCfg)
			cli := dispatchCLI{loader: loader, repoDir: repoDir, slug: "acme/widget", now: steppingClock(tc.clockStep)}
			args := append([]string{"--workflow", "worker.yml", "--capability", "code-audit", "--watch", "--json"}, tc.flags...)
			rep := cli.run(&tc.disp, args...).report(t, tc.wantExit)
			requireWatchTiming(t, &tc.disp, rep, tc.wantTiming)
			if rep.WatchStatus != tc.wantStatus || rep.WatchConclusion != tc.wantConclusion {
				t.Fatalf("status=%q conclusion=%q, want %q and %q", rep.WatchStatus, rep.WatchConclusion, tc.wantStatus, tc.wantConclusion)
			}
		})
	}
}

func TestDispatchRefusesInvalidWatchIntervals(t *testing.T) {
	repoDir, loader := setupDispatchFixture(t, "")
	cli := dispatchCLI{loader: loader, repoDir: repoDir, slug: "acme/widget"}
	for _, bad := range []string{"0s", "-5s", "500ms", "1500ms", "bogus"} {
		run := cli.run(&fakeDispatcher{}, "--workflow", "worker.yml", "--capability", "code-audit", "--watch", "--watch-interval", bad)
		if !run.refusedWith("--watch-interval") {
			t.Fatalf("got %+v, want a refusal with %q", run, "--watch-interval")
		}
	}
}

func steppingClock(step time.Duration) func() time.Time {
	next := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	return func() time.Time {
		now := next
		next = next.Add(step)
		return now
	}
}

type watchTiming struct {
	interval time.Duration
	label    string
	ms       int64
}

func requireWatchTiming(t *testing.T, disp *fakeDispatcher, rep domain.DispatchReport, want watchTiming) {
	t.Helper()
	if len(disp.watched) != 1 || disp.watched[0].Interval != want.interval {
		t.Fatalf("expected %s interval, got %+v", want.interval, disp.watched)
	}
	if rep.WatchInterval != want.label || rep.DurationMs != want.ms {
		t.Fatalf("expected WatchInterval=%s DurationMs=%d, got %+v", want.label, want.ms, rep)
	}
}
