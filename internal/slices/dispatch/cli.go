package dispatch

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/melodic-software/gh-preflight/internal/cliflags"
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

// RunCLI executes the `gh preflight dispatch` vertical slice.
func RunCLI(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("dispatch", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var f dispatchFlags
	fs.StringVar(&f.repoOverride, "R", "", "")
	fs.StringVar(&f.repoOverride, "repo", "", "")
	fs.StringVar(&f.repoDir, "repo-dir", "", "")
	fs.StringVar(&f.chDir, "C", "", "")
	fs.StringVar(&f.workflowFlag, "workflow", "", "")
	fs.StringVar(&f.capabilityFlag, "capability", "", "")
	fs.StringVar(&f.stageFlag, "stage", "", "")
	fs.StringVar(&f.modeFlag, "mode", ModeReadonly, "")
	fs.BoolVar(&f.holdFlag, "hold", false, "")
	fs.StringVar(&f.instructions, "instructions", "", "")
	fs.StringVar(&f.instructionsFile, "instructions-file", "", "")
	fs.StringVar(&f.issueArtifact, "issue-artifact", "", "")
	fs.Var(&f.contextRepos, "context-repo", "")
	fs.Var(&f.prefetchURLs, "prefetch-url", "")
	fs.StringVar(&f.excludePaths, "exclude-paths", "", "")
	fs.StringVar(&f.baseBranch, "base-branch", "", "")
	fs.StringVar(&f.refFlag, "ref", "", "")
	fs.Var(&f.extraInputs, "input", "")
	fs.BoolVar(&f.watchFlag, "watch", false, "")
	fs.StringVar(&f.watchTimeoutRaw, "watch-timeout", defaultWatchTimeout.String(), "")
	fs.StringVar(&f.watchIntervalRaw, "watch-interval", "", "")
	fs.BoolVar(&f.dryRun, "dry-run", false, "")
	fs.BoolVar(&f.asJSON, "json", false, "")
	fs.BoolVar(&f.showHelp, "help", false, "")
	fs.BoolVar(&f.showHelp, "h", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(deps.Stdout, usageText)
			return domain.ExitOK
		}
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}
	if f.showHelp {
		_, _ = io.WriteString(deps.Stdout, usageText)
		return domain.ExitOK
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return domain.ExitConfigError
	}

	exec, err := f.prepare(ctx, args, deps)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}
	report := exec.report
	if domain.HasBlockingDiagnostics(report.Diagnostics) {
		return renderDispatchOutcome(report, exec.asJSON, deps)
	}

	report.Diagnostics = []domain.Diagnostic{}
	if report.DryRun {
		report.OK = true
		return renderDispatchOutcome(report, exec.asJSON, deps)
	}

	if deps.Dispatcher == nil {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight dispatch: capability dispatcher is not configured\n")
		return domain.ExitConfigError
	}

	result, err := deps.Dispatcher.DispatchWorkflow(ctx, domain.WorkflowDispatchRequest{
		Repo:     report.Repo,
		Workflow: report.Workflow,
		Ref:      strings.TrimSpace(report.Ref),
		Inputs:   report.Inputs,
	})
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight dispatch: %v\n", err)
		return domain.ExitConfigError
	}

	report.OK = true
	report.Ref = strings.TrimSpace(report.Ref)
	report.RunID, _ = domain.ExtractWorkflowRunID(result.RunURL)
	report.RunURL = result.RunURL

	if report.Watch {
		exec.report = report
		return watchDispatchedRun(ctx, exec, deps)
	}

	return renderDispatchOutcome(report, exec.asJSON, deps)
}

type dispatchFlags struct {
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
	contextRepos     cliflags.StringSlice
	prefetchURLs     cliflags.StringSlice
	extraInputs      cliflags.StringSlice
}

