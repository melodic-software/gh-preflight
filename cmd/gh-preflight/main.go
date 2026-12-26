package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/adapters/externalprovider"
	"github.com/melodic-software/gh-preflight/internal/adapters/gitdiff"
	"github.com/melodic-software/gh-preflight/internal/adapters/githubcli"
	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/adapters/stdtools"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/check"
	"github.com/melodic-software/gh-preflight/internal/slices/describe"
	"github.com/melodic-software/gh-preflight/internal/slices/prcontract"
	"github.com/melodic-software/gh-preflight/internal/slices/prcreate"
)

var version = "dev"

const rootUsage = `Usage: gh preflight <command> [flags]

Fast, vendor-agnostic repository and pull request preflight checks.

Commands:
  describe     Project effective PR contract and registered check providers
  check        Run change-scoped or full repository preflight checks
  pr           Validate a PR title and body against the repository PR contract
  pr create    Run fast preflight + PR contract validation before 'gh pr create'
  version      Print gh-preflight version

Run 'gh preflight <command> --help' for command-specific flags.
`

func main() {
	workDir, err := os.Getwd()
	if err != nil {
		workDir = "."
	}
	os.Exit(run(context.Background(), os.Args[1:], workDir, os.Stdin, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, workDir string, stdin io.Reader, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stdout, rootUsage)
		return domain.ExitOK
	}

	loader := configloader.NewLoader()
	detector := gitdiff.NewGitChangeDetector()
	gateway := githubcli.NewGateway()
	outRenderer := renderer.New()

	buildProviders := func(cfg domain.PreflightConfig, repoCtx domain.RepoContext) []domain.CheckProvider {
		providers := []domain.CheckProvider{
			gitdiff.NewLineEndingsProvider(),
			stdtools.NewActionsLockProvider(),
			stdtools.NewActionlintProvider(),
			stdtools.NewZizmorProvider(),
			stdtools.NewAstGrepProvider(),
			stdtools.NewPowerShellAnalyzerProvider(),
		}
		for _, spec := range cfg.ExternalProviders {
			providers = append(providers, externalprovider.New(spec, repoCtx))
		}
		return providers
	}

	switch args[0] {
	case "-h", "--help", "help":
		_, _ = io.WriteString(stdout, rootUsage)
		return domain.ExitOK
	case "version", "--version", "-v":
		_, _ = fmt.Fprintf(stdout, "gh-preflight %s\n", resolvedVersion())
		return domain.ExitOK
	case "describe":
		return describe.RunCLI(args[1:], describe.CommandDeps{
			Describer:     loader,
			BuildProvider: buildProviders,
			Renderer:      outRenderer,
			Stdout:        stdout,
			Stderr:        stderr,
			WorkDir:       workDir,
		})
	case "check":
		return check.RunCLI(ctx, args[1:], check.CommandDeps{
			Describer:     loader,
			Detector:      detector,
			BuildProvider: buildProviders,
			Renderer:      outRenderer,
			Stdout:        stdout,
			Stderr:        stderr,
			WorkDir:       workDir,
		})
	case "pr":
		if len(args) >= 2 && args[1] == "create" {
			return prcreate.RunCLI(ctx, args[2:], prcreate.CommandDeps{
				Describer:     loader,
				Detector:      detector,
				BuildProvider: buildProviders,
				Gateway:       gateway,
				Renderer:      outRenderer,
				Stdin:         stdin,
				Stdout:        stdout,
				Stderr:        stderr,
				WorkDir:       workDir,
			})
		}
		return prcontract.RunCLI(args[1:], prcontract.CommandDeps{
			Describer: loader,
			Renderer:  outRenderer,
			Stdin:     stdin,
			Stdout:    stdout,
			Stderr:    stderr,
			WorkDir:   workDir,
		})
	default:
		_, _ = fmt.Fprintf(stderr, "gh-preflight: unknown command %q\n\n%s", args[0], rootUsage)
		return domain.ExitConfigError
	}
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
