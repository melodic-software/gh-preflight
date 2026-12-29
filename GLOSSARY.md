# Glossary

Repository-local ubiquitous language for `gh-preflight`. Exact flags, config keys, environment variables, and file locations live in the [README](README.md).

## Capability Probe

A fast check, made before a check provider runs, of whether the tool and repository prerequisites it needs are present. A repository without the prerequisites skips the check. A missing tool leaves it **Unverified** when a file needs it.

## Check Provider

A single check that `gh-preflight` can run, either built in or supplied externally through a provider manifest. Each provider declares the commands it takes part in, the profiles that include it, and the surfaces and files it governs; see [External Provider Manifest](README.md#external-provider-manifest-preflightproviderv1).

## Command

A `gh preflight` subcommand, such as `describe`, `check`, or `pr`, that a check provider can take part in. Distinct from **Surfaces**, which name the repository areas a check inspects.

## Profile

A check execution depth tier: `fast` for local hooks, which have little time, and `pr create`, `full` for comprehensive pre-PR and CI runs.

## Running Service Rules

The rules that a deployed service applies now to a configuration file it reads. They can be older than the newest published rules, so a file that is valid by the newest ones can still be refused.

## Surfaces

The repository concern areas that a check provider inspects, such as workflows, code, docs, formatting, config, or security. Distinct from a **Command**, which names the CLI subcommand a check takes part in.

Avoid: listing CLI subcommands as surfaces; declare CLI participation as commands.

## Trust Boundary

The fail-closed separation between trusted operator configuration and untrusted repository-local configuration. Providers declared by a repository never run and cannot silently disable trusted providers unless the operator explicitly trusts that repository; see [External Provider Manifest](README.md#external-provider-manifest-preflightproviderv1).

## Unverified

The outcome of a check whose tool is missing although a file needs it, of an external check that timed out, or of a `peers` probe that gave no answer. It is neither a pass nor a finding. Distinct from a skipped check, which has nothing to do.
