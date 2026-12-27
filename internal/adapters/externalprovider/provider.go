package externalprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/workdir"
)

const (
	ruleUntrustedProvider = "untrusted-repo-provider"
	ruleProviderProtocol  = "provider-protocol-error"
	ruleProviderExecution = "provider-execution-error"
	ruleProviderTimeout   = "provider-timeout"

	tokenProviderDir = "${PROVIDER_DIR}"
	tokenRepoRoot    = "${REPO_ROOT}"
	tokenBaseRef     = "${BASE_REF}"

	envBaseRef = "GH_PREFLIGHT_BASE_REF"
)

type wireResponse struct {
	SchemaVersion string              `json:"schemaVersion"`
	Diagnostics   []domain.Diagnostic `json:"diagnostics"`
}

// Provider adapts a declarative preflight.provider.v1 command to domain.CheckProvider.
type Provider struct {
	spec         domain.ExternalProviderSpec
	trusted      bool
	trustMessage string
}

// New constructs a trust-evaluated external provider adapter for a specific RepoContext.
func New(spec domain.ExternalProviderSpec, repoCtx domain.RepoContext) *Provider {
	trusted, reason := evaluateTrust(spec, repoCtx)
	return &Provider{
		spec:         spec,
		trusted:      trusted,
		trustMessage: reason,
	}
}

// Descriptor describes this external provider, including its trust state.
func (p *Provider) Descriptor() domain.ProviderDescriptor {
	commands := p.spec.Commands
	if len(commands) == 0 {
		commands = []string{"describe", "check"}
	}
	surfaces := append([]string(nil), p.spec.Surfaces...)
	summary := p.spec.Summary
	if summary == "" {
		summary = fmt.Sprintf("External %s provider (%s)", domain.SchemaVersionExternalProvider, p.spec.ID)
	}
	return domain.ProviderDescriptor{
		ID:         p.spec.ID,
		Summary:    summary,
		Profiles:   p.spec.EffectiveProfiles(),
		Commands:   append([]string(nil), commands...),
		Surfaces:   surfaces,
		FileGlobs:  append([]string(nil), p.spec.MatchGlobs...),
		External:   true,
		Trusted:    p.trusted,
		Source:     string(p.spec.Source),
		TrustError: p.trustMessage,
	}
}

// MatchFiles filters candidate repo-relative paths against the provider's matchGlobs.
func (p *Provider) MatchFiles(files []string) []string {
	if len(p.spec.MatchGlobs) == 0 {
		out := make([]string, len(files))
		copy(out, files)
		return out
	}
	return domain.MatchGlobs(files, p.spec.MatchGlobs)
}

// Probe verifies command availability for trusted providers; untrusted providers
// remain runnable so Run emits a fail-closed diagnostic without spawning any command.
func (p *Provider) Probe(_ context.Context, repoCtx domain.RepoContext) domain.CapabilityProbe {
	if !p.trusted {
		return domain.CapabilityProbe{Available: true}
	}
	if len(p.spec.Command) == 0 {
		return domain.CapabilityProbe{
			Available:   false,
			Reason:      domain.CapabilityReasonUnavailable + ": external provider command is empty",
			Remediation: fmt.Sprintf("Configure a non-empty `command` array for external provider %q.", p.spec.ID),
		}
	}
	executable := expandTokens(p.spec.Command[0], p.spec.ProviderDir, repoCtx.RepoRoot, repoCtx.BaseRef)
	resolved := resolveExecutable(executable, repoCtx.RepoRoot)
	if _, err := exec.LookPath(resolved); err != nil {
		return domain.CapabilityProbe{
			Available:   false,
			Reason:      fmt.Sprintf("%s: executable %q for provider %q not found", domain.CapabilityReasonUnavailable, executable, p.spec.ID),
			Remediation: fmt.Sprintf("Install %q on PATH or update provider %q configuration.", executable, p.spec.ID),
		}
	}
	return domain.CapabilityProbe{Available: true}
}

