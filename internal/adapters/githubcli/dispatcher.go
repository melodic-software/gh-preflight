package githubcli

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

// Dispatcher implements domain.CapabilityDispatcher and domain.RemoteFileReader via `gh`.
type Dispatcher struct {
	Binary string
	Runner CommandRunner
}

// NewDispatcher returns a Dispatcher invoking `gh` from PATH.
func NewDispatcher() *Dispatcher {
	return &Dispatcher{
		Binary: ghBinary,
		Runner: defaultCommandRunner,
	}
}

func (d *Dispatcher) run(ctx context.Context, args []string, stdin []byte) ([]byte, []byte, error) {
	runner := d.Runner
	if runner == nil {
		runner = defaultCommandRunner
	}
	bin := d.Binary
	if bin == "" {
		bin = ghBinary
	}
	return runner(ctx, bin, args, stdin)
}

// ReadRepoFile reads a file from a remote GitHub repository via the Contents API.
// Returns found=false, err=nil when GitHub responds with 404 Not Found.
func (d *Dispatcher) ReadRepoFile(ctx context.Context, repoSlug string, filePath string, ref string) ([]byte, bool, error) {
	host, owner, repo, ok := domain.SplitHostOwnerRepo(repoSlug)
	if !ok {
		return nil, false, fmt.Errorf("invalid repository %q (expected [HOST/]OWNER/REPO)", repoSlug)
	}
	cleanPath := strings.TrimPrefix(strings.TrimSpace(filePath), "/")
	if cleanPath == "" {
		return nil, false, fmt.Errorf("remote file path must not be empty")
	}

	segments := strings.Split(cleanPath, "/")
	for i, seg := range segments {
		segments[i] = url.PathEscape(seg)
	}
	endpoint := fmt.Sprintf("repos/%s/%s/contents/%s", url.PathEscape(owner), url.PathEscape(repo), strings.Join(segments, "/"))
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
