package prcreate

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/app/checkrunner"
	"github.com/melodic-software/gh-preflight/internal/app/currentrules"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/workdir"
)

// CommandDeps bundles the ports required by the `pr create` vertical slice.
type CommandDeps struct {
	Describer          domain.ContractDescriber
	Rules              domain.RulesCheckout
	RemoteDescriber    domain.RemoteContractDescriber
	RemoteReader       domain.RemoteFileReader
	SlugResolver       domain.RepoSlugResolver
	Detector           domain.ChangeDetector
	BuildProvider      domain.ProviderBuilder
	Gateway            domain.PullRequestGateway
	Renderer           domain.DiagnosticRenderer
	Stdin              io.Reader
	Stdout             io.Writer
	Stderr             io.Writer
	WorkDir            string
	TrustRepoProviders bool
	EnvLookup          func(string) string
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
		return invokeCreate(ctx, deps, parsed.ForwardArgs, deps.WorkDir)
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

	return prepareBody(ctx, parsed, target, deps)
}

func prepareBody(ctx context.Context, parsed ParsedCreateFlags, target targetResolution, deps CommandDeps) int {
	if parsed.Scaffold {
		scaffold := domain.ScaffoldPRBody(target.cfg.Contract.Body)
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

	if parsed.BodyFileSet {
		body, tmpPath, err := readBodyFile(&parsed, deps)
		if err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", err)
			return domain.ExitConfigError
		}

		if tmpPath != "" {
			defer func() { _ = os.Remove(tmpPath) }()
		}
		parsed.Body = body
	}

	return validateAndCreate(ctx, parsed, target, deps)
}

func readBodyFile(parsed *ParsedCreateFlags, deps CommandDeps) (string, string, error) {
	if parsed.BodyFile == "-" {
		raw, err := io.ReadAll(deps.Stdin)
		if err != nil {
			return "", "", fmt.Errorf("read stdin body: %w", err)
		}
		tmpPath, err := writeTempBodyFile(raw)
		if err != nil {
			return "", "", fmt.Errorf("buffer stdin body: %w", err)
		}
		parsed.RewriteBodyFile(tmpPath)
		return string(raw), tmpPath, nil
	}
	resolvedBodyPath := workdir.ResolvePath(deps.WorkDir, parsed.BodyFile)
	if !filepath.IsAbs(parsed.BodyFile) {
		if abs, absErr := filepath.Abs(resolvedBodyPath); absErr == nil {
			resolvedBodyPath = abs
		}
		parsed.RewriteBodyFile(resolvedBodyPath)
	}
	raw, err := os.ReadFile(resolvedBodyPath)
	if err != nil {
		return "", "", fmt.Errorf("read --body-file %q: %w", parsed.BodyFile, err)
	}
	return string(raw), "", nil
}

type validation struct {
	reportRoot  string
	diagnostics []domain.Diagnostic
	results     []domain.CheckResult
	err         error
}

func (v validation) exitCode() int {
	if v.err != nil {
		return domain.ExitConfigError
	}
	return domain.CheckExitCode(v.diagnostics, v.results)
}

func validateAndCreate(ctx context.Context, parsed ParsedCreateFlags, target targetResolution, deps CommandDeps) int {
	var result validation
	if target.runLocalCheck {
		load := func() (domain.PreflightConfig, error) { return target.cfg, nil }
		currentrules.Check(ctx, target.localDir, currentrules.Deps{Checkout: deps.Rules, Notes: deps.Stderr}, func() bool {
			result = validateLocal(ctx, parsed, load, deps)
			load = func() (domain.PreflightConfig, error) { return deps.Describer.Load(target.localDir) }
			return result.exitCode() == domain.ExitOK
		})
	} else {
		result = validateContract(parsed, target.cfg.Contract)
		result.reportRoot = target.cfg.RepoRoot
	}
	if result.err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", result.err)
		return domain.ExitConfigError
	}

	if code := result.exitCode(); code != domain.ExitOK {
		reportRoot := result.reportRoot
		if reportRoot == "" {
			reportRoot = target.targetLabel
		}
		report := domain.PullRequestCheckReport{
			SchemaVersion: domain.SchemaVersionOutput,
			OK:            false,
			RepoRoot:      reportRoot,
			Diagnostics:   result.diagnostics,
			Unverified:    domain.UnverifiedResults(result.results),
		}
		_ = deps.Renderer.RenderPRCheck(deps.Stderr, report, false)
		return code
	}

	gatewayWorkDir := target.localDir
	if gatewayWorkDir == "" {
		gatewayWorkDir = deps.WorkDir
	}
	return invokeCreate(ctx, deps, parsed.ForwardArgs, gatewayWorkDir)
}

