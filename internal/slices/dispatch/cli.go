package dispatch

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/workdir"
)

const defaultDispatchBindingKey = "default"

const usageText = `Usage: gh preflight dispatch [-C <dir>] [-R owner/repo] [--workflow <file>] [--capability <cap>] [--mode readonly|draft-pr|pr] [--hold] [--instructions <text> | --instructions-file <path>] [--issue-artifact <ref>] [--context-repo <owner/repo> ...] [--prefetch-url <url> ...] [--exclude-paths <globs>] [--base-branch <branch>] [--watch] [--watch-timeout <duration>] [--watch-interval <duration>] [--dry-run] [--json]

Validate repository capability policies (automation.json) and target workflow_dispatch input schemas
before triggering a workflow run.

Flags:
  -R, --repo <owner/repo>        Target repository (reads automation.json and workflow remotely when not local)
  -C, --repo-dir <dir>           Local repository checkout directory (default: current directory)
      --workflow <file>          Target workflow filename (overrides dispatchBindings)
      --capability <cap>         Capability or dispatchBindings alias to run
      --stage <name>             Optional automation.json stage name to verify is enabled
      --mode <mode>              Execution mode: readonly, draft-pr, or pr (default: readonly)
      --hold                     Request hold label (needs workflow support, and 'label' in allowedEffects when that is listed)
      --instructions <text>      Task instructions text
      --instructions-file <path> Read task instructions from file ('-' for stdin)
      --issue-artifact <ref>     GitHub Issue Artifact reference
      --context-repo <slug>      Read-only context repository (repeatable)
      --prefetch-url <url>       Prefetch documentation URL (repeatable)
      --exclude-paths <globs>    Path globs to exclude
      --base-branch <branch>     Target base branch input
      --ref <branch>             Git ref containing the workflow file (passed to gh workflow run -r)
      --input <key=value>        Additional explicit workflow_dispatch input (repeatable)
      --watch                     Watch the dispatched run until completion via 'gh run watch --exit-status'
      --watch-timeout <duration>  Maximum duration to wait when --watch is enabled (default: 15m)
      --watch-interval <duration> Polling interval forwarded via 'gh run watch -i' (default: 90s, or watchInterval in config.json)
      --dry-run                   Validate and print dispatch payload without triggering workflow
      --json                     Emit machine-readable JSON output
  -h, --help                     Show this help message
`

// Renderer formats dispatch slice outputs.
type Renderer interface {
	RenderDispatch(w io.Writer, report domain.DispatchReport, asJSON bool) error
}