func (f dispatchFlags) prepare(ctx context.Context, args []string, deps CommandDeps) (watchExecution, error) {
	f.modeFlag = strings.TrimSpace(f.modeFlag)
	switch f.modeFlag {
	case ModeReadonly, ModeDraftPR, ModePR:
	default:
		return watchExecution{}, fmt.Errorf("invalid --mode %q (expected readonly, draft-pr, or pr)", f.modeFlag)
	}

	watchTimeout, err := parseWatchTimeout(f.watchTimeoutRaw)
	if err != nil {
		return watchExecution{}, err
	}
	watchIntervalSet := cliflags.Present(args, "--watch-interval")
	watchInterval := defaultWatchInterval
	if watchIntervalSet {
		watchInterval, err = parseWatchInterval(f.watchIntervalRaw, "--watch-interval")
		if err != nil {
			return watchExecution{}, err
		}
	}

	localDir, err := workdir.ResolveFlag(deps.WorkDir, f.chDir, f.repoDir, "--repo-dir")
	if err != nil {
		return watchExecution{}, err
	}

	inputs, err := f.parseInputs(args, localDir, deps.Stdin)
	if err != nil {
		return watchExecution{}, err
	}

	// Load local config first to obtain user-configured dispatchBindings (and local automation.json if local target).
	localCfg, err := deps.Describer.Load(localDir)
	if err != nil {
		return watchExecution{}, err
	}

	exec := watchExecution{timeout: watchTimeout, interval: watchInterval, asJSON: f.asJSON}
	if !watchIntervalSet && strings.TrimSpace(localCfg.WatchInterval) != "" {
		exec.interval, err = parseWatchInterval(localCfg.WatchInterval, "config.json watchInterval")
		if err != nil {
			return watchExecution{}, err
		}
	}
	if strings.TrimSpace(f.chDir) != "" {
		f.repoDir = localDir
	}
	exec.report, err = f.prepareReport(ctx, deps, localCfg, inputs)
	exec.workflow = exec.report.Workflow
	if f.watchFlag {
		exec.report.WatchTimeout = exec.timeout.String()
		exec.report.WatchInterval = exec.interval.String()
	}
	return exec, err
}

func (f dispatchFlags) parseInputs(args []string, localDir string, stdin io.Reader) (inputBuildArgs, error) {
	instructionsSet := cliflags.Present(args, "--instructions")
	instructionsFileSet := cliflags.Present(args, "--instructions-file")
	if instructionsSet && instructionsFileSet {
		return inputBuildArgs{}, errors.New("pass at most one of --instructions or --instructions-file")
	}
	if instructionsFileSet {
		var err error
		f.instructions, err = readInstructions(stdin, localDir, f.instructionsFile)
		if err != nil {
			return inputBuildArgs{}, err
		}
	}
	// Normalize and validate prompt instructions, context repos, and prefetch URLs early (fail-fast).
	if instructionsSet || instructionsFileSet {
		if err := validateInstructionsLength(f.instructions); err != nil {
			return inputBuildArgs{}, err
		}
	}

	normalizedPrefetchURLs, err := normalizePrefetchURLs(f.prefetchURLs)
	if err != nil {
		return inputBuildArgs{}, err
	}

	parsedExtraInputs, err := parseExtraInputs(f.extraInputs)
	if err != nil {
		return inputBuildArgs{}, err
	}
	return inputBuildArgs{
		capability:       strings.TrimSpace(f.capabilityFlag),
		capabilitySet:    cliflags.Present(args, "--capability"),
		mode:             f.modeFlag,
		modeSet:          cliflags.Present(args, "--mode"),
		hold:             f.holdFlag,
		instructions:     f.instructions,
		instructionsSet:  instructionsSet || instructionsFileSet,
		issueArtifact:    strings.TrimSpace(f.issueArtifact),
		issueArtifactSet: cliflags.Present(args, "--issue-artifact"),
		prefetchURLs:     normalizedPrefetchURLs,
		excludePaths:     strings.TrimSpace(f.excludePaths),
		excludePathsSet:  cliflags.Present(args, "--exclude-paths"),
		baseBranch:       strings.TrimSpace(f.baseBranch),
		baseBranchSet:    cliflags.Present(args, "--base-branch"),
		extraInputs:      parsedExtraInputs,
	}, nil
}

func readInstructions(stdin io.Reader, localDir, file string) (string, error) {
	if file == "-" {
		raw, err := io.ReadAll(stdin)
		if err != nil {
			return "", fmt.Errorf("read stdin instructions: %w", err)
		}
		return strings.TrimSpace(string(raw)), nil
	}
	raw, err := os.ReadFile(workdir.ResolvePath(localDir, file))
	if err != nil {
		return "", fmt.Errorf("read --instructions-file %q: %w", file, err)
	}
	return strings.TrimSpace(string(raw)), nil
}

