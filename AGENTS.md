# AGENTS.md

Repository guidance for `gh-preflight`, a public MIT, vendor-agnostic Go GitHub CLI extension.

## Architecture Boundaries

- **Zero org, user, machine, or harness hardcoding** anywhere in source, tests, or configuration.
- **Hexagonal / vertical slices**:
  - `cmd/gh-preflight/`: thin composition root only.
  - `internal/domain/`: pure ports and immutable value types (zero OS/vendor dependencies).
  - `internal/slices/{describe,prcontract,prcreate,check,issue,dispatch,peers}/`: self-contained CLI feature slices.
  - `internal/adapters/{configloader,gitdiff,githubcli,stdtools,externalprovider,renderer}/`: concrete adapters implementing domain ports.
- **External provider trust boundary**: repo-local `.preflight.json` providers must fail closed and never execute unless explicitly trusted via user config `trustedRepos` or `--trust-repo-providers`.

## Local Verification

Repository automation checks and language configuration live in
[`automation.json`](automation.json) (verification commands exposed here for
onboarding):

```bash
go vet ./...
go test -race -count=1 ./...
golangci-lint run
```
