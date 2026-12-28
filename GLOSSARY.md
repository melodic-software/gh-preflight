# Glossary

Repository-local ubiquitous language for `gh-preflight`.

## Capability Probe

A fast pre-execution check (`CapabilityProbe`) that verifies whether a provider's underlying binary and repository prerequisites are present before running. Missing prerequisites degrade gracefully to `skipped` (`capability-unavailable` or `not-applicable`) rather than failing closed on developer machines.

## Check Provider

An executable unit implementing `domain.CheckProvider` (either built-in under `internal/adapters/` or external via `preflight.provider.v1`). Providers declare which `Commands` they participate in, which `Profiles` include them, and which repository `Surfaces` and `FileGlobs` they govern.

## Command

A CLI subcommand surface (`describe`, `check`, `pr`, `issue`, `dispatch`, `peers`) in which a provider participates. Represented by `ProviderDescriptor.Commands` (distinct from repository concern `Surfaces`).

## Profile

A check execution depth tier (`fast` for sub-3s local hooks and `pr create`, `full` for comprehensive pre-PR and CI runs).

## Running Service Rules

The rules that a deployed service applies now to a configuration file it reads. They can be older than the newest published rules, so a file that is valid by the newest ones can still be refused.

## Surface

A repository concern area inspected by a check provider (for example `workflows`, `code`, `docs`, `formatting`, `config`, `security`). Represented by `ProviderDescriptor.Surfaces` and external provider manifest `surfaces` (distinct from CLI `Commands`).

Avoid: using `surfaces` to list CLI command names (`describe`, `check`); use `commands` for CLI participation.

## Trust Boundary

The fail-closed separation between trusted operator configuration (user config `~/.config/gh-preflight/config.json`, `GH_PREFLIGHT_PROVIDERS` manifests) and untrusted repository-local `.preflight.json`. Repo-local external providers never execute and cannot silently disable trusted providers unless the repo is explicitly trusted via `trustedRepos`, `--trust-repo-providers`, or `GH_PREFLIGHT_TRUST_REPO_PROVIDERS`.
