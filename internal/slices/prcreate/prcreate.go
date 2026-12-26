package prcreate

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/check"
	"github.com/melodic-software/gh-preflight/internal/slices/prcontract"
)

const envTrustRepoProviders = "GH_PREFLIGHT_TRUST_REPO_PROVIDERS"

// CommandDeps bundles the ports required by the `pr create` vertical slice.
type CommandDeps struct {
	Describer     domain.ContractDescriber
	Detector      domain.ChangeDetector
	BuildProvider check.ProviderBuilder
	Gateway       domain.PullRequestGateway
	Renderer      domain.DiagnosticRenderer
	Stdin         io.Reader
	Stdout        io.Writer
	Stderr        io.Writer
	WorkDir       string
}

// RunCLI validates fast change-scoped checks and the PR contract before invoking `gh pr create`.
func RunCLI(ctx context.Context, args []string, deps CommandDeps) int {
	parsed, err := ParseCreateFlags(args)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", err)
		return domain.ExitConfigError
	}

	if parsed.Help {
		code, err := deps.Gateway.Create(ctx, deps.WorkDir, parsed.ForwardArgs, deps.Stdin, deps.Stdout, deps.Stderr)
		if err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", err)
			return domain.ExitConfigError
		}
		return code
	}

	if parsed.BodySet && parsed.BodyFileSet {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight pr create: pass at most one of --body or --body-file\n")
		return domain.ExitConfigError
	}

	bodyContent := parsed.Body
	bodyProvided := parsed.BodySet
	if parsed.BodyFileSet {
		bodyProvided = true
		if parsed.BodyFile == "-" {
			raw, readErr := io.ReadAll(deps.Stdin)
			if readErr != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: read stdin body: %v\n", readErr)
				return domain.ExitConfigError
			}
			bodyContent = string(raw)

			tmpPath, writeErr := writeTempBodyFile(raw)
			if writeErr != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: buffer stdin body: %v\n", writeErr)
				return domain.ExitConfigError
			}
			defer func() { _ = os.Remove(tmpPath) }()
			parsed.RewriteBodyFile(tmpPath)
		} else {
			raw, readErr := os.ReadFile(parsed.BodyFile)
			if readErr != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: read --body-file %q: %v\n", parsed.BodyFile, readErr)
				return domain.ExitConfigError
			}
			bodyContent = string(raw)
		}
	}

	cfg, err := deps.Describer.Load(deps.WorkDir)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", err)
		return domain.ExitConfigError
	}

	trustRepo := parsed.TrustRepoProviders || isEnvTruthy(os.Getenv(envTrustRepoProviders))

	var allDiagnostics []domain.Diagnostic

	// 1. Run fast change-scoped repository checks when inside a git repository.
	if isGitDirectory(cfg.RepoRoot) {
		summary, checkErr := check.Execute(ctx, check.Options{
			RepoDir:            cfg.RepoRoot,
			ChangedOnly:        true,
			BaseRef:            parsed.Base,
			Profile:            domain.ProfileFast,
			TrustRepoProviders: trustRepo,
		}, check.CommandDeps{
			Describer:     deps.Describer,
			Detector:      deps.Detector,
			BuildProvider: deps.BuildProvider,
			Renderer:      deps.Renderer,
			Stdout:        deps.Stdout,
			Stderr:        deps.Stderr,
			WorkDir:       deps.WorkDir,
		})
		if checkErr != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: preflight check failed: %v\n", checkErr)
			return domain.ExitConfigError
		}
		allDiagnostics = append(allDiagnostics, summary.Diagnostics...)
	}

	// 2. Enforce repository draft policy if --draft was supplied.
	if parsed.Draft && cfg.Contract.Lifecycle.Draft == domain.DraftPolicyRefuse {
		allDiagnostics = append(allDiagnostics, domain.Diagnostic{
			CheckID:     prcontract.CheckID,
			Rule:        prcontract.RuleDraftRefused,
			Severity:    domain.SeverityError,
			Message:     "This repository refuses draft pull requests (draft=refuse).",
			Remediation: fmt.Sprintf("Remove `--draft` and apply the `%s` label if a hold is required.", cfg.Contract.Lifecycle.HoldLabel),
		})
	}

	// 3. Validate PR title and body against the effective PR contract.
	interactiveOrAutoFill := parsed.Fill || parsed.Web || parsed.Editor || parsed.Recover
	if parsed.TitleSet || bodyProvided || !interactiveOrAutoFill {
		if parsed.TitleSet || !interactiveOrAutoFill {
			titleDiags, titleErr := prcontract.ValidateTitle(parsed.Title, cfg.Contract.Title)
			if titleErr != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", titleErr)
				return domain.ExitConfigError
			}
			allDiagnostics = append(allDiagnostics, titleDiags...)
		}
		if bodyProvided || !interactiveOrAutoFill {
			bodyDiags, bodyErr := prcontract.ValidateBody(bodyContent, cfg.Contract.Body)
			if bodyErr != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", bodyErr)
				return domain.ExitConfigError
			}
			allDiagnostics = append(allDiagnostics, bodyDiags...)
		}
	}

	domain.SortDiagnostics(allDiagnostics)

	if domain.HasBlockingDiagnostics(allDiagnostics) {
		report := domain.PullRequestCheckReport{
			SchemaVersion: domain.SchemaVersionOutput,
			OK:            false,
			RepoRoot:      cfg.RepoRoot,
			Diagnostics:   allDiagnostics,
		}
		_ = deps.Renderer.RenderPRCheck(deps.Stderr, report, false)
		return domain.ExitFindings
	}

	code, err := deps.Gateway.Create(ctx, deps.WorkDir, parsed.ForwardArgs, deps.Stdin, deps.Stdout, deps.Stderr)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", err)
		return domain.ExitConfigError
	}
	return code
}

func writeTempBodyFile(content []byte) (string, error) {
	f, err := os.CreateTemp("", "gh-preflight-body-*.md")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

func isGitDirectory(repoRoot string) bool {
	if repoRoot == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(repoRoot, ".git"))
	return err == nil
}

func isEnvTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}