func validateLocal(ctx context.Context, parsed ParsedCreateFlags, load func() (domain.PreflightConfig, error), deps CommandDeps) validation {
	cfg, err := load()
	if err != nil {
		return validation{err: err}
	}
	result := validateContract(parsed, cfg.Contract)
	result.reportRoot = cfg.RepoRoot
	if result.err != nil || !isGitDirectory(cfg.RepoRoot) {
		return result
	}
	summary, err := checkrunner.Execute(ctx, cfg, checkrunner.Options{
		ChangedOnly:        true,
		BaseRef:            parsed.Base,
		Profile:            domain.ProfileFast,
		TrustRepoProviders: parsed.TrustRepoProviders || deps.TrustRepoProviders,
		EnvLookup:          deps.EnvLookup,
	}, checkrunner.Deps{
		Detector:      deps.Detector,
		BuildProvider: deps.BuildProvider,
	})
	if err != nil {
		return validation{err: fmt.Errorf("preflight check failed: %w", err)}
	}
	result.diagnostics = append(result.diagnostics, summary.Diagnostics...)
	domain.SortDiagnostics(result.diagnostics)
	result.results = summary.Results
	return result
}

func validateContract(parsed ParsedCreateFlags, contract domain.PullRequestContract) validation {
	var allDiagnostics []domain.Diagnostic
	// 1. Enforce repository draft policy if --draft was supplied.
	if parsed.Draft && contract.Lifecycle.Draft == domain.DraftPolicyRefuse {
		allDiagnostics = append(allDiagnostics, domain.Diagnostic{
			CheckID:     domain.PRContractCheckID,
			Rule:        domain.RuleDraftRefused,
			Severity:    domain.SeverityError,
			Message:     "This repository refuses draft pull requests (draft=refuse).",
			Remediation: fmt.Sprintf("Remove `--draft` and apply the `%s` label if a hold is required.", contract.Lifecycle.HoldLabel),
		})
	}

	// 2. Validate PR title and body against the effective PR contract.
	interactiveOrAutoFill := parsed.Fill || parsed.Web || parsed.Editor || parsed.Recover
	if parsed.TitleSet || !interactiveOrAutoFill {
		titleDiags, titleErr := domain.ValidatePRTitle(parsed.Title, contract.Title)
		if titleErr != nil {
			return validation{err: titleErr}
		}
		allDiagnostics = append(allDiagnostics, titleDiags...)
	}
	if parsed.BodySet || parsed.BodyFileSet || !interactiveOrAutoFill {
		bodyDiags, bodyErr := domain.ValidatePRBody(parsed.Body, contract.Body)
		if bodyErr != nil {
			return validation{err: bodyErr}
		}
		allDiagnostics = append(allDiagnostics, bodyDiags...)
	}
	domain.SortDiagnostics(allDiagnostics)
	return validation{diagnostics: allDiagnostics}
}

func invokeCreate(ctx context.Context, deps CommandDeps, args []string, gatewayWorkDir string) int {
	code, err := deps.Gateway.Create(ctx, domain.PullRequestCreateRequest{
		WorkDir: gatewayWorkDir,
		Args:    args,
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

	return resolveRemoteTarget(ctx, parsed.Base, repoOverride, localSlug, deps)
}

func resolveRemoteTarget(ctx context.Context, base, repoOverride, localSlug string, deps CommandDeps) (targetResolution, error) {
	// Target repo differs from cwd (or cwd has no matching git remote): never apply cwd's
	// unrelated PR contract or run git diff checks against cwd.
	var cfg domain.PreflightConfig
	if deps.RemoteDescriber != nil && deps.RemoteReader != nil {
		loaded, err := deps.RemoteDescriber.LoadRemote(ctx, repoOverride, base, deps.RemoteReader)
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
