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
	"github.com/melodic-software/gh-preflight/internal/workdir"
)

const envTrustRepoProviders = "GH_PREFLIGHT_TRUST_REPO_PROVIDERS"

// CommandDeps bundles the ports required by the `pr create` vertical slice.
type CommandDeps struct {
	Describer       domain.ContractDescriber
	RemoteDescriber domain.RemoteContractDescriber
	RemoteReader    domain.RemoteFileReader
	SlugResolver    domain.RepoSlugResolver
	Detector        domain.ChangeDetector
	BuildProvider   check.ProviderBuilder
	Gateway         domain.PullRequestGateway
	Renderer        domain.DiagnosticRenderer
	Stdin           io.Reader
	Stdout          io.Writer
	Stderr          io.Writer
	WorkDir         string
}

type targetResolution struct {
	cfg           domain.PreflightConfig
	runLocalCheck bool
	localDir      string
	targetLabel   string
	mismatchNote  string
}

// RunCLI validates fast change-scoped checks and the PR contract before invoking `gh pr create`.
func RunCLI(ctx context.Context, args []string, deps CommandDeps) int {
	parsed, err := ParseCreateFlags(args)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", err)
		return domain.ExitConfigError
	}

	if parsed.Help {
		code, err := deps.Gateway.Create(ctx, domain.PullRequestCreateRequest{
			WorkDir: deps.WorkDir,
			Args:    parsed.ForwardArgs,
			Stdin:   deps.Stdin,
			Stdout:  deps.Stdout,
			Stderr:  deps.Stderr,
		})
		if err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", err)
			return domain.ExitConfigError
		}
		return code
	}

	if parsed.Scaffold && (parsed.BodySet || parsed.BodyFileSet) {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight pr create: pass at most one of --scaffold, --body, or --body-file\n")
		return domain.ExitConfigError
	}
	if parsed.BodySet && parsed.BodyFileSet {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight pr create: pass at most one of --body or --body-file\n")
		return domain.ExitConfigError
	}

	target, err := resolveTarget(ctx, parsed, deps)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", err)
		return domain.ExitConfigError
	}
	if target.mismatchNote != "" {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: note: %s\n", target.mismatchNote)
	}

	cfg := target.cfg

	if parsed.Scaffold {
		scaffold := prcontract.ScaffoldBody(cfg.Contract.Body)
		if parsed.DryRun || (!parsed.Editor && !parsed.Web) {
			_, _ = io.WriteString(deps.Stdout, scaffold)
			return domain.ExitOK
		}
		tmpPath, writeErr := writeTempBodyFile([]byte(scaffold))
		if writeErr != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: buffer scaffold body: %v\n", writeErr)
			return domain.ExitConfigError
		}
		defer func() { _ = os.Remove(tmpPath) }()
		parsed.ForwardArgs = append(parsed.ForwardArgs, "--body-file", tmpPath)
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
			resolvedBodyPath := workdir.ResolvePath(deps.WorkDir, parsed.BodyFile)
			if !filepath.IsAbs(parsed.BodyFile) {
				if abs, absErr := filepath.Abs(resolvedBodyPath); absErr == nil {
					resolvedBodyPath = abs
				}
				parsed.RewriteBodyFile(resolvedBodyPath)
			}
			raw, readErr := os.ReadFile(resolvedBodyPath)
			if readErr != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: read --body-file %q: %v\n", parsed.BodyFile, readErr)
				return domain.ExitConfigError
			}
			bodyContent = string(raw)
		}
	}

	trustRepo := parsed.TrustRepoProviders || isEnvTruthy(os.Getenv(envTrustRepoProviders))

	var allDiagnostics []domain.Diagnostic

	// 1. Run fast change-scoped repository checks only when the local git checkout matches the target repository.
	if target.runLocalCheck && isGitDirectory(cfg.RepoRoot) {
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
			WorkDir:       target.localDir,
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
		reportRoot := cfg.RepoRoot
		if reportRoot == "" {
			reportRoot = target.targetLabel
		}
		report := domain.PullRequestCheckReport{
			SchemaVersion: domain.SchemaVersionOutput,
			OK:            false,
			RepoRoot:      reportRoot,
			Diagnostics:   allDiagnostics,
		}
		_ = deps.Renderer.RenderPRCheck(deps.Stderr, report, false)
		return domain.ExitFindings
	}

	gatewayWorkDir := target.localDir
	if gatewayWorkDir == "" {
		gatewayWorkDir = deps.WorkDir
	}
	code, err := deps.Gateway.Create(ctx, domain.PullRequestCreateRequest{
		WorkDir: gatewayWorkDir,
		Args:    parsed.ForwardArgs,
		Stdin:   deps.Stdin,
		Stdout:  deps.Stdout,
		Stderr:  deps.Stderr,
	})
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", err)
		return domain.ExitConfigError
	}
	return code
}

