package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/adapters/externalprovider"
	"github.com/melodic-software/gh-preflight/internal/adapters/gitdiff"
	"github.com/melodic-software/gh-preflight/internal/adapters/githubcli"
	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/adapters/servicerules"
	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/check"
	"github.com/melodic-software/gh-preflight/internal/slices/describe"
	"github.com/melodic-software/gh-preflight/internal/slices/dispatch"
	"github.com/melodic-software/gh-preflight/internal/slices/facts"
	"github.com/melodic-software/gh-preflight/internal/slices/issue"
	"github.com/melodic-software/gh-preflight/internal/slices/peers"
	"github.com/melodic-software/gh-preflight/internal/slices/prcontract"
	"github.com/melodic-software/gh-preflight/internal/slices/prcreate"
)

var version = "dev"

const rootUsage = `Usage: gh preflight [-C <path>] <command> [flags]

Fast, vendor-agnostic repository, issue, workflow dispatch, and pull request preflight checks.

Global Flags:
  -C <path>    Run as if gh preflight was started in <path> instead of the current directory

Commands:
  describe     Project effective PR contract, automation readiness, and check providers
  facts        Print a remote repository's declared automation facts as JSON
  check        Run change-scoped or full repository preflight checks
  pr           Validate a PR title and body against the repository PR contract
  pr scaffold  Generate a contract-compliant PR body skeleton for the repository
  pr create    Run fast preflight + PR contract validation before 'gh pr create'
  issue        Validate and create contract-compliant issues and work-item trees
  dispatch     Validate capability policies and workflow schemas before 'gh workflow run'
  peers        Inspect local worktrees, external workspace probes, and GitHub peer activity
  version      Print gh-preflight version

Run 'gh preflight <command> --help' for command-specific flags.
`

const envTrustRepoProviders = "GH_PREFLIGHT_TRUST_REPO_PROVIDERS"

type cliEnv struct {
	workDir   string
	stdin     io.Reader
	stdout    io.Writer
	stderr    io.Writer
	envLookup func(string) string
}

func main() {
	workDir, err := os.Getwd()
	if err != nil {
		workDir = "."
	}
	os.Exit(run(context.Background(), os.Args[1:], cliEnv{
		workDir:   workDir,
		stdin:     os.Stdin,
		stdout:    os.Stdout,
		stderr:    os.Stderr,
		envLookup: os.Getenv,
	}))
}

func run(ctx context.Context, args []string, env cliEnv) int {
	workDir, rest, err := extractRootWorkDir(env.workDir, args)
	if err != nil {
		_, _ = fmt.Fprintf(env.stderr, "gh-preflight: %v\n", err)
		return domain.ExitConfigError
	}
	env.workDir = workDir
	if len(rest) == 0 {
		_, _ = io.WriteString(env.stdout, rootUsage)
		return domain.ExitOK
	}
	if rest[0] == configloader.RefreshCommand {
		return refreshRules(ctx, rest[1:], env.stderr)
	}

	return routeCommand(ctx, rest, env)
}

func routeCommand(ctx context.Context, args []string, env cliEnv) int {
	lookupEnv := env.envLookup
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}
	trustRepoProviders := isEnvTruthy(lookupEnv(envTrustRepoProviders))

	loader := configloader.NewLoader()
	loader.EnvLookup = lookupEnv
	hookCheckouts := configloader.NewHookCheckouts(loader)
	detector := gitdiff.NewGitChangeDetector()
	gateway := githubcli.NewGateway()
	workItems := githubcli.NewWorkItemClient()
	dispatcher := githubcli.NewDispatcher()
	peerClient := githubcli.NewPeerClient()
	outRenderer := renderer.New()

	buildProviders := func(cfg domain.PreflightConfig, repoCtx domain.RepoContext) []domain.CheckProvider {
		return checkProviders(cfg, repoCtx, dispatcher)
	}

	switch args[0] {
	case "-h", "--help", "help":
		_, _ = io.WriteString(env.stdout, rootUsage)
		return domain.ExitOK
	case "version", "--version", "-v":
		_, _ = fmt.Fprintf(env.stdout, "gh-preflight %s\n", resolvedVersion())
		return domain.ExitOK
	case "describe":
		return describe.RunCLI(args[1:], describe.CommandDeps{
			Describer:          loader,
			BuildProvider:      buildProviders,
			Renderer:           outRenderer,
			Stdout:             env.stdout,
			Stderr:             env.stderr,
			WorkDir:            env.workDir,
			TrustRepoProviders: trustRepoProviders,
		})
	case "facts":
		return facts.RunCLI(ctx, args[1:], facts.CommandDeps{
			Metadata:   dispatcher,
			Automation: loader,
			Files:      dispatcher,
			Signal:     loader,
			Variables:  dispatcher,
			Stdout:     env.stdout,
			Stderr:     env.stderr,
		})
	case "check":
		return check.RunCLI(ctx, args[1:], check.CommandDeps{
			Describer:          loader,
			Rules:              hookCheckouts,
			Detector:           detector,
			BuildProvider:      buildProviders,
			Renderer:           outRenderer,
			Stdout:             env.stdout,
			Stderr:             env.stderr,
			WorkDir:            env.workDir,
			TrustRepoProviders: trustRepoProviders,
			EnvLookup:          lookupEnv,
		})
	case "pr":
		if len(args) >= 2 && args[1] == "create" {
			return prcreate.RunCLI(ctx, args[2:], prcreate.CommandDeps{
				Describer:          loader,
				Rules:              hookCheckouts,
				RemoteDescriber:    loader,
				RemoteReader:       dispatcher,
				SlugResolver:       detector,
				Detector:           detector,
				BuildProvider:      buildProviders,
				Gateway:            gateway,
				Renderer:           outRenderer,
				Stdin:              env.stdin,
				Stdout:             env.stdout,
				Stderr:             env.stderr,
				WorkDir:            env.workDir,
				TrustRepoProviders: trustRepoProviders,
				EnvLookup:          lookupEnv,
			})
		}
		if len(args) >= 2 && args[1] == "scaffold" {
			return prcontract.RunScaffoldCLI(args[2:], prcontract.ScaffoldDeps{
				Describer: loader,
				Renderer:  outRenderer,
				Stdout:    env.stdout,
				Stderr:    env.stderr,
				WorkDir:   env.workDir,
			})
		}
		return prcontract.RunCLI(ctx, args[1:], prcontract.CommandDeps{
			Describer:    loader,
			SlugResolver: detector,
			Renderer:     outRenderer,
			Stdin:        env.stdin,
			Stdout:       env.stdout,
			Stderr:       env.stderr,
			WorkDir:      env.workDir,
			EnvLookup:    lookupEnv,
		})
	case "issue":
		return issue.RunCLI(ctx, args[1:], issue.CommandDeps{
			Describer:    loader,
			SlugResolver: detector,
			Store:        workItems,
			ShellParser:  stdtools.BashParser{},
			Renderer:     outRenderer,
			Stdin:        env.stdin,
			Stdout:       env.stdout,
			Stderr:       env.stderr,
			WorkDir:      env.workDir,
		})
	case "dispatch":
		return dispatch.RunCLI(ctx, args[1:], dispatch.CommandDeps{
			Describer:       loader,
			RemoteDescriber: loader,
			SlugResolver:    detector,
			Dispatcher:      dispatcher,
			Renderer:        outRenderer,
			Stdin:           env.stdin,
			Stdout:          env.stdout,
			Stderr:          env.stderr,
			WorkDir:         env.workDir,
		})
	case "peers":
		return peers.RunCLI(ctx, args[1:], peers.CommandDeps{
			Describer:          loader,
			LocalInspector:     detector,
			BuildProbes:        buildWorkspaceProbes,
			RemoteReader:       peerClient,
			SlugResolver:       detector,
			Renderer:           outRenderer,
			Stdout:             env.stdout,
			Stderr:             env.stderr,
			WorkDir:            env.workDir,
			TrustRepoProviders: trustRepoProviders,
		})
	default:
		_, _ = fmt.Fprintf(env.stderr, "gh-preflight: unknown command %q\n\n%s", args[0], rootUsage)
		return domain.ExitConfigError
	}
}

