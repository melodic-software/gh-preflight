package githubcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

var (
	watchConclusionPattern = regexp.MustCompile(`(?i)completed with ['"]?([a-z0-9_-]+)['"]?`)
	exitStatusPattern      = regexp.MustCompile(`exit status (\d+)`)
)

// EnvCommandRunner executes a CLI invocation with optional additional environment variables.
type EnvCommandRunner func(ctx context.Context, bin string, args []string, stdin []byte, extraEnv []string) (stdout []byte, stderr []byte, err error)

func defaultEnvCommandRunner(ctx context.Context, bin string, args []string, stdin []byte, extraEnv []string) ([]byte, []byte, error) {
	if bin == "" {
		bin = ghBinary
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return nil, nil, fmt.Errorf("gh executable not found on PATH: %w", err)
	}
	cmd := exec.CommandContext(ctx, resolved, args...)
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	runErr := cmd.Run()
	return outBuf.Bytes(), errBuf.Bytes(), runErr
}

// Dispatcher implements domain.CapabilityDispatcher and domain.RemoteFileReader via `gh`.
type Dispatcher struct {
	Binary    string
	Runner    CommandRunner
	EnvRunner EnvCommandRunner
}

// NewDispatcher returns a Dispatcher invoking `gh` from PATH.
func NewDispatcher() *Dispatcher {
	return &Dispatcher{
		Binary:    ghBinary,
		Runner:    defaultCommandRunner,
		EnvRunner: defaultEnvCommandRunner,
	}
}

func (d *Dispatcher) run(ctx context.Context, args []string, stdin []byte) ([]byte, []byte, error) {
	return d.runWithEnv(ctx, args, stdin, nil)
}

func (d *Dispatcher) runWithEnv(ctx context.Context, args []string, stdin []byte, extraEnv []string) ([]byte, []byte, error) {
	bin := d.Binary
	if bin == "" {
		bin = ghBinary
	}
	if d.EnvRunner != nil {
		return d.EnvRunner(ctx, bin, args, stdin, extraEnv)
	}
	if d.Runner != nil {
		return d.Runner(ctx, bin, args, stdin)
	}
	return defaultEnvCommandRunner(ctx, bin, args, stdin, extraEnv)
}

func invalidRepositoryError(repoSlug string) error {
	return fmt.Errorf("invalid repository %q (expected [HOST/]OWNER/REPO)", repoSlug)
}

func repositoryEndpoint(repoSlug string) (host string, endpoint string, err error) {
	host, owner, repo, ok := domain.SplitHostOwnerRepo(repoSlug)
	if !ok {
		return "", "", invalidRepositoryError(repoSlug)
	}
	return host, fmt.Sprintf("repos/%s/%s", url.PathEscape(owner), url.PathEscape(repo)), nil
}

// ReadRepoFile reads a file from a remote GitHub repository via the Contents API.
// Returns found=false, err=nil when GitHub responds with 404 Not Found.
func (d *Dispatcher) ReadRepoFile(ctx context.Context, repoSlug string, filePath string, ref string) ([]byte, bool, error) {
	host, repoEndpoint, err := repositoryEndpoint(repoSlug)
	if err != nil {
		return nil, false, err
	}
	cleanPath := strings.TrimPrefix(strings.TrimSpace(filePath), "/")
	if cleanPath == "" {
		return nil, false, fmt.Errorf("remote file path must not be empty")
	}

	segments := strings.Split(cleanPath, "/")
	for i, seg := range segments {
		segments[i] = url.PathEscape(seg)
	}
	endpoint := fmt.Sprintf("%s/contents/%s", repoEndpoint, strings.Join(segments, "/"))
	if trimmedRef := strings.TrimSpace(ref); trimmedRef != "" {
		endpoint += "?ref=" + url.QueryEscape(trimmedRef)
	}

	args := appendHostnameFlag([]string{
		"api", endpoint,
		"-H", "Accept: application/vnd.github.raw+json",
	}, host)
	stdout, stderr, err := d.run(ctx, args, nil)
	if err != nil {
		if isNotFoundOutput(stderr, stdout) {
			return nil, false, nil
		}
		return nil, false, formatGHAPIError("read remote file", endpoint, stderr, err)
	}
	return stdout, true, nil
}