// Run executes the external provider if trusted, or fails closed without executing if untrusted.
func (p *Provider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	if !p.trusted {
		return []domain.Diagnostic{
			{
				CheckID:     p.spec.ID,
				Rule:        ruleUntrustedProvider,
				Severity:    domain.SeverityError,
				Message:     p.trustMessage,
				Remediation: fmt.Sprintf("Add %q to `trustedRepos` in your user config (~/.config/gh-preflight/config.json) or pass `--trust-repo-providers` if you trust this repository.", repoCtx.RepoRoot),
			},
		}, nil
	}

	if len(p.spec.Command) == 0 {
		return []domain.Diagnostic{
			{
				CheckID:     p.spec.ID,
				Rule:        ruleProviderExecution,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("External provider %q defines an empty command.", p.spec.ID),
				Remediation: "Specify a valid `command` array in the provider manifest.",
			},
		}, nil
	}

	expandedCmd := expandSlice(p.spec.Command, p.spec.ProviderDir, repoCtx.RepoRoot, repoCtx.BaseRef)
	expandedArgs := expandSlice(p.spec.CheckArgs, p.spec.ProviderDir, repoCtx.RepoRoot, repoCtx.BaseRef)
	bin := resolveExecutable(expandedCmd[0], repoCtx.RepoRoot)
	args := append(append([]string(nil), expandedCmd[1:]...), expandedArgs...)

	timeout := time.Duration(p.spec.EffectiveTimeoutSeconds()) * time.Second
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, bin, args...)
	if repoCtx.RepoRoot != "" {
		cmd.Dir = repoCtx.RepoRoot
	}
	if env := buildSubprocessEnv(repoCtx.Env, repoCtx.BaseRef); len(env) > 0 {
		cmd.Env = env
	}

	var stdinBuf bytes.Buffer
	for _, f := range matchedFiles {
		stdinBuf.WriteString(filepath.ToSlash(f))
		stdinBuf.WriteByte('\n')
	}
	cmd.Stdin = &stdinBuf

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return []domain.Diagnostic{
			{
				CheckID:     p.spec.ID,
				Rule:        ruleProviderTimeout,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("External provider %q timed out after %ds.", p.spec.ID, p.spec.EffectiveTimeoutSeconds()),
				Remediation: "Inspect provider performance or increase `timeoutSeconds` in the provider manifest.",
			},
		}, nil
	}

	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      fmt.Sprintf("%s: unable to execute external provider %q", domain.CapabilityReasonUnavailable, p.spec.ID),
				Remediation: fmt.Sprintf("Verify executable %q exists and is runnable.", bin),
			}
		}
	}

	return parseWireOutput(p.spec.ID, stdout.String(), stderr.String(), exitCode), nil
}

func parseWireOutput(providerID string, stdout string, stderr string, exitCode int) []domain.Diagnostic {
	trimmed := strings.TrimSpace(stdout)

	if exitCode != 0 && exitCode != 1 {
		return []domain.Diagnostic{
			{
				CheckID:     providerID,
				Rule:        ruleProviderExecution,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("External provider %q failed with exit code %d: %s", providerID, exitCode, firstNonEmpty(stderr, stdout)),
				Remediation: "Fix the external provider execution error and re-run preflight.",
			},
		}
	}

	if trimmed == "" {
		if exitCode == 1 {
			return []domain.Diagnostic{
				{
					CheckID:     providerID,
					Rule:        ruleProviderProtocol,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("External provider %q exited 1 without emitting %s JSON diagnostics: %s", providerID, domain.SchemaVersionExternalProvider, firstNonEmpty(stderr, "empty stdout")),
					Remediation: fmt.Sprintf("Emit a valid %s JSON payload on stdout.", domain.SchemaVersionExternalProvider),
				},
			}
		}
		return []domain.Diagnostic{
			{
				CheckID:     providerID,
				Rule:        ruleProviderProtocol,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("External provider %q produced empty stdout instead of %s JSON.", providerID, domain.SchemaVersionExternalProvider),
				Remediation: fmt.Sprintf("Emit `{ \"schemaVersion\": %q, \"diagnostics\": [] }` on stdout.", domain.SchemaVersionExternalProvider),
			},
		}
	}

	var resp wireResponse
	if err := json.Unmarshal([]byte(trimmed), &resp); err != nil {
		return []domain.Diagnostic{
			{
				CheckID:     providerID,
				Rule:        ruleProviderProtocol,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("External provider %q emitted invalid JSON: %v", providerID, err),
				Remediation: fmt.Sprintf("Ensure provider stdout contains only valid %s JSON.", domain.SchemaVersionExternalProvider),
			},
		}
	}

	if resp.SchemaVersion != domain.SchemaVersionExternalProvider {
		return []domain.Diagnostic{
			{
				CheckID:     providerID,
				Rule:        ruleProviderProtocol,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("External provider %q returned unsupported schemaVersion %q (expected %q).", providerID, resp.SchemaVersion, domain.SchemaVersionExternalProvider),
				Remediation: fmt.Sprintf("Update provider to emit schemaVersion %q.", domain.SchemaVersionExternalProvider),
			},
		}
	}

	diags := make([]domain.Diagnostic, 0, len(resp.Diagnostics))
	for _, d := range resp.Diagnostics {
		if strings.TrimSpace(d.CheckID) == "" {
			d.CheckID = providerID
		}
		d.Severity = normalizeSeverity(d.Severity)
		d.File = filepath.ToSlash(d.File)
		diags = append(diags, d)
	}

	if exitCode == 1 && !domain.HasBlockingDiagnostics(diags) {
		diags = append(diags, domain.Diagnostic{
			CheckID:     providerID,
			Rule:        ruleProviderExecution,
			Severity:    domain.SeverityError,
			Message:     fmt.Sprintf("External provider %q exited 1 without an error-severity diagnostic: %s", providerID, firstNonEmpty(stderr, "no details")),
			Remediation: "Report at least one error-severity diagnostic when exiting with status 1.",
		})
	}

	return diags
}

