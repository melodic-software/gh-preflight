package stdtools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const commandBatchSize = 200

type commandOutput struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

type commandRequest struct {
	WorkDir string
	Env     []string
	Stdin   []byte
	Bin     string
	Args    []string
}

func runCommand(ctx context.Context, workDir string, env []string, bin string, args ...string) (commandOutput, error) {
	return runCommandReq(ctx, commandRequest{
		WorkDir: workDir,
		Env:     env,
		Bin:     bin,
		Args:    args,
	})
}

func runCommandReq(ctx context.Context, req commandRequest) (commandOutput, error) {
	cmd := exec.CommandContext(ctx, req.Bin, req.Args...)
	if req.WorkDir != "" {
		cmd.Dir = req.WorkDir
	}
	if len(req.Env) > 0 {
		cmd.Env = req.Env
	}
	if len(req.Stdin) > 0 {
		cmd.Stdin = bytes.NewReader(req.Stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	out := commandOutput{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}
	if err == nil {
		return out, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		out.ExitCode = exitErr.ExitCode()
		return out, nil
	}
	return out, err
}

func lookupBinary(candidates ...string) (string, bool) {
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if resolved, err := exec.LookPath(candidate); err == nil {
			return resolved, true
		}
	}
	return "", false
}

func filterExistingFiles(repoRoot string, files []string) []string {
	existing := make([]string, 0, len(files))
	for _, f := range files {
		info, err := os.Lstat(filepath.Join(repoRoot, filepath.FromSlash(f)))
		if err == nil && info.Mode().IsRegular() {
			existing = append(existing, f)
		}
	}
	return existing
}

type presentFiles struct{}

func (presentFiles) WithoutExcluded(matchedFiles []string, repoCtx domain.RepoContext) []string {
	return filterExistingFiles(repoCtx.RepoRoot, matchedFiles)
}

func firstLine(sources ...string) string {
	for _, src := range sources {
		trimmed := strings.TrimSpace(src)
		if trimmed == "" {
			continue
		}
		if idx := strings.IndexAny(trimmed, "\r\n"); idx != -1 {
			return trimmed[:idx]
		}
		return trimmed
	}
	return "no output"
}

func capabilityUnavailable(tool string, remediation string) domain.CapabilityProbe {
	return domain.CapabilityProbe{
		Available:   false,
		Reason:      domain.CapabilityReasonUnavailable + ": " + tool + " not found on PATH",
		Remediation: remediation,
	}
}

type batchToolSpec struct {
	CheckID         string
	ToolLabel       string
	FailureRule     string
	ExecRemediation string
	FailRemediation string
	SkipOnExitZero  bool
	Stdin           []byte
	BuildArgs       func(batch []string) []string
	ParseOutput     func(out commandOutput) ([]domain.Diagnostic, bool)
}

func runBatchedTool(
	ctx context.Context,
	repoCtx domain.RepoContext,
	bin string,
	files []string,
	spec batchToolSpec,
) ([]domain.Diagnostic, error) {
	var diags []domain.Diagnostic
	for start := 0; start < len(files); start += commandBatchSize {
		end := min(start+commandBatchSize, len(files))
		out, err := runCommandReq(ctx, commandRequest{
			WorkDir: repoCtx.RepoRoot,
			Env:     repoCtx.Env,
			Bin:     bin,
			Args:    spec.BuildArgs(files[start:end]),
			Stdin:   spec.Stdin,
		})
		if err != nil {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      domain.CapabilityReasonUnavailable + ": " + spec.ToolLabel + " could not be executed",
				Remediation: spec.ExecRemediation,
			}
		}
		if spec.SkipOnExitZero && out.ExitCode == 0 {
			continue
		}
		parsed, okParsed := spec.ParseOutput(out)
		if okParsed {
			if out.ExitCode != 0 && len(parsed) == 0 {
				diags = append(diags, batchFailureDiagnostic(spec, out))
				return diags, nil
			}
			diags = append(diags, parsed...)
			continue
		}
		if out.ExitCode != 0 {
			diags = append(diags, batchFailureDiagnostic(spec, out))
			return diags, nil
		}
	}
	return diags, nil
}

func batchFailureDiagnostic(spec batchToolSpec, out commandOutput) domain.Diagnostic {
	return domain.Diagnostic{
		CheckID:     spec.CheckID,
		Rule:        spec.FailureRule,
		Severity:    domain.SeverityError,
		Message:     fmt.Sprintf("%s failed (exit %d): %s", spec.ToolLabel, out.ExitCode, firstLine(out.Stderr, out.Stdout)),
		Remediation: spec.FailRemediation,
	}
}