// GetRepositoryMetadata fetches numeric repository ID and visibility metadata via `gh api repos/<owner>/<repo>`.
func (d *Dispatcher) GetRepositoryMetadata(ctx context.Context, repoSlug string) (domain.RepositoryMetadata, error) {
	host, endpoint, err := repositoryEndpoint(repoSlug)
	if err != nil {
		return domain.RepositoryMetadata{}, err
	}
	args := appendHostnameFlag([]string{"api", endpoint}, host)
	stdout, stderr, err := d.run(ctx, args, nil)
	if err != nil {
		return domain.RepositoryMetadata{}, formatGHAPIError("read repository metadata", endpoint, stderr, err)
	}
	var payload struct {
		ID         int64  `json:"id"`
		Visibility string `json:"visibility"`
		Private    bool   `json:"private"`
	}
	if err := json.Unmarshal(stdout, &payload); err != nil {
		return domain.RepositoryMetadata{}, fmt.Errorf("parse repository metadata for %s: %w", repoSlug, err)
	}
	if payload.ID <= 0 {
		return domain.RepositoryMetadata{}, fmt.Errorf("repository metadata for %s returned invalid numeric id %d", repoSlug, payload.ID)
	}
	vis := strings.ToLower(strings.TrimSpace(payload.Visibility))
	if vis == "" {
		if payload.Private {
			vis = "private"
		} else {
			vis = "public"
		}
	}
	return domain.RepositoryMetadata{
		ID:         payload.ID,
		Visibility: vis,
		Private:    payload.Private,
	}, nil
}

// DispatchWorkflow triggers a workflow_dispatch event via `gh workflow run`.
func (d *Dispatcher) DispatchWorkflow(ctx context.Context, req domain.WorkflowDispatchRequest) (domain.WorkflowDispatchResult, error) {
	if strings.TrimSpace(req.Workflow) == "" {
		return domain.WorkflowDispatchResult{}, fmt.Errorf("workflow name or file is required")
	}
	args := []string{"workflow", "run", strings.TrimSpace(req.Workflow)}
	if strings.TrimSpace(req.Repo) != "" {
		args = append(args, "-R", strings.TrimSpace(req.Repo))
	}
	if strings.TrimSpace(req.Ref) != "" {
		args = append(args, "-r", strings.TrimSpace(req.Ref))
	}
	if len(req.Inputs) > 0 {
		keys := make([]string, 0, len(req.Inputs))
		for k := range req.Inputs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			args = append(args, "-f", fmt.Sprintf("%s=%s", k, req.Inputs[k]))
		}
	}

	stdout, stderr, err := d.run(ctx, args, nil)
	if err != nil {
		detail := strings.TrimSpace(string(stderr))
		if detail != "" {
			return domain.WorkflowDispatchResult{}, fmt.Errorf("gh workflow run %s: %w: %s", req.Workflow, err, detail)
		}
		return domain.WorkflowDispatchResult{}, fmt.Errorf("gh workflow run %s: %w", req.Workflow, err)
	}

	combined := strings.TrimSpace(string(stdout))
	if combined == "" {
		combined = strings.TrimSpace(string(stderr))
	}
	return domain.WorkflowDispatchResult{
		Workflow: req.Workflow,
		Repo:     req.Repo,
		Ref:      req.Ref,
		RunURL:   extractFirstHTTPSURL(combined),
		Output:   combined,
	}, nil
}

// WatchRun watches a workflow run to completion via `gh run watch <runID> --exit-status`,
// bounded by ctx and propagating GH_HOST for non-default GitHub hosts.
func (d *Dispatcher) WatchRun(ctx context.Context, req domain.WatchRunRequest) (domain.WatchRunResult, error) {
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		return domain.WatchRunResult{}, fmt.Errorf("workflow run ID is required")
	}

	repoRef, args := watchArguments(runID, req)

	var extraEnv []string
	if host := resolveWatchHost(req.Repo, req.RunURL); host != "" && !strings.EqualFold(host, "github.com") {
		extraEnv = append(extraEnv, "GH_HOST="+host)
	}

	stdout, stderr, err := d.runWithEnv(ctx, args, nil, extraEnv)
	combined := combineOutputs(stdout, stderr)
	parsedConclusion := parseWatchConclusion(combined)

	if err == nil {
		conclusion := parsedConclusion
		if conclusion == "" {
			conclusion = "success"
		}
		return domain.WatchRunResult{
			RunID:      runID,
			RunURL:     req.RunURL,
			Status:     "completed",
			Conclusion: conclusion,
			ExitCode:   0,
			Output:     combined,
		}, nil
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return domain.WatchRunResult{
			RunID:      runID,
			RunURL:     req.RunURL,
			Status:     "timed_out",
			Conclusion: "timed_out",
			ExitCode:   extractExitCode(err, 124),
			Output:     combined,
		}, ctxErr
	}

	if exitCode, isExit := extractProcessExitCode(err, parsedConclusion != ""); isExit {
		if viewStatus, viewConclusion, completed := d.inspectCompletedRun(ctx, runID, repoRef, extraEnv); completed {
			conclusion := viewConclusion
			if conclusion == "" {
				conclusion = parsedConclusion
			}
			if conclusion == "" {
				conclusion = "failure"
			}
			return domain.WatchRunResult{
				RunID:      runID,
				RunURL:     req.RunURL,
				Status:     viewStatus,
				Conclusion: conclusion,
				ExitCode:   exitCode,
				Output:     combined,
			}, nil
		}
	}

	if combined != "" {
		return domain.WatchRunResult{}, fmt.Errorf("gh run watch %s: %w: %s", runID, err, combined)
	}
	return domain.WatchRunResult{}, fmt.Errorf("gh run watch %s: %w", runID, err)
}

