# AGENTS.md

Repository guardrails for `gh-preflight` (hexagonal boundaries, `cmd/gh-preflight/` composition-root thinness, and zero org/user/machine/harness hardcoding are enforced by `internal/arch_test.go`; verification commands live in `automation.json`; domain vocabulary lives in [`GLOSSARY.md`](GLOSSARY.md)):

- **External provider trust boundary:** Repo-local `.preflight.json` providers must fail closed and never execute (nor silently disable operator-trusted providers) unless explicitly trusted via user config `trustedRepos`, `--trust-repo-providers`, or `GH_PREFLIGHT_TRUST_REPO_PROVIDERS`.