func resolveTarget(ctx context.Context, parsed ParsedCreateFlags, deps CommandDeps) (targetResolution, error) {
	explicitLocalDir := parsed.RepoDirSet || parsed.ChDirSet
	localDir, err := workdir.ResolveFlag(deps.WorkDir, parsed.ChDir, parsed.RepoDir, "--repo-dir")
	if err != nil {
		return targetResolution{}, err
	}

	repoOverride := strings.TrimSpace(parsed.RepoOverride)
	if repoOverride == "" {
		cfg, err := deps.Describer.Load(localDir)
		if err != nil {
			return targetResolution{}, err
		}
		return targetResolution{
			cfg:           cfg,
			runLocalCheck: true,
			localDir:      localDir,
			targetLabel:   cfg.RepoRoot,
		}, nil
	}

	if _, _, valid := domain.NormalizeRepoSlug(repoOverride); !valid {
		return targetResolution{}, fmt.Errorf("invalid -R/--repo value %q (expected [HOST/]OWNER/REPO)", repoOverride)
	}

	// Check whether the local checkout corresponds to the requested -R target.
	localSlug := ""
	if deps.SlugResolver != nil && localDir != "" {
		if resolved, slugErr := deps.SlugResolver.ResolveSlug(ctx, localDir); slugErr == nil {
			localSlug = resolved
		}
	}

	if localSlug != "" && domain.RepoSlugsMatch(localSlug, repoOverride) {
		cfg, err := deps.Describer.Load(localDir)
		if err != nil {
			return targetResolution{}, err
		}
		return targetResolution{
			cfg:           cfg,
			runLocalCheck: true,
			localDir:      localDir,
			targetLabel:   repoOverride,
		}, nil
	}

	if explicitLocalDir {
		flagLabel := "--repo-dir"
		rawDir := parsed.RepoDir
		if parsed.ChDirSet {
			flagLabel = "-C"
			rawDir = parsed.ChDir
		}
		if localSlug != "" {
			return targetResolution{}, fmt.Errorf("%s %q resolves to %q, which does not match -R/--repo %q", flagLabel, rawDir, localSlug, repoOverride)
		}
		return targetResolution{}, fmt.Errorf("%s %q is not a git repository matching -R/--repo %q", flagLabel, rawDir, repoOverride)
	}

	// Target repo differs from cwd (or cwd has no matching git remote): never apply cwd's
	// unrelated PR contract or run git diff checks against cwd.
	var cfg domain.PreflightConfig
	if deps.RemoteDescriber != nil && deps.RemoteReader != nil {
		loaded, err := deps.RemoteDescriber.LoadRemote(ctx, repoOverride, parsed.Base, deps.RemoteReader)
		if err != nil {
			return targetResolution{}, fmt.Errorf("load remote contract for %s: %w", repoOverride, err)
		}
		cfg = loaded
	} else {
		cfg = domain.PreflightConfig{
			Contract: domain.DefaultPullRequestContract(),
		}
	}

	note := fmt.Sprintf("target -R %s does not match current checkout; skipped local git diff checks and validated against target contract", repoOverride)
	if localSlug != "" {
		note = fmt.Sprintf("target -R %s differs from local checkout %s; skipped local git diff checks and validated against target contract", repoOverride, localSlug)
	}

	return targetResolution{
		cfg:           cfg,
		runLocalCheck: false,
		localDir:      deps.WorkDir,
		targetLabel:   repoOverride,
		mismatchNote:  note,
	}, nil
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