func watchArguments(runID string, req domain.WatchRunRequest) (string, []string) {
	repoRef := ""
	if canonical, ok := domain.FormatRepoRef(req.Repo); ok {
		repoRef = canonical
	} else if trimmedRepo := strings.TrimSpace(req.Repo); trimmedRepo != "" {
		repoRef = trimmedRepo
	}

	args := []string{"run", "watch", runID}
	if repoRef != "" {
		args = append(args, "-R", repoRef)
	}
	if req.Interval > 0 {
		intervalSec := int(req.Interval / time.Second)
		if intervalSec < 1 {
			intervalSec = 1
		}
		args = append(args, "-i", strconv.Itoa(intervalSec))
	}
	args = append(args, "--exit-status")
	return repoRef, args
}

func (d *Dispatcher) inspectCompletedRun(ctx context.Context, runID string, repoRef string, extraEnv []string) (status string, conclusion string, completed bool) {
	args := []string{"run", "view", runID}
	if repoRef != "" {
		args = append(args, "-R", repoRef)
	}
	args = append(args, "--json", "status,conclusion")

	stdout, _, err := d.runWithEnv(ctx, args, nil, extraEnv)
	if err != nil {
		return "", "", false
	}
	var resp struct {
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	}
	if err := json.Unmarshal(stdout, &resp); err != nil {
		return "", "", false
	}
	normalizedStatus := strings.ToLower(strings.TrimSpace(resp.Status))
	if normalizedStatus != "completed" {
		return "", "", false
	}
	return normalizedStatus, strings.ToLower(strings.TrimSpace(resp.Conclusion)), true
}

func resolveWatchHost(repoSlug string, runURL string) string {
	if host, _, _, ok := domain.SplitHostOwnerRepo(repoSlug); ok && host != "" {
		return host
	}
	if parsed, err := url.Parse(strings.TrimSpace(runURL)); err == nil && parsed.Hostname() != "" {
		return strings.ToLower(parsed.Hostname())
	}
	return ""
}

func parseWatchConclusion(output string) string {
	m := watchConclusionPattern.FindStringSubmatch(output)
	if len(m) == 2 {
		return strings.ToLower(strings.TrimSpace(m[1]))
	}
	return ""
}

func extractProcessExitCode(err error, hasConclusion bool) (int, bool) {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), true
	}
	if m := exitStatusPattern.FindStringSubmatch(err.Error()); len(m) == 2 {
		if code, convErr := strconv.Atoi(m[1]); convErr == nil {
			return code, true
		}
	}
	if hasConclusion {
		return 1, true
	}
	return 0, false
}

func extractExitCode(err error, fallback int) int {
	if code, ok := extractProcessExitCode(err, false); ok {
		return code
	}
	return fallback
}

func combineOutputs(stdout []byte, stderr []byte) string {
	out := strings.TrimSpace(string(stdout))
	errOut := strings.TrimSpace(string(stderr))
	switch {
	case out != "" && errOut != "":
		return out + "\n" + errOut
	case out != "":
		return out
	default:
		return errOut
	}
}

func isNotFoundOutput(stderr []byte, stdout []byte) bool {
	combined := strings.ToLower(string(stderr) + "\n" + string(stdout))
	return strings.Contains(combined, "http 404") ||
		strings.Contains(combined, "\"status\": \"404\"") ||
		strings.Contains(combined, "\"status\":\"404\"") ||
		strings.Contains(combined, "404 not found")
}

func extractFirstHTTPSURL(text string) string {
	for _, field := range strings.Fields(text) {
		trimmed := strings.TrimRight(field, ".,);")
		if strings.HasPrefix(trimmed, "https://") {
			return trimmed
		}
	}
	return ""
}