// CommandDeps bundles the ports required by the `dispatch` vertical slice.
type CommandDeps struct {
	Describer       domain.ContractDescriber
	RemoteDescriber domain.RemoteContractDescriber
	SlugResolver    domain.RepoSlugResolver
	Dispatcher      domain.CapabilityDispatcher
	Renderer        Renderer
	Stdin           io.Reader
	Stdout          io.Writer
	Stderr          io.Writer
	WorkDir         string
	Now             func() time.Time
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// RunCLI executes the `gh preflight dispatch` vertical slice.
func RunCLI(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("dispatch", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		repoOverride     string
		repoDir          string
		chDir            string
		workflowFlag     string
		capabilityFlag   string
		stageFlag        string
		modeFlag         string
		holdFlag         bool
		instructions     string
		instructionsFile string
		issueArtifact    string
		excludePaths     string
		baseBranch       string
		refFlag          string
		watchFlag        bool
		watchTimeoutRaw  string
		watchIntervalRaw string
		dryRun           bool
		asJSON           bool
		showHelp         bool
		contextRepos     stringSliceFlag
		prefetchURLs     stringSliceFlag
		extraInputs      stringSliceFlag
	)

	fs.StringVar(&repoOverride, "R", "", "")
	fs.StringVar(&repoOverride, "repo", "", "")
	fs.StringVar(&repoDir, "repo-dir", "", "")
	fs.StringVar(&chDir, "C", "", "")
	fs.StringVar(&workflowFlag, "workflow", "", "")
	fs.StringVar(&capabilityFlag, "capability", "", "")
	fs.StringVar(&stageFlag, "stage", "", "")
	fs.StringVar(&modeFlag, "mode", ModeReadonly, "")
	fs.BoolVar(&holdFlag, "hold", false, "")
	fs.StringVar(&instructions, "instructions", "", "")
	fs.StringVar(&instructionsFile, "instructions-file", "", "")
	fs.StringVar(&issueArtifact, "issue-artifact", "", "")
	fs.Var(&contextRepos, "context-repo", "")
	fs.Var(&prefetchURLs, "prefetch-url", "")
	fs.StringVar(&excludePaths, "exclude-paths", "", "")
	fs.StringVar(&baseBranch, "base-branch", "", "")
	fs.StringVar(&refFlag, "ref", "", "")
	fs.Var(&extraInputs, "input", "")
	fs.BoolVar(&watchFlag, "watch", false, "")
	fs.StringVar(&watchTimeoutRaw, "watch-timeout", defaultWatchTimeout.String(), "")
	fs.StringVar(&watchIntervalRaw, "watch-interval", "", "")
	fs.BoolVar(&dryRun, "dry-run", false, "")
	fs.BoolVar(&asJSON, "json", false, "")
	fs.BoolVar(&showHelp, "help", false, "")
	fs.BoolVar(&showHelp, "h", false, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(deps.Stdout, usageText)
			return domain.ExitOK
		}
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}
	if showHelp {
		_, _ = io.WriteString(deps.Stdout, usageText)
		return domain.ExitOK
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return domain.ExitConfigError
	}

	modeFlag = strings.TrimSpace(modeFlag)
	switch modeFlag {
	case ModeReadonly, ModeDraftPR, ModePR:
	default:
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: invalid --mode %q (expected readonly, draft-pr, or pr)\n", modeFlag)
		return domain.ExitConfigError
	}

	watchTimeout, err := parseWatchTimeout(watchTimeoutRaw)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}
	watchIntervalSet := hasFlag(args, "--watch-interval")
	watchInterval := defaultWatchInterval
	if watchIntervalSet {
		watchInterval, err = parseWatchInterval(watchIntervalRaw, "--watch-interval")
		if err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
			return domain.ExitConfigError
		}
	}

	instructionsSet := hasFlag(args, "--instructions")
	instructionsFileSet := hasFlag(args, "--instructions-file")
	localDir, err := workdir.ResolveFlag(deps.WorkDir, chDir, repoDir, "--repo-dir")
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}

	if instructionsSet && instructionsFileSet {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight dispatch: pass at most one of --instructions or --instructions-file\n")
		return domain.ExitConfigError
	}
	if instructionsFileSet {
		if instructionsFile == "-" {
			raw, readErr := io.ReadAll(deps.Stdin)
			if readErr != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: read stdin instructions: %v\n", readErr)
				return domain.ExitConfigError
			}
			instructions = strings.TrimSpace(string(raw))
		} else {
			resolvedInstructionsFile := workdir.ResolvePath(localDir, instructionsFile)
			raw, readErr := os.ReadFile(resolvedInstructionsFile)
			if readErr != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: read --instructions-file %q: %v\n", instructionsFile, readErr)
				return domain.ExitConfigError
			}
			instructions = strings.TrimSpace(string(raw))
		}
	}

	// Normalize and validate prompt instructions, context repos, and prefetch URLs early (fail-fast).
	if instructionsSet || instructionsFileSet {
		if err := validateInstructionsLength(instructions); err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
			return domain.ExitConfigError
		}
	}

	normalizedPrefetchURLs, err := normalizePrefetchURLs(prefetchURLs)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}

	parsedExtraInputs, err := parseExtraInputs(extraInputs)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}

	// Load local config first to obtain user-configured dispatchBindings (and local automation.json if local target).
	localCfg, err := deps.Describer.Load(localDir)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}
	if !watchIntervalSet && strings.TrimSpace(localCfg.WatchInterval) != "" {
		watchInterval, err = parseWatchInterval(localCfg.WatchInterval, "config.json watchInterval")
		if err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
			return domain.ExitConfigError
		}
	}

	// Resolve dispatch binding from user config when capability matches, or fall back
	// to the configured "default" binding when neither --workflow nor --capability is set.
	bindingKey := strings.TrimSpace(capabilityFlag)
	if bindingKey == "" && strings.TrimSpace(workflowFlag) == "" {
		bindingKey = defaultDispatchBindingKey
	}
	binding, hasBinding := lookupBinding(localCfg.DispatchBindings, bindingKey)

	workflowRaw := strings.TrimSpace(workflowFlag)
	if workflowRaw == "" && hasBinding {
		workflowRaw = strings.TrimSpace(binding.Workflow)
	}
	if workflowRaw == "" {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight dispatch: no workflow resolved; pass --workflow <file> or configure \"dispatchBindings\" in ~/.config/gh-preflight/config.json\n")
		return domain.ExitConfigError
	}
	workflowName, workflowRelPath := NormalizeWorkflowPath(workflowRaw)

	// Determine whether we are reading locally or remotely.
	explicitRepoDir := repoDir
	if strings.TrimSpace(chDir) != "" {
		explicitRepoDir = localDir
	}
	targetCfg, targetRepo, isRemote, err := resolveDispatchTarget(ctx, targetLookup{
		repoOverride: repoOverride,
		repoDir:      explicitRepoDir,
		ref:          refFlag,
		localCfg:     localCfg,
	}, deps)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}

	// Read workflow YAML locally or remotely.
	wfBytes, wfFound, err := readWorkflowBytes(ctx, workflowSource{
		targetRepo:      targetRepo,
		repoRoot:        targetCfg.RepoRoot,
		workflowRelPath: workflowRelPath,
		ref:             refFlag,
		isRemote:        isRemote,
	}, deps.Dispatcher)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: read workflow %q: %v\n", workflowRelPath, err)
		return domain.ExitConfigError
	}

	var wfSchema domain.WorkflowSchema
	if wfFound {
		wfSchema, err = ParseWorkflowSchema(wfBytes, workflowRelPath)
		if err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
			return domain.ExitConfigError
		}
	}

	normalizedContextRepos, err := normalizeContextRepos(contextRepos, targetRepo)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}

	// Reject conflicting CLI flags vs raw --input overrides, and forbid manual context_repo_ids spoofing.
	ctxRepoKey := resolveInputKey(binding, wfSchema, "context_repos", "context_repos")
	ctxRepoIDsKey := resolveInputKey(binding, wfSchema, "context_repo_ids", "context_repo_ids")
	prefetchKey := resolveInputKey(binding, wfSchema, "prefetch_urls", "prefetch_urls")
	if rawIDs, hasRawIDs := parsedExtraInputs[ctxRepoIDsKey]; hasRawIDs && strings.TrimSpace(rawIDs) != "" {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %s is derived automatically from --context-repo and cannot be set via --input\n", ctxRepoIDsKey)
		return domain.ExitConfigError
	}
	if len(normalizedContextRepos) > 0 {
		if _, hasRaw := parsedExtraInputs[ctxRepoKey]; hasRaw {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: pass --context-repo OR --input %s=..., not both\n", ctxRepoKey)
			return domain.ExitConfigError
		}
	}
	if len(normalizedPrefetchURLs) > 0 {
		if _, hasRawURLs := parsedExtraInputs[prefetchKey]; hasRawURLs {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: pass --prefetch-url OR --input %s=..., not both\n", prefetchKey)
			return domain.ExitConfigError
		}
	}

	// If caller passed raw --input context_repos=..., still resolve metadata and enforce visibility parity.
	rawContextSupplied := false
	if len(normalizedContextRepos) == 0 {
		if rawCtx, hasRaw := parsedExtraInputs[ctxRepoKey]; hasRaw && strings.TrimSpace(rawCtx) != "" {
			normalizedContextRepos, err = normalizeContextRepos([]string{rawCtx}, targetRepo)
			if err != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
				return domain.ExitConfigError
			}
			rawContextSupplied = true
		}
	}

	// Resolve numeric IDs and enforce fail-closed cross-repo visibility parity whenever context repos are requested.
	contextResolution, err := resolveContextRepoMetadata(ctx, targetRepo, normalizedContextRepos, deps.Dispatcher)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}

	// Build final workflow_dispatch input map from binding defaults + mapped CLI flags + explicit --input.
	requestedInputs := buildInputs(inputBuildArgs{
		binding:            binding,
		schema:             wfSchema,
		capability:         strings.TrimSpace(capabilityFlag),
		capabilitySet:      hasFlag(args, "--capability"),
		mode:               modeFlag,
		modeSet:            hasFlag(args, "--mode"),
		hold:               holdFlag,
		instructions:       instructions,
		instructionsSet:    instructionsSet || instructionsFileSet,
		issueArtifact:      strings.TrimSpace(issueArtifact),
		issueArtifactSet:   hasFlag(args, "--issue-artifact"),
		contextRepos:       contextResolution.Repos,
		contextRepoIDs:     contextResolution.IDs,
		emitContextIDs:     contextResolution.Emit,
		rawContextSupplied: rawContextSupplied,
		prefetchURLs:       normalizedPrefetchURLs,
		excludePaths:       strings.TrimSpace(excludePaths),
		excludePathsSet:    hasFlag(args, "--exclude-paths"),
		baseBranch:         strings.TrimSpace(baseBranch),
		baseBranchSet:      hasFlag(args, "--base-branch"),
		extraInputs:        parsedExtraInputs,
	})

	// Validate and normalize raw --input prefetch_urls if supplied directly.
	if rawPrefetch, ok := parsedExtraInputs[prefetchKey]; ok && strings.TrimSpace(rawPrefetch) != "" {
		normRaw, normErr := normalizePrefetchURLs([]string{rawPrefetch})
		if normErr != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", normErr)
			return domain.ExitConfigError
		}
		requestedInputs[prefetchKey] = strings.Join(normRaw, "\n")
	}

	// Enforce prompt length cap even when supplied via explicit --input task_instructions=... / defaultInputs.
	instrKey := resolveInputKey(binding, wfSchema, "instructions", "task_instructions", "instructions")
	if finalInstr, ok := requestedInputs[instrKey]; ok && finalInstr != "" {
		if err := validateInstructionsLength(finalInstr); err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
			return domain.ExitConfigError
		}
	}

	// Derive effective policy mode, hold, and capability from the FINAL mapped dispatch inputs
	// so dispatchBindings.defaultInputs and --input overrides can never bypass effect/capability checks.
	effectiveMode, effectiveHold, effectiveCapInput := resolveEffectivePolicyInputs(
		binding, wfSchema, requestedInputs, modeFlag, holdFlag,
	)

	policyCap := resolvePolicyCapability(strings.TrimSpace(capabilityFlag), effectiveCapInput, binding, targetCfg.Automation)
	policyStage := resolvePolicyStage(strings.TrimSpace(stageFlag), effectiveCapInput, binding, targetCfg.Automation)

	diags := ValidateDispatch(ValidationInput{
		Automation:       targetCfg.Automation,
		PolicyCapability: policyCap,
		PolicyStage:      policyStage,
		Mode:             effectiveMode,
		Hold:             effectiveHold,
		WorkflowFound:    wfFound,
		WorkflowPath:     workflowRelPath,
		WorkflowSchema:   wfSchema,
		RequestedInputs:  requestedInputs,
	})

	// If an explicit --input override targeted a different capability key that is separately
	// configured or disabled in automation.json, validate that capability too.
	if capKey := resolveInputKey(binding, wfSchema, "capability", "capability"); effectiveCapInput != "" {
		if _, explicitOverride := parsedExtraInputs[capKey]; explicitOverride && effectiveCapInput != policyCap {
			overridePolicyCap := resolveOverrideCapability(effectiveCapInput, localCfg.DispatchBindings, targetCfg.Automation)
			if overridePolicyCap != "" && overridePolicyCap != policyCap {
				extraDiags := ValidateDispatch(ValidationInput{
					Automation:       targetCfg.Automation,
					PolicyCapability: overridePolicyCap,
					PolicyStage:      resolvePolicyStage("", effectiveCapInput, binding, targetCfg.Automation),
					Mode:             effectiveMode,
					Hold:             effectiveHold,
					WorkflowFound:    wfFound,
					WorkflowPath:     workflowRelPath,
					WorkflowSchema:   wfSchema,
					RequestedInputs:  requestedInputs,
				})
				diags = mergeUniqueDiagnostics(diags, extraDiags)
			}
		}
	}

	reportCap := strings.TrimSpace(capabilityFlag)
	if reportCap == "" {
		reportCap = effectiveCapInput
	}

	watchTimeoutLabel := ""
	watchIntervalLabel := ""
	if watchFlag {
		watchTimeoutLabel = watchTimeout.String()
		watchIntervalLabel = watchInterval.String()
	}

	if domain.HasBlockingDiagnostics(diags) {
		report := domain.DispatchReport{
			SchemaVersion: domain.SchemaVersionOutput,
			OK:            false,
			DryRun:        dryRun,
			Repo:          targetRepo,
			Workflow:      workflowName,
			Ref:           refFlag,
			Capability:    reportCap,
			Mode:          effectiveMode,
			Hold:          effectiveHold,
			Watch:         watchFlag,
			WatchTimeout:  watchTimeoutLabel,
			WatchInterval: watchIntervalLabel,
			Inputs:        requestedInputs,
			Diagnostics:   diags,
		}
		return renderDispatchOutcome(report, asJSON, deps)
	}

	if dryRun {
		report := domain.DispatchReport{
			SchemaVersion: domain.SchemaVersionOutput,
			OK:            true,
			DryRun:        true,
			Repo:          targetRepo,
			Workflow:      workflowName,
			Ref:           refFlag,
			Capability:    reportCap,
			Mode:          effectiveMode,
			Hold:          effectiveHold,
			Watch:         watchFlag,
			WatchTimeout:  watchTimeoutLabel,
			WatchInterval: watchIntervalLabel,
			Inputs:        requestedInputs,
			Diagnostics:   []domain.Diagnostic{},
		}
		return renderDispatchOutcome(report, asJSON, deps)
	}

	if deps.Dispatcher == nil {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight dispatch: capability dispatcher is not configured\n")
		return domain.ExitConfigError
	}

	result, err := deps.Dispatcher.DispatchWorkflow(ctx, domain.WorkflowDispatchRequest{
		Repo:     targetRepo,
		Workflow: workflowName,
		Ref:      strings.TrimSpace(refFlag),
		Inputs:   requestedInputs,
	})
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}

	runID, _ := domain.ExtractWorkflowRunID(result.RunURL)
	report := domain.DispatchReport{
		SchemaVersion: domain.SchemaVersionOutput,
		OK:            true,
		DryRun:        false,
		Repo:          targetRepo,
		Workflow:      workflowName,
		Ref:           strings.TrimSpace(refFlag),
		Capability:    reportCap,
		Mode:          effectiveMode,
		Hold:          effectiveHold,
		Watch:         watchFlag,
		WatchTimeout:  watchTimeoutLabel,
		WatchInterval: watchIntervalLabel,
		Inputs:        requestedInputs,
		RunID:         runID,
		RunURL:        result.RunURL,
		Diagnostics:   []domain.Diagnostic{},
	}

	if watchFlag {
		return watchDispatchedRun(ctx, watchExecution{
			report:   report,
			timeout:  watchTimeout,
			interval: watchInterval,
			asJSON:   asJSON,
			workflow: workflowName,
		}, deps)
	}

	return renderDispatchOutcome(report, asJSON, deps)
}

