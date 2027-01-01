# Glossary

Repository-local ubiquitous language for `gh-preflight`. Exact flags and command environment variables live in `gh preflight <command> --help` (wrapper flags added by `pr create`, config keys, provider environment variables, and file locations live in the [README](README.md)).

## Capability Probe

A fast check, made before a check provider runs, of whether the tool and repository prerequisites it needs are present. A repository without the prerequisites skips the check. A missing tool leaves it **Unverified** when a file needs it.

## Check Provider

A single check that `gh-preflight` can run, either built in or supplied externally through a provider manifest.

## Running Service Rules

The rules that a deployed service applies now to a configuration file it reads. They can be older than the newest published rules, so a file that is valid by the newest ones can still be refused.

## Surfaces

The repository concern areas that a check provider inspects, such as workflows, code, docs, formatting, config, or security. Distinct from CLI subcommands that invoke checks.

Avoid: listing CLI subcommands as surfaces; declare CLI participation as commands.

## Unverified

The outcome of a check whose tool or GitHub login is missing although a file needs it, of an external check that timed out, or of a `peers` probe that gave no answer. It is neither a pass nor a finding. Distinct from a skipped check, which has nothing to do.