func evaluateTrust(spec domain.ExternalProviderSpec, repoCtx domain.RepoContext) (bool, string) {
	if spec.Source == domain.ExternalSourceUser || spec.Source == domain.ExternalSourceEnv {
		return true, ""
	}
	if workdir.IsRepoTrusted(repoCtx.RepoRoot, repoCtx.TrustRepoProviders, repoCtx.TrustedRepos) {
		return true, ""
	}
	return false, fmt.Sprintf("Refused to execute untrusted repo-local external provider %q from %s (not in trustedRepos and --trust-repo-providers not set).", spec.ID, spec.ManifestPath)
}

func isRelativePathCommand(cmd string) bool {
	if cmd == "" || filepath.IsAbs(cmd) {
		return false
	}
	return strings.HasPrefix(cmd, ".") || strings.ContainsRune(cmd, '/') || strings.ContainsRune(cmd, '\\')
}

func resolveExecutable(executable string, repoRoot string) string {
	if repoRoot != "" && isRelativePathCommand(executable) {
		joined := filepath.Join(repoRoot, filepath.FromSlash(executable))
		if abs, err := filepath.Abs(joined); err == nil {
			return abs
		}
		return joined
	}
	return executable
}

func buildSubprocessEnv(baseEnv []string, baseRef string) []string {
	trimmedRef := strings.TrimSpace(baseRef)
	if trimmedRef == "" {
		if len(baseEnv) == 0 {
			return nil
		}
		out := make([]string, len(baseEnv))
		copy(out, baseEnv)
		return out
	}
	source := baseEnv
	if len(source) == 0 {
		source = os.Environ()
	}
	prefix := envBaseRef + "="
	out := make([]string, 0, len(source)+1)
	for _, kv := range source {
		if strings.HasPrefix(kv, prefix) {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, prefix+trimmedRef)
	return out
}

func expandSlice(items []string, providerDir string, repoRoot string, baseRef string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = expandTokens(item, providerDir, repoRoot, baseRef)
	}
	return out
}

func expandTokens(value string, providerDir string, repoRoot string, baseRef string) string {
	expanded := strings.ReplaceAll(value, tokenProviderDir, providerDir)
	expanded = strings.ReplaceAll(expanded, tokenRepoRoot, repoRoot)
	return strings.ReplaceAll(expanded, tokenBaseRef, baseRef)
}

func normalizeSeverity(raw domain.Severity) domain.Severity {
	switch domain.Severity(strings.ToLower(strings.TrimSpace(string(raw)))) {
	case domain.SeverityError:
		return domain.SeverityError
	case domain.SeverityWarning:
		return domain.SeverityWarning
	case domain.SeverityInfo:
		return domain.SeverityInfo
	default:
		return domain.SeverityError
	}
}

func firstNonEmpty(sources ...string) string {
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
	return "no details"
}
