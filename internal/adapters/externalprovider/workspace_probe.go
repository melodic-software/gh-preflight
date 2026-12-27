package externalprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/workdir"
)

const tokenRepoSlug = "${REPO_SLUG}"

type workspaceProbeWireResponse struct {
	SchemaVersion string                  `json:"schemaVersion"`
	Workspaces    []domain.WorkspaceEntry `json:"workspaces"`
	Failures      []domain.ProbeFailure   `json:"failures"`
}

// WorkspaceProbe adapts a declarative preflight.workspace-probe.v1 command to
// domain.ExternalWorkspaceProbe, enforcing the same trust boundary as Provider
// and failing soft into ProbeFailure entries so peer discovery stays resilient.
type WorkspaceProbe struct {
	spec         domain.WorkspaceProbeSpec
	trusted      bool
	trustMessage string
	env          []string
}

// NewWorkspaceProbe constructs a trust-evaluated workspace-probe adapter.
func NewWorkspaceProbe(spec domain.WorkspaceProbeSpec, repoCtx domain.RepoContext) *WorkspaceProbe {
	trusted, reason := evaluateWorkspaceProbeTrust(spec, repoCtx)
	return &WorkspaceProbe{
		spec:         spec,
		trusted:      trusted,
		trustMessage: reason,
		env:          repoCtx.Env,
	}
}

// ID returns the configured workspace probe identifier.
func (p *WorkspaceProbe) ID() string {
	return p.spec.ID
}

// ProbeWorkspaces runs the external workspace-probe provider if trusted, or records
// an UNVERIFIED failure without executing when untrusted, missing, timed out, or malformed.
func (p *WorkspaceProbe) ProbeWorkspaces(ctx context.Context, req domain.WorkspaceProbeRequest) (domain.WorkspaceProbeResult, error) {
	if !p.trusted {
		return domain.WorkspaceProbeResult{
			Failures: []domain.ProbeFailure{
				{
					Source: p.spec.ID,
					Reason: p.trustMessage,
				},
			},
		}, nil
	}

	if len(p.spec.Command) == 0 {
		return domain.WorkspaceProbeResult{
			Failures: []domain.ProbeFailure{
				{
					Source: p.spec.ID,
					Reason: "workspace probe command is empty",
				},
			},
		}, nil
	}

	expandedCmd := expandProbeSlice(p.spec.Command, p.spec.ProviderDir, req.RepoRoot, req.RepoSlug)
	expandedArgs := expandProbeSlice(p.spec.Args, p.spec.ProviderDir, req.RepoRoot, req.RepoSlug)
	bin := resolveExecutable(expandedCmd[0], req.RepoRoot)
	args := append(append([]string(nil), expandedCmd[1:]...), expandedArgs...)

	if _, err := exec.LookPath(bin); err != nil {
		return domain.WorkspaceProbeResult{
			Failures: []domain.ProbeFailure{
				{
					Source: p.spec.ID,
					Reason: fmt.Sprintf("executable %q not found on PATH", bin),
				},
			},
		}, nil
	}

	timeoutSec := p.spec.EffectiveTimeoutSeconds()
	if req.TimeoutSeconds > 0 && req.TimeoutSeconds < timeoutSec {
		timeoutSec = req.TimeoutSeconds
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	cmd := exec.CommandContext(runCtx, bin, args...)
	configureProbeProcessGroup(cmd)
	if req.RepoRoot != "" {
		cmd.Dir = req.RepoRoot
	}
	if len(p.env) > 0 {
		cmd.Env = p.env
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return domain.WorkspaceProbeResult{
			Failures: []domain.ProbeFailure{
				{
					Source: p.spec.ID,
					Reason: fmt.Sprintf("timed out after %ds", timeoutSec),
				},
			},
		}, nil
	}

	if err != nil {
		return domain.WorkspaceProbeResult{
			Failures: []domain.ProbeFailure{
				{
					Source: p.spec.ID,
					Reason: fmt.Sprintf("execution failed: %s", firstNonEmpty(stderr.String(), stdout.String(), err.Error())),
				},
			},
		}, nil
	}

	return parseWorkspaceProbeOutput(p.spec.ID, stdout.String()), nil
}

func parseWorkspaceProbeOutput(probeID string, stdout string) domain.WorkspaceProbeResult {
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return domain.WorkspaceProbeResult{
			Failures: []domain.ProbeFailure{
				{
					Source: probeID,
					Reason: fmt.Sprintf("empty stdout (expected %s JSON)", domain.SchemaVersionWorkspaceProbe),
				},
			},
		}
	}

	var resp workspaceProbeWireResponse
	if err := json.Unmarshal([]byte(trimmed), &resp); err != nil {
		return domain.WorkspaceProbeResult{
			Failures: []domain.ProbeFailure{
				{
					Source: probeID,
					Reason: fmt.Sprintf("invalid JSON output: %v", err),
				},
			},
		}
	}

	if resp.SchemaVersion != domain.SchemaVersionWorkspaceProbe {
		return domain.WorkspaceProbeResult{
			Failures: []domain.ProbeFailure{
				{
					Source: probeID,
					Reason: fmt.Sprintf("unsupported schemaVersion %q (expected %q)", resp.SchemaVersion, domain.SchemaVersionWorkspaceProbe),
				},
			},
		}
	}

	workspaces := make([]domain.WorkspaceEntry, 0, len(resp.Workspaces))
	for _, ws := range resp.Workspaces {
		ws.Host = strings.TrimSpace(ws.Host)
		if ws.Host == "" {
			ws.Host = probeID
		}
		ws.Path = filepath.ToSlash(strings.TrimSpace(ws.Path))
		ws.RepoSlug = strings.TrimSpace(ws.RepoSlug)
		ws.Branch = strings.TrimSpace(ws.Branch)
		if ws.Branch == "" {
			ws.Branch = "(unknown)"
		}
		workspaces = append(workspaces, ws)
	}

	failures := make([]domain.ProbeFailure, 0, len(resp.Failures))
	for _, f := range resp.Failures {
		src := strings.TrimSpace(f.Source)
		if src == "" {
			src = probeID
		} else if !strings.HasPrefix(src, probeID+"/") && src != probeID {
			src = probeID + "/" + src
		}
		reason := strings.TrimSpace(f.Reason)
		if reason == "" {
			reason = "probe reported unspecified failure"
		}
		failures = append(failures, domain.ProbeFailure{
			Source: src,
			Reason: reason,
		})
	}

	return domain.WorkspaceProbeResult{
		Workspaces: workspaces,
		Failures:   failures,
	}
}

func evaluateWorkspaceProbeTrust(spec domain.WorkspaceProbeSpec, repoCtx domain.RepoContext) (bool, string) {
	if spec.Source == domain.ExternalSourceUser || spec.Source == domain.ExternalSourceEnv {
		return true, ""
	}
	if workdir.IsRepoTrusted(repoCtx.RepoRoot, repoCtx.TrustRepoProviders, repoCtx.TrustedRepos) {
		return true, ""
	}
	return false, fmt.Sprintf("refused untrusted repo-local workspace probe %q from %s (add repo to trustedRepos or pass --trust-repo-providers)", spec.ID, spec.ManifestPath)
}

func expandProbeSlice(items []string, providerDir string, repoRoot string, repoSlug string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		expanded := expandTokens(item, providerDir, repoRoot, "")
		out[i] = strings.ReplaceAll(expanded, tokenRepoSlug, repoSlug)
	}
	return out
}
