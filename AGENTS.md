# AGENTS.md

Repository guidance for `gh-preflight`, a public MIT, vendor-agnostic Go GitHub CLI extension.

## Architecture Boundaries

- **Zero org, user, machine, or harness hardcoding** anywhere in Go source, tests, or CLI runtime configuration (`.preflight.json`, `~/.config/gh-preflight/config.json`). Only repository-hosting automation metadata (`automation.json`, `lefthook.yml`, `.github/`) binds this checkout to its hosting organization's CI workflows and standards.
- **Hexagonal / vertical slices**:
  - `cmd/gh-preflight/`: thin composition root only.
  - `internal/domain/`: pure ports and immutable value types (zero OS/vendor dependencies).
  - `internal/slices/{describe,prcontract,prcreate,check,issue,dispatch,peers}/`: self-contained CLI feature slices.
  - `internal/adapters/{configloader,gitdiff,githubcli,stdtools,externalprovider,renderer}/`: concrete adapters implementing domain ports.
- **Configuration and external provider trust boundary**:
  - **User config** (`~/.config/gh-preflight/config.json` or `$XDG_CONFIG_HOME/gh-preflight/config.json`) and `GH_PREFLIGHT_PROVIDERS` manifests are operator-trusted and may declare external providers, baseline `prContractPolicy`, `checkPolicies`, `issueBodyContract`, `issueFieldsContract`, `dispatchBindings`, and `trustedRepos`.
  - **Repo config** (`.preflight.json`, `automation.json`, `docs/conventions/source-control.yaml`, PR templates) scopes repository PR contracts and automation metadata; repo-local `.preflight.json` providers must fail closed and never execute (nor silently disable operator-trusted providers) unless explicitly trusted via user config `trustedRepos`, `--trust-repo-providers`, or `GH_PREFLIGHT_TRUST_REPO_PROVIDERS`.
  - **Domain vocabulary**: see [`GLOSSARY.md`](GLOSSARY.md) (distinguishes CLI `Commands` from repository concern `Surfaces`).

## Local Verification

Repository automation checks and language configuration live in
[`automation.json`](automation.json) (verification commands exposed here for
onboarding):

```bash
go vet ./...
go test -race -count=1 ./...
golangci-lint run
```