type targetLookup struct {
	repoOverride string
	repoDir      string
	ref          string
	localCfg     domain.PreflightConfig
}

type workflowSource struct {
	targetRepo      string
	repoRoot        string
	workflowRelPath string
	ref             string
	isRemote        bool
}

func resolveDispatchTarget(
	ctx context.Context,
	lookup targetLookup,
	deps CommandDeps,
) (cfg domain.PreflightConfig, targetRepo string, isRemote bool, err error) {
	trimmedOverride := strings.TrimSpace(lookup.repoOverride)
	localSlug := ""
	if deps.SlugResolver != nil && lookup.localCfg.RepoRoot != "" {
		if slug, slugErr := deps.SlugResolver.ResolveSlug(ctx, lookup.localCfg.RepoRoot); slugErr == nil {
			localSlug = slug
		}
	}

	trimmedRef := strings.TrimSpace(lookup.ref)

	if trimmedOverride == "" {
		if trimmedRef == "" {
			return lookup.localCfg, localSlug, false, nil
		}
		// --ref explicitly supplied without -R: read automation.json and workflow remotely at that ref.
		if localSlug == "" {
			return domain.PreflightConfig{}, "", false, fmt.Errorf("--ref %q requires a target repository: pass -R [HOST/]OWNER/REPO or run inside a git repository with an origin remote", trimmedRef)
		}
		if deps.RemoteDescriber == nil || deps.Dispatcher == nil {
			return domain.PreflightConfig{}, "", false, fmt.Errorf("cannot read remote ref %q for %s: remote dispatcher is not configured", trimmedRef, localSlug)
		}
		remoteCfg, err := deps.RemoteDescriber.LoadRemote(ctx, localSlug, trimmedRef, deps.Dispatcher)
		if err != nil {
			return domain.PreflightConfig{}, "", false, fmt.Errorf("load remote automation config for %s@%s: %w", localSlug, trimmedRef, err)
		}
		return remoteCfg, localSlug, true, nil
	}

	normalized, ok := domain.FormatRepoRef(trimmedOverride)
	if !ok {
		return domain.PreflightConfig{}, "", false, fmt.Errorf("invalid -R/--repo %q (expected [HOST/]OWNER/REPO)", trimmedOverride)
	}

	// If local checkout explicitly matches -R and no explicit remote ref override is requested, use local files.
	if localSlug != "" && domain.RepoSlugsMatch(localSlug, trimmedOverride) && trimmedRef == "" {
		return lookup.localCfg, normalized, false, nil
	}

	if strings.TrimSpace(lookup.repoDir) != "" && localSlug != "" && !domain.RepoSlugsMatch(localSlug, trimmedOverride) {
		return domain.PreflightConfig{}, "", false, fmt.Errorf("--repo-dir %q resolves to %q, which does not match -R/--repo %q", lookup.repoDir, localSlug, trimmedOverride)
	}

	if deps.RemoteDescriber == nil || deps.Dispatcher == nil {
		return domain.PreflightConfig{}, "", false, fmt.Errorf("cannot read remote repository %s: remote dispatcher is not configured", normalized)
	}
	remoteCfg, err := deps.RemoteDescriber.LoadRemote(ctx, normalized, trimmedRef, deps.Dispatcher)
	if err != nil {
		return domain.PreflightConfig{}, "", false, fmt.Errorf("load remote automation config for %s: %w", normalized, err)
	}
	return remoteCfg, normalized, true, nil
}