func (f dispatchFlags) prepareReport(ctx context.Context, deps CommandDeps, localCfg domain.PreflightConfig, inputs inputBuildArgs) (domain.DispatchReport, error) {
	// Resolve dispatch binding from user config when capability matches, or fall back
	// to the configured "default" binding when neither --workflow nor --capability is set.
	bindingKey := inputs.capability
	if bindingKey == "" && strings.TrimSpace(f.workflowFlag) == "" {
		bindingKey = defaultDispatchBindingKey
	}
	binding, hasBinding := lookupBinding(localCfg.DispatchBindings, bindingKey)

	workflowRaw := strings.TrimSpace(f.workflowFlag)
	if workflowRaw == "" && hasBinding {
		workflowRaw = strings.TrimSpace(binding.Workflow)
	}
	if workflowRaw == "" {
		return domain.DispatchReport{}, errors.New("no workflow resolved; pass --workflow <file> or configure \"dispatchBindings\" in ~/.config/gh-preflight/config.json")
	}
	workflowName, workflowRelPath := NormalizeWorkflowPath(workflowRaw)
	targetCfg, targetRepo, isRemote, err := resolveDispatchTarget(ctx, targetLookup{
		repoOverride: f.repoOverride,
		repoDir:      f.repoDir,
		ref:          f.refFlag,
		localCfg:     localCfg,
	}, deps)
	if err != nil {
		return domain.DispatchReport{}, err
	}

	// Read workflow YAML locally or remotely.
	wfBytes, wfFound, err := readWorkflowBytes(ctx, workflowSource{
		targetRepo:      targetRepo,
		repoRoot:        targetCfg.RepoRoot,
		workflowRelPath: workflowRelPath,
		ref:             f.refFlag,
		isRemote:        isRemote,
	}, deps.Dispatcher)
	if err != nil {
		return domain.DispatchReport{}, fmt.Errorf("read workflow %q: %w", workflowRelPath, err)
	}

	var wfSchema domain.WorkflowSchema
	if wfFound {
		wfSchema, err = ParseWorkflowSchema(wfBytes, workflowRelPath)
		if err != nil {
			return domain.DispatchReport{}, err
		}
	}

	inputs.binding, inputs.schema = binding, wfSchema
	if err := inputs.resolveContext(ctx, f.contextRepos, targetRepo, deps.Dispatcher); err != nil {
		return domain.DispatchReport{}, err
	}
	requestedInputs, err := inputs.requestedInputs()
	if err != nil {
		return domain.DispatchReport{}, err
	}

	// Derive effective policy mode, hold, and capability from the FINAL mapped dispatch inputs
	// so dispatchBindings.defaultInputs and --input overrides can never bypass effect/capability checks.
	effectiveMode, effectiveHold, effectiveCapInput := resolveEffectivePolicyInputs(
		binding, wfSchema, requestedInputs, f.modeFlag, f.holdFlag,
	)

	policyCap := resolvePolicyCapability(inputs.capability, effectiveCapInput, binding, targetCfg.Automation)
	policyStage := resolvePolicyStage(strings.TrimSpace(f.stageFlag), effectiveCapInput, binding, targetCfg.Automation)

	validation := ValidationInput{
		Automation:       targetCfg.Automation,
		PolicyCapability: policyCap,
		PolicyStage:      policyStage,
		Mode:             effectiveMode,
		Hold:             effectiveHold,
		WorkflowFound:    wfFound,
		WorkflowPath:     workflowRelPath,
		WorkflowSchema:   wfSchema,
		RequestedInputs:  requestedInputs,
	}
	diags := inputs.validatePolicies(validation, effectiveCapInput, localCfg.DispatchBindings)

	// Base report shared by the blocked, dry-run, and dispatched outcomes.
	return domain.DispatchReport{
		SchemaVersion: domain.SchemaVersionOutput,
		DryRun:        f.dryRun,
		Repo:          targetRepo,
		Workflow:      workflowName,
		Ref:           f.refFlag,
		Capability:    cmp.Or(inputs.capability, effectiveCapInput),
		Mode:          effectiveMode,
		Hold:          effectiveHold,
		Watch:         f.watchFlag,
		Inputs:        requestedInputs,
		Diagnostics:   diags,
	}, nil
}

