package prcreate

import (
	"cmp"
	"context"
	"errors"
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
	remoteConfig  domain.PreflightConfig
	runLocalCheck bool
	localDir      string
	targetLabel   string
	mismatchNote  string
	repository    string
}

func (t targetResolution) gatewayWorkDir(fallback string) string {
	return cmp.Or(t.localDir, fallback)
}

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
		cfg, loadErr := loadTargetConfig(target, deps)
		if loadErr != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight pr create: %v\n", loadErr)
			return domain.ExitConfigError
		}
		scaffold := domain.ScaffoldPRBody(cfg.Contract.Body)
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

func loadTargetConfig(target targetResolution, deps CommandDeps) (domain.PreflightConfig, error) {
	if target.runLocalCheck {
		return deps.Describer.Load(target.localDir)
	}
	return target.remoteConfig, nil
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
	validate := func() bool {
		result = validateTarget(ctx, parsed, target, deps)
		return result.exitCode() == domain.ExitOK
	}
	if target.runLocalCheck {
		currentrules.Check(ctx, target.localDir, currentrules.Deps{Checkout: deps.Rules, Notes: deps.Stderr}, validate)
	} else {
		validate()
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

	return invokeCreate(ctx, deps, parsed.ForwardArgs, target.gatewayWorkDir(deps.WorkDir))
}

func validateTarget(ctx context.Context, parsed ParsedCreateFlags, target targetResolution, deps CommandDeps) validation {
	cfg, err := loadTargetConfig(target, deps)
	if err != nil {
		return validation{err: err}
	}
	result := validateContract(parsed, cfg, target.repository, attachedPaths(parsed.Attached, target.gatewayWorkDir(deps.WorkDir)))
	result.reportRoot = cfg.RepoRoot
	if result.err != nil || !target.runLocalCheck || !isGitDirectory(cfg.RepoRoot) {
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
	if base := strings.TrimSpace(parsed.Base); base != "" && errors.Is(err, domain.ErrNoBase) {
		err = fmt.Errorf("%w\nIf only another remote has it, fetch it as a local branch:\n  git fetch <remote> %[2]s:%[2]s", err, base)
	}
	if err != nil {
		return validation{err: fmt.Errorf("preflight check failed: %w", err)}
	}
	result.diagnostics = append(result.diagnostics, summary.Diagnostics...)
	domain.SortDiagnostics(result.diagnostics)
	result.results = summary.Results
	return result
}

func attachedPaths(values []string, workDir string) []string {
	paths := make([]string, 0, 2*len(values))
	for _, value := range values {
		paths = append(paths, workdir.ResolvePath(workDir, value))
		if altText := strings.LastIndex(value, "#"); altText > 0 {
			paths = append(paths, workdir.ResolvePath(workDir, value[:altText]))
		}
	}
	return paths
}

func validateContract(parsed ParsedCreateFlags, cfg domain.PreflightConfig, repository string, attached []string) validation {
	contract := cfg.Contract
	var allDiagnostics []domain.Diagnostic
	if parsed.Draft && contract.Lifecycle.Draft == domain.DraftPolicyRefuse {
		allDiagnostics = append(allDiagnostics, domain.Diagnostic{
			CheckID:     domain.PRContractCheckID,
			Rule:        domain.RuleDraftRefused,
			Severity:    domain.SeverityError,
			Message:     "This repository refuses draft pull requests (draft=refuse).",
			Remediation: fmt.Sprintf("Remove `--draft` and apply the `%s` label if a hold is required.", contract.Lifecycle.HoldLabel),
		})
	}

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
		evidenceDiags, evidenceErr := domain.ValidateEvidence(domain.EvidenceInput{
			CheckID:    domain.PRContractCheckID,
			Guidance:   cfg.Evidence.PullRequestGuidance,
			Body:       parsed.Body,
			Repository: repository,
			Attached:   attached,
		}, cfg.Evidence)
		if evidenceErr != nil {
			return validation{err: evidenceErr}
		}
		allDiagnostics = append(allDiagnostics, evidenceDiags...)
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

	localSlug := ""
	if deps.SlugResolver != nil && localDir != "" {
		if resolved, slugErr := deps.SlugResolver.ResolveSlug(ctx, localDir); slugErr == nil {
			localSlug = resolved
		}
	}

	repoOverride := strings.TrimSpace(parsed.RepoOverride)
	if repoOverride == "" {
		return targetResolution{runLocalCheck: true, localDir: localDir, targetLabel: localDir, repository: localSlug}, nil
	}

	if _, _, valid := domain.NormalizeRepoSlug(repoOverride); !valid {
		return targetResolution{}, fmt.Errorf("invalid -R/--repo value %q (expected [HOST/]OWNER/REPO)", repoOverride)
	}

	if localSlug != "" && domain.RepoSlugsMatch(localSlug, repoOverride) {
		return targetResolution{runLocalCheck: true, localDir: localDir, targetLabel: repoOverride, repository: repoOverride}, nil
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
		remoteConfig:  cfg,
		runLocalCheck: false,
		localDir:      deps.WorkDir,
		targetLabel:   repoOverride,
		mismatchNote:  note,
		repository:    repoOverride,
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
