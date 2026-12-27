package dispatch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	defaultWatchTimeout  = 15 * time.Minute
	defaultWatchInterval = 90 * time.Second
)

func parseWatchTimeout(raw string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultWatchTimeout, nil
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("invalid --watch-timeout %q: %w", raw, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("invalid --watch-timeout %q: duration must be positive", raw)
	}
	return d, nil
}

func parseWatchInterval(raw string, source string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultWatchInterval, nil
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w", source, raw, err)
	}
	if d < time.Second {
		return 0, fmt.Errorf("invalid %s %q: duration must be at least 1s", source, raw)
	}
	if d%time.Second != 0 {
		return 0, fmt.Errorf("invalid %s %q: duration must be a whole number of seconds", source, raw)
	}
	return d, nil
}

type watchExecution struct {
	report   domain.DispatchReport
	timeout  time.Duration
	interval time.Duration
	asJSON   bool
	workflow string
}

func watchDispatchedRun(ctx context.Context, exec watchExecution, deps CommandDeps) int {
	report := exec.report
	runID, ok := domain.ExtractWorkflowRunID(report.RunURL)
	if !ok {
		report.OK = false
		report.WatchStatus = "error"
		report.Diagnostics = []domain.Diagnostic{
			{
				CheckID:     CheckID,
				Rule:        RuleWatchRunIDMissing,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("Dispatched workflow %q, but could not extract a numeric run ID from run URL %q for --watch.", exec.workflow, report.RunURL),
				Remediation: "Inspect the workflow run directly via `gh run list` or upgrade `gh` so `gh workflow run` prints the created run URL.",
			},
		}
		return renderDispatchOutcome(report, exec.asJSON, deps)
	}

	report.RunID = runID
	if !exec.asJSON {
		_, _ = fmt.Fprintf(deps.Stderr, "Watching workflow run %s (%s)...\n", runID, report.RunURL)
	}

	watchCtx, cancel := context.WithTimeout(ctx, exec.timeout)
	defer cancel()

	now := deps.Now
	if now == nil {
		now = time.Now
	}
	started := now()

	res, err := deps.Dispatcher.WatchRun(watchCtx, domain.WatchRunRequest{
		Repo:     report.Repo,
		RunID:    runID,
		RunURL:   report.RunURL,
		Interval: exec.interval,
	})
	report.DurationMs = now().Sub(started).Milliseconds()
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(watchCtx.Err(), context.DeadlineExceeded) {
			report.OK = false
			report.WatchStatus = "timed_out"
			report.WatchConclusion = "timed_out"
			report.Diagnostics = []domain.Diagnostic{
				{
					CheckID:     CheckID,
					Rule:        RuleWatchTimeout,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("Timed out watching workflow run %s after %s.", runID, exec.timeout),
					Remediation: fmt.Sprintf("Increase --watch-timeout or inspect %s directly.", report.RunURL),
				},
			}
			return renderDispatchOutcome(report, exec.asJSON, deps)
		}
		report.OK = false
		report.WatchStatus = "error"
		report.Diagnostics = []domain.Diagnostic{
			{
				CheckID:     CheckID,
				Rule:        RuleWatchFailed,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("Failed watching workflow run %s: %v", runID, err),
				Remediation: fmt.Sprintf("Inspect %s directly via `gh run view %s`.", report.RunURL, runID),
			},
		}
		return renderDispatchOutcome(report, exec.asJSON, deps)
	}

	status := strings.TrimSpace(res.Status)
	if status == "" {
		status = "completed"
	}
	conclusion := strings.TrimSpace(res.Conclusion)
	if conclusion == "" {
		if res.ExitCode == 0 {
			conclusion = "success"
		} else {
			conclusion = "failure"
		}
	}

	report.WatchStatus = status
	report.WatchConclusion = conclusion
	succeeded := res.ExitCode == 0 && strings.EqualFold(conclusion, "success")
	if !succeeded {
		report.OK = false
		report.Diagnostics = []domain.Diagnostic{
			{
				CheckID:     CheckID,
				Rule:        RuleWatchRunFailed,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("Watched workflow run %s finished with conclusion %q (exit %d).", runID, conclusion, res.ExitCode),
				Remediation: fmt.Sprintf("Inspect failing logs at %s.", report.RunURL),
			},
		}
		return renderDispatchOutcome(report, exec.asJSON, deps)
	}

	report.OK = true
	return renderDispatchOutcome(report, exec.asJSON, deps)
}

func renderDispatchOutcome(report domain.DispatchReport, asJSON bool, deps CommandDeps) int {
	out := deps.Stdout
	if !report.OK && !asJSON {
		out = deps.Stderr
	}
	if err := deps.Renderer.RenderDispatch(out, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: render output: %v\n", err)
		return domain.ExitConfigError
	}
	if !report.OK {
		return domain.ExitFindings
	}
	return domain.ExitOK
}