func refreshRules(ctx context.Context, folders []string, stderr io.Writer) int {
	for _, folder := range folders {
		if err := configloader.RefreshHookCheckout(ctx, folder); err != nil {
			_, _ = fmt.Fprintf(stderr, "gh-preflight: %v\n", err)
			return domain.ExitConfigError
		}
	}
	return domain.ExitOK
}

func resolvedVersion() string {
	if version != "" && version != "dev" {
		return version
	}
	if buildInfo, ok := debug.ReadBuildInfo(); ok && buildInfo.Main.Version != "" && buildInfo.Main.Version != "(devel)" {
		return buildInfo.Main.Version
	}
	return "dev"
}

func isEnvTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func buildWorkspaceProbes(cfg domain.PreflightConfig, repoCtx domain.RepoContext) []domain.ExternalWorkspaceProbe {
	probes := make([]domain.ExternalWorkspaceProbe, 0, len(cfg.WorkspaceProbeProviders))
	for _, spec := range cfg.WorkspaceProbeProviders {
		probes = append(probes, externalprovider.NewWorkspaceProbe(spec, repoCtx))
	}
	return probes
}

func checkProviders(cfg domain.PreflightConfig, repoCtx domain.RepoContext, dispatcher domain.RemoteDirectoryReader) []domain.CheckProvider {
	providers := []domain.CheckProvider{
		gitdiff.NewLineEndingsProvider(),
		stdtools.NewActionsLockProvider(),
		stdtools.NewActionlintProvider(cfg.CheckPolicies[stdtools.ActionlintCheckID]),
		stdtools.NewZizmorProvider(cfg.CheckPolicies[stdtools.ZizmorCheckID]),
		stdtools.NewAstGrepProvider(),
		stdtools.NewPowerShellAnalyzerProvider(cfg.CheckPolicies[stdtools.PowerShellAnalyzerCheckID]),
		stdtools.NewTyposProvider(cfg.CheckPolicies[stdtools.TyposCheckID]),
		stdtools.NewShellCheckProvider(repoCtx.RepoRoot, cfg.CheckPolicies[stdtools.ShellCheckCheckID]),
		stdtools.NewShfmtProvider(repoCtx.RepoRoot),
		stdtools.NewYamllintProvider(cfg.CheckPolicies[domain.YamllintCheckID]),
		stdtools.NewTombiProvider(),
		stdtools.NewJSONSyntaxProvider(),
		stdtools.NewHadolintProvider(cfg.CheckPolicies[domain.HadolintCheckID]),
		stdtools.NewMarkdownlintProvider(cfg.CheckPolicies[domain.MarkdownlintCheckID]),
		stdtools.NewEditorConfigProvider(cfg.CheckPolicies[stdtools.EditorConfigCheckID]),
	}
	if cfg.RunningServiceRules != nil {
		providers = append(providers, servicerules.New(*cfg.RunningServiceRules, dispatcher, repoCtx))
	}
	for _, spec := range cfg.ExternalProviders {
		providers = append(providers, externalprovider.New(spec, repoCtx))
	}
	return providers
}
