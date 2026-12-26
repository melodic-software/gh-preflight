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
		if re, err := CompileGlob(pat); err == nil {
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

// MatchGlobs returns files matching at least one of the provided glob patterns.
func MatchGlobs(files []string, patterns []string) []string {
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, pat := range patterns {
		if re, err := CompileGlob(pat); err == nil {
			compiled = append(compiled, re)
		}
	}
	var matched []string
	for _, f := range files {
		norm := filepath.ToSlash(f)
		for _, re := range compiled {
			if re.MatchString(norm) {
				matched = append(matched, norm)
				break
			}
		}
	}
	return matched
}

// CompileGlob compiles a slash-delimited glob with *, **, ?, and {a,b} braces into a regexp.
func CompileGlob(pattern string) (*regexp.Regexp, error) {
	norm := filepath.ToSlash(strings.TrimSpace(pattern))
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(norm); {
		switch norm[i] {
		case '*':
			if i+1 < len(norm) && norm[i+1] == '*' {
				if i+2 < len(norm) && norm[i+2] == '/' {
					b.WriteString("(?:.*/)?")
					i += 3
					continue
				}
				b.WriteString(".*")
				i += 2
				continue
			}
			b.WriteString("[^/]*")
			i++
		case '?':
			b.WriteString("[^/]")
			i++
		case '{':
			closeIdx := strings.IndexByte(norm[i+1:], '}')
			if closeIdx == -1 {
				b.WriteString(`\{`)
				i++
				continue
			}
			inner := norm[i+1 : i+1+closeIdx]
			parts := strings.Split(inner, ",")
			b.WriteString("(?:")
			for pi, part := range parts {
				if pi > 0 {
					b.WriteByte('|')
				}
				b.WriteString(regexp.QuoteMeta(part))
			}
			b.WriteString(")")
			i += closeIdx + 2
		default:
			b.WriteString(regexp.QuoteMeta(string(norm[i])))
			i++
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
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
