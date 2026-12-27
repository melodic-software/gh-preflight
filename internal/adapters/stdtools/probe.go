package stdtools

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	commandBatchSize         = 200
	disabledByAutomationNote = "not-applicable: disabled by repository automation config"
)

func runChecksPolicy(repoCtx domain.RepoContext) *domain.AutomationRunChecksPolicy {
	if repoCtx.Checks == nil {
		return nil
	}
	return repoCtx.Checks.RunChecks
}

func isRunCheckDisabled(toggle *bool) bool {
	return toggle != nil && !*toggle
}

// FilterExcludedGlobs removes repo-relative file paths matching any exclusion glob pattern.
func FilterExcludedGlobs(files []string, patterns []string) []string {
	if len(files) == 0 || len(patterns) == 0 {
		return files
	}
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, raw := range patterns {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			continue
		}
		if strings.HasSuffix(pat, "/") {
			pat += "**"
		}
		if re, err := domain.CompileGlob(pat); err == nil {
			compiled = append(compiled, re)
		}
	}
	if len(compiled) == 0 {
		return files
	}
	kept := make([]string, 0, len(files))
	for _, f := range files {
		norm := filepath.ToSlash(f)
		excluded := false
		for _, re := range compiled {
			if re.MatchString(norm) {
				excluded = true
				break
			}
		}
		if !excluded {
			kept = append(kept, f)
		}
	}
	return kept
}

func parseNegatedGlobs(raw string) []string {
	var patterns []string
	for _, token := range strings.Fields(raw) {
		if strings.HasPrefix(token, "!") && len(token) > 1 {
			patterns = append(patterns, strings.TrimPrefix(token, "!"))
		}
	}
	return patterns
}

func filterExcludedRegex(files []string, rawPattern string) []string {
	pattern := strings.TrimSpace(rawPattern)
	if len(files) == 0 || pattern == "" {
		return files
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return files
	}
	kept := make([]string, 0, len(files))
	for _, f := range files {
		if !re.MatchString(filepath.ToSlash(f)) {
			kept = append(kept, f)
		}
	}
	return kept
}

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