func (a *inputBuildArgs) resolveContext(ctx context.Context, contextRepos []string, targetRepo string, dispatcher domain.CapabilityDispatcher) error {
	normalizedContextRepos, err := normalizeContextRepos(contextRepos, targetRepo)
	if err != nil {
		return err
	}

	// Reject conflicting CLI flags vs raw --input overrides, and forbid manual context_repo_ids spoofing.
	ctxRepoKey := a.key("context_repos")
	ctxRepoIDsKey := a.key("context_repo_ids")
	prefetchKey := a.key("prefetch_urls")
	if rawIDs, hasRawIDs := a.extraInputs[ctxRepoIDsKey]; hasRawIDs && strings.TrimSpace(rawIDs) != "" {
		return fmt.Errorf("%s is derived automatically from --context-repo and cannot be set via --input", ctxRepoIDsKey)
	}
	if len(normalizedContextRepos) > 0 {
		if _, hasRaw := a.extraInputs[ctxRepoKey]; hasRaw {
			return fmt.Errorf("pass --context-repo OR --input %s=..., not both", ctxRepoKey)
		}
	}
	if len(a.prefetchURLs) > 0 {
		if _, hasRawURLs := a.extraInputs[prefetchKey]; hasRawURLs {
			return fmt.Errorf("pass --prefetch-url OR --input %s=..., not both", prefetchKey)
		}
	}

	// If caller passed raw --input context_repos=..., still resolve metadata and enforce visibility parity.
	if len(normalizedContextRepos) == 0 {
		if rawCtx, hasRaw := a.extraInputs[ctxRepoKey]; hasRaw && strings.TrimSpace(rawCtx) != "" {
			normalizedContextRepos, err = normalizeContextRepos([]string{rawCtx}, targetRepo)
			if err != nil {
				return err
			}
			a.rawContextSupplied = true
		}
	}

	// Resolve numeric IDs and enforce fail-closed cross-repo visibility parity whenever context repos are requested.
	contextResolution, err := resolveContextRepoMetadata(ctx, targetRepo, normalizedContextRepos, dispatcher)
	if err != nil {
		return err
	}

	a.contextRepos = contextResolution.Repos
	a.contextRepoIDs = contextResolution.IDs
	a.emitContextIDs = contextResolution.Emit
	return nil
}

func (a inputBuildArgs) requestedInputs() (map[string]string, error) {
	// Build final workflow_dispatch input map from binding defaults + mapped CLI flags + explicit --input.
	requestedInputs := buildInputs(a)
	prefetchKey := a.key("prefetch_urls")
	// Validate and normalize raw --input prefetch_urls if supplied directly.
	if rawPrefetch, ok := a.extraInputs[prefetchKey]; ok && strings.TrimSpace(rawPrefetch) != "" {
		normRaw, normErr := normalizePrefetchURLs([]string{rawPrefetch})
		if normErr != nil {
			return nil, normErr
		}
		requestedInputs[prefetchKey] = strings.Join(normRaw, "\n")
	}

	// Enforce prompt length cap even when supplied via explicit --input task_instructions=... / defaultInputs.
	instrKey := a.key("instructions", "task_instructions", "instructions")
	if finalInstr, ok := requestedInputs[instrKey]; ok && finalInstr != "" {
		if err := validateInstructionsLength(finalInstr); err != nil {
			return nil, err
		}
	}
	return requestedInputs, nil
}