func readWorkflowBytes(
	ctx context.Context,
	src workflowSource,
	dispatcher domain.CapabilityDispatcher,
) ([]byte, bool, error) {
	if src.isRemote {
		if dispatcher == nil {
			return nil, false, errors.New("remote dispatcher is not configured")
		}
		return dispatcher.ReadRepoFile(ctx, src.targetRepo, src.workflowRelPath, strings.TrimSpace(src.ref))
	}
	fullPath := filepath.Join(src.repoRoot, filepath.FromSlash(src.workflowRelPath))
	raw, err := os.ReadFile(fullPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return raw, true, nil
}

type inputBuildArgs struct {
	binding            domain.DispatchBinding
	schema             domain.WorkflowSchema
	capability         string
	capabilitySet      bool
	mode               string
	modeSet            bool
	hold               bool
	instructions       string
	instructionsSet    bool
	issueArtifact      string
	issueArtifactSet   bool
	contextRepos       []string
	contextRepoIDs     []string
	emitContextIDs     bool
	rawContextSupplied bool
	prefetchURLs       []string
	excludePaths       string
	excludePathsSet    bool
	baseBranch         string
	baseBranchSet      bool
	extraInputs        map[string]string
}

func buildInputs(a inputBuildArgs) map[string]string {
	out := make(map[string]string)

	// 1. Apply binding defaults first.
	for k, v := range a.binding.DefaultInputs {
		out[k] = v
	}

	resolveKey := func(logical string, candidates ...string) string {
		if mapped, ok := a.binding.InputMap[logical]; ok && strings.TrimSpace(mapped) != "" {
			return strings.TrimSpace(mapped)
		}
		for _, c := range candidates {
			if _, exists := a.schema.Inputs[c]; exists {
				return c
			}
		}
		if len(candidates) > 0 {
			return candidates[0]
		}
		return logical
	}

	if a.capabilitySet && a.capability != "" {
		// Only inject capability input if not already set by binding.DefaultInputs, and
		// if explicitly mapped or declared in the workflow schema.
		key := resolveKey("capability", "capability")
		if _, alreadyDefault := a.binding.DefaultInputs[key]; !alreadyDefault {
			if _, inMap := a.binding.InputMap["capability"]; inMap || hasSchemaInput(a.schema, key) {
				out[key] = a.capability
			}
		}
	}

	if a.modeSet {
		key := resolveKey("mode", "mode")
		out[key] = a.mode
	} else if hasSchemaInput(a.schema, resolveKey("mode", "mode")) {
		key := resolveKey("mode", "mode")
		if _, exists := out[key]; !exists {
			out[key] = a.mode
		}
	}

	if a.hold {
		key := resolveKey("hold", "hold")
		out[key] = "true"
	}

	if a.instructionsSet {
		key := resolveKey("instructions", "task_instructions", "instructions")
		out[key] = a.instructions
	}

	if a.issueArtifactSet {
		key := resolveKey("issue_artifact", "issue_artifact_ref", "issue_artifact")
		out[key] = a.issueArtifact
	}

	if len(a.contextRepos) > 0 {
		key := resolveKey("context_repos", "context_repos")
		out[key] = strings.Join(a.contextRepos, ",")
		if a.emitContextIDs && len(a.contextRepoIDs) > 0 {
			idKey := resolveKey("context_repo_ids", "context_repo_ids")
			if _, inMap := a.binding.InputMap["context_repo_ids"]; inMap || hasSchemaInput(a.schema, idKey) {
				out[idKey] = strings.Join(a.contextRepoIDs, ",")
			}
		}
	}

	if len(a.prefetchURLs) > 0 {
		key := resolveKey("prefetch_urls", "prefetch_urls")
		out[key] = strings.Join(a.prefetchURLs, "\n")
	}

	if a.excludePathsSet {
		key := resolveKey("exclude_paths", "exclude_paths")
		out[key] = a.excludePaths
	}

	if a.baseBranchSet {
		key := resolveKey("base_branch", "base_branch")
		out[key] = a.baseBranch
	}

	for k, v := range a.extraInputs {
		out[k] = v
	}

	// Ensure resolved context_repos and context_repo_ids always reflect validated metadata.
	if len(a.contextRepos) > 0 {
		out[resolveKey("context_repos", "context_repos")] = strings.Join(a.contextRepos, ",")
		idKey := resolveKey("context_repo_ids", "context_repo_ids")
		if a.emitContextIDs && len(a.contextRepoIDs) > 0 {
			if _, inMap := a.binding.InputMap["context_repo_ids"]; inMap || hasSchemaInput(a.schema, idKey) {
				out[idKey] = strings.Join(a.contextRepoIDs, ",")
			}
		} else {
			delete(out, idKey)
		}
	} else if a.rawContextSupplied {
		// Raw context_repos only contained self-references (deduped to empty); clear both fields so names/IDs stay aligned.
		delete(out, resolveKey("context_repos", "context_repos"))
		delete(out, resolveKey("context_repo_ids", "context_repo_ids"))
	}

	return out
}

func resolveInputKey(binding domain.DispatchBinding, schema domain.WorkflowSchema, logical string, candidates ...string) string {
	if mapped, ok := binding.InputMap[logical]; ok && strings.TrimSpace(mapped) != "" {
		return strings.TrimSpace(mapped)
	}
	for _, c := range candidates {
		if _, exists := schema.Inputs[c]; exists {
			return c
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return logical
}

func resolveEffectivePolicyInputs(
	binding domain.DispatchBinding,
	schema domain.WorkflowSchema,
	finalInputs map[string]string,
	modeFlag string,
	holdFlag bool,
) (effectiveMode string, effectiveHold bool, effectiveCapInput string) {
	effectiveMode = modeFlag
	modeKey := resolveInputKey(binding, schema, "mode", "mode")
	if v, ok := finalInputs[modeKey]; ok && strings.TrimSpace(v) != "" {
		effectiveMode = strings.TrimSpace(v)
	}

	effectiveHold = holdFlag
	holdKey := resolveInputKey(binding, schema, "hold", "hold")
	if v, ok := finalInputs[holdKey]; ok {
		trimmed := strings.TrimSpace(v)
		if strings.EqualFold(trimmed, "true") {
			effectiveHold = true
		} else if strings.EqualFold(trimmed, "false") || trimmed == "" {
			effectiveHold = false
		}
	}

	capKey := resolveInputKey(binding, schema, "capability", "capability")
	if v, ok := finalInputs[capKey]; ok && strings.TrimSpace(v) != "" {
		effectiveCapInput = strings.TrimSpace(v)
	}
	return effectiveMode, effectiveHold, effectiveCapInput
}

func resolvePolicyCapability(capFlag string, effectiveCapInput string, binding domain.DispatchBinding, auto domain.AutomationConfig) string {
	if strings.TrimSpace(binding.Capability) != "" {
		return strings.TrimSpace(binding.Capability)
	}
	for _, candidate := range []string{capFlag, effectiveCapInput} {
		if candidate == "" {
			continue
		}
		if _, exists := auto.Capabilities[candidate]; exists {
			return candidate
		}
		if strings.TrimSpace(binding.Provider) != "" {
			if _, exists := auto.Capabilities[strings.TrimSpace(binding.Provider)]; exists {
				return strings.TrimSpace(binding.Provider)
			}
		}
		return candidate
	}
	if strings.TrimSpace(binding.Provider) != "" {
		return strings.TrimSpace(binding.Provider)
	}
	return ""
}

func resolveOverrideCapability(capInput string, bindings map[string]domain.DispatchBinding, auto domain.AutomationConfig) string {
	if b, ok := lookupBinding(bindings, capInput); ok && strings.TrimSpace(b.Capability) != "" {
		return strings.TrimSpace(b.Capability)
	}
	if _, exists := auto.Capabilities[capInput]; exists {
		return capInput
	}
	return ""
}

func mergeUniqueDiagnostics(base []domain.Diagnostic, extra []domain.Diagnostic) []domain.Diagnostic {
	seen := make(map[string]bool, len(base))
	out := make([]domain.Diagnostic, 0, len(base)+len(extra))
	for _, d := range base {
		k := string(d.Severity) + "|" + d.File + "|" + d.CheckID + "|" + d.Rule + "|" + d.Message
		seen[k] = true
		out = append(out, d)
	}
	for _, d := range extra {
		k := string(d.Severity) + "|" + d.File + "|" + d.CheckID + "|" + d.Rule + "|" + d.Message
		if !seen[k] {
			seen[k] = true
			out = append(out, d)
		}
	}
	domain.SortDiagnostics(out)
	return out
}

func resolvePolicyStage(stageFlag string, capFlag string, binding domain.DispatchBinding, auto domain.AutomationConfig) string {
	if stageFlag != "" {
		return stageFlag
	}
	if strings.TrimSpace(binding.Stage) != "" {
		return strings.TrimSpace(binding.Stage)
	}
	if capFlag != "" {
		if _, exists := auto.Stages[capFlag]; exists {
			return capFlag
		}
	}
	return ""
}

func lookupBinding(bindings map[string]domain.DispatchBinding, key string) (domain.DispatchBinding, bool) {
	if len(bindings) == 0 || strings.TrimSpace(key) == "" {
		return domain.DispatchBinding{}, false
	}
	b, ok := bindings[strings.TrimSpace(key)]
	return b, ok
}

func hasSchemaInput(schema domain.WorkflowSchema, name string) bool {
	_, ok := schema.Inputs[name]
	return ok
}

func parseExtraInputs(entries []string) (map[string]string, error) {
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		k, v, ok := strings.Cut(entry, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("invalid --input %q (expected key=value)", entry)
		}
		out[k] = v
	}
	return out, nil
}

func hasFlag(args []string, name string) bool {
	prefix := name + "="
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == name || strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}