func (a inputBuildArgs) validatePolicies(in ValidationInput, effectiveCapInput string, bindings map[string]domain.DispatchBinding) []domain.Diagnostic {
	diags := ValidateDispatch(in)
	// If an explicit --input override targeted a different capability key that is separately
	// configured or disabled in automation.json, validate that capability too.
	capKey := a.key("capability")
	if _, explicit := a.extraInputs[capKey]; !explicit || effectiveCapInput == "" || effectiveCapInput == in.PolicyCapability {
		return diags
	}
	override := resolveOverrideCapability(effectiveCapInput, bindings, in.Automation)
	if override == "" || override == in.PolicyCapability {
		return diags
	}
	in.PolicyCapability = override
	in.PolicyStage = resolvePolicyStage("", effectiveCapInput, a.binding, in.Automation)
	return mergeUniqueDiagnostics(diags, ValidateDispatch(in))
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
	localSlug := resolveLocalSlug(ctx, deps.SlugResolver, lookup.localCfg.RepoRoot)
	trimmedRef := strings.TrimSpace(lookup.ref)

	if trimmedOverride == "" {
		if trimmedRef == "" {
			return lookup.localCfg, localSlug, false, nil
		}
		return resolveRemoteRef(ctx, localSlug, trimmedRef, deps)
	}

	normalized, ok := domain.FormatRepoRef(trimmedOverride)
	if !ok {
		return domain.PreflightConfig{}, "", false, fmt.Errorf("invalid -R/--repo %q (expected [HOST/]OWNER/REPO)", trimmedOverride)
	}

	// If local checkout explicitly matches -R and no explicit remote ref override is requested, use local files.
	matchesLocal := localSlug != "" && domain.RepoSlugsMatch(localSlug, trimmedOverride)
	if matchesLocal && trimmedRef == "" {
		return lookup.localCfg, normalized, false, nil
	}

	if strings.TrimSpace(lookup.repoDir) != "" && localSlug != "" && !matchesLocal {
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

func resolveLocalSlug(ctx context.Context, resolver domain.RepoSlugResolver, root string) string {
	if resolver == nil || root == "" {
		return ""
	}
	slug, err := resolver.ResolveSlug(ctx, root)
	if err != nil {
		return ""
	}
	return slug
}

func resolveRemoteRef(ctx context.Context, localSlug, trimmedRef string, deps CommandDeps) (domain.PreflightConfig, string, bool, error) {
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

	a.applyPolicyInputs(out)

	if a.instructionsSet {
		out[a.key("instructions", "task_instructions", "instructions")] = a.instructions
	}

	if a.issueArtifactSet {
		out[a.key("issue_artifact", "issue_artifact_ref", "issue_artifact")] = a.issueArtifact
	}

	if len(a.prefetchURLs) > 0 {
		out[a.key("prefetch_urls")] = strings.Join(a.prefetchURLs, "\n")
	}

	if a.excludePathsSet {
		out[a.key("exclude_paths")] = a.excludePaths
	}

	if a.baseBranchSet {
		out[a.key("base_branch")] = a.baseBranch
	}

	for k, v := range a.extraInputs {
		out[k] = v
	}

	a.applyContextInputs(out)

	return out
}

func (a inputBuildArgs) applyPolicyInputs(out map[string]string) {
	if a.capabilitySet && a.capability != "" {
		// Only inject capability input if not already set by binding.DefaultInputs, and
		// if explicitly mapped or declared in the workflow schema.
		key := a.key("capability")
		if _, alreadyDefault := a.binding.DefaultInputs[key]; !alreadyDefault {
			if _, inMap := a.binding.InputMap["capability"]; inMap || hasSchemaInput(a.schema, key) {
				out[key] = a.capability
			}
		}
	}

	modeKey := a.key("mode")
	if _, exists := out[modeKey]; a.modeSet || (!exists && hasSchemaInput(a.schema, modeKey)) {
		out[modeKey] = a.mode
	}

	if a.hold {
		out[a.key("hold")] = "true"
	}
}

func (a inputBuildArgs) applyContextInputs(out map[string]string) {
	// Ensure resolved context_repos and context_repo_ids always reflect validated metadata.
	if len(a.contextRepos) > 0 {
		out[a.key("context_repos")] = strings.Join(a.contextRepos, ",")
		idKey := a.key("context_repo_ids")
		if a.emitContextIDs && len(a.contextRepoIDs) > 0 {
			if _, inMap := a.binding.InputMap["context_repo_ids"]; inMap || hasSchemaInput(a.schema, idKey) {
				out[idKey] = strings.Join(a.contextRepoIDs, ",")
			}
		} else {
			delete(out, idKey)
		}
	} else if a.rawContextSupplied {
		// Raw context_repos only contained self-references (deduped to empty); clear both fields so names/IDs stay aligned.
		delete(out, a.key("context_repos"))
		delete(out, a.key("context_repo_ids"))
	}
}

func (a *inputBuildArgs) key(logical string, candidates ...string) string {
	return resolveInputKey(a.binding, a.schema, logical, candidates...)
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
	provider := strings.TrimSpace(binding.Provider)
	candidate := cmp.Or(capFlag, effectiveCapInput)
	if candidate == "" {
		return provider
	}
	if _, exists := auto.Capabilities[candidate]; exists {
		return candidate
	}
	if _, exists := auto.Capabilities[provider]; exists && provider != "" {
		return provider
	}
	return candidate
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
