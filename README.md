# gh-preflight

Fast, vendor-agnostic [GitHub CLI](https://cli.github.com/) extension for repository and pull request preflight checks.

## Install

```bash
gh extension install melodic-software/gh-preflight
```

To pin a specific release:

```bash
gh extension install melodic-software/gh-preflight --pin v0.1.0
```

## Commands

All commands accept a leading `-C <path>` flag (matching `git -C`) as well as subcommand-level `-C <path>` so scripts and worktree workflows can target a checkout in a single invocation without `cd`:

```bash
gh preflight -C /path/to/worktree describe
gh preflight -C /path/to/worktree check --changed
gh preflight -C /path/to/worktree pr create --title "..." --body-file ...
```

### `gh preflight describe`

Project the effective PR contract, `automation.json` capability/stage/admission/tracking readiness, issue contracts, dispatch bindings, and registered built-in/external check providers without spawning subprocesses:

```bash
gh preflight describe [-C <dir>] [--repo <dir>] [--trust-repo-providers] [--json]
```

### `gh preflight facts`

Print what automated work a remote repository allows, so other tools can decide without knowing where each answer comes from:

```bash
gh preflight facts -R [HOST/]OWNER/REPO [--capability <name>]
```

```json
{
  "schemaVersion": "repository-facts.v1",
  "repository": "acme/widget",
  "visibility": "public",
  "crossRepositoryRead": false,
  "usageAllowance": "available",
  "changesAllowed": true
}
```

- `crossRepositoryRead`: whether automated runs may read other repositories. `false` when undeclared.
- `usageAllowance`: whether included usage is left for automated runs.
  - `available`: the repository is public, or the organization variable named by `usageAllowanceSignal` in user config holds its `availableValue`.
  - `exhausted`: that variable holds any other value.
  - `unknown`: the signal is not configured, not shared with the repository, or not readable. The reason goes to stderr and the exit code stays `0`.
- `changesAllowed`: whether the repository's policy lets the `--capability` push a branch and open a pull request.
  - `true`: the capability is enabled, and its `allowedEffects` include both.
  - `false`: the capability is disabled, or its `allowedEffects` leave either out.
  - `null`: the automation's own default decides, because no `--capability` was given, or the policy does not say whether it is enabled or which `allowedEffects` it has.
  - Stage and activity switches are not considered, so the automation can still refuse.

A missing or unreadable repository, or a malformed policy, exits non-zero with no output.

### `gh preflight pr` & `gh preflight pr scaffold`

Validate a PR title and body locally against the repository PR contract, or generate a contract-compliant Markdown body skeleton:

```bash
gh preflight pr (--title <title> | --title-file <path>) [--body <body> | --body-file <path> | --stdin] [-C <dir>] [--repo <dir>] [--json]
gh preflight pr scaffold [-C <dir>] [--repo <dir>] [--json]
```

Checks include:

- Conventional Commits title format (configurable allowed types, optional/required scope, breaking `!`, and `Revert "..."`).
- Required level-2 (`##`) Markdown sections inferred from the repository PR template (or configured explicitly), with fenced code blocks, indented code blocks, inline backticks, and HTML comments masked in a single pass.
- Issue linkage (`Closes`/`Fixes`/`Resolves` and inflections, non-closing `Refs:`/`Relates to:` markers, or `No linked issue`/`No related issue` escape) plus a clause-bounded negated-closer guard (catches `does not close #12` while allowing `not only closes #12`).

### `gh preflight check`

Run change-scoped or full repository checks in parallel:

```bash
gh preflight check [--changed] [--base <ref>] [--repo <dir>] [--profile fast|full] [--only <ids>] [--skip <ids>] [--jobs <n>] [--trust-repo-providers] [--json]
```

Built-in capability-probed checks ([`unverified`](#gh-preflight-check) when a file needs one whose tool is not on `PATH`):

- `line-endings`: Verifies LF line endings via `git ls-files --eol` (respecting `.gitattributes`).
- `actions-lock`: Verifies `.github/workflows/actions.lock` (when it exists) offline via `gh actions-lock --verify-local`. When the change contains the lockfile, `--verify --no-onboard` also asks GitHub whether its commits are genuine.
- `actionlint`: Lints `.github/workflows/*.{yml,yaml}` with `actionlint`.
- `zizmor`: Runs `zizmor --offline` security audits on GitHub Actions workflow/action/dependabot files.
- `ast-grep`: Runs `ast-grep`/`sg` when the repository defines `sgconfig.yml` or `sgconfig.yaml`.
- `powershell-analyzer`: Runs `pwsh` + `PSScriptAnalyzer` on `*.ps1`/`*.psm1`/`*.psd1` (`full` profile or `--only powershell-analyzer`, because it is too slow for local hooks).
- `typos`: Spell-checks changed files with `typos`, skipping binary files and what the `typos` config excludes.
- `shellcheck`: Lints changed shell scripts with `shellcheck`: `*.sh`, `*.bash`, and files without an extension whose first line names `sh`, `bash` or `dash`.
- `shfmt`: Checks the formatting of the same shell scripts in read-only diff mode with `shfmt` (respecting `.editorconfig`).
- `yamllint` checks `*.yaml` and `*.yml` against [shared rules](#configuration--external-providers-preflightproviderv1).
- `tombi` lints `*.toml` offline. It reads root configuration files through stdin so they cannot exclude themselves.
- `json-syntax` checks that each `*.json` file holds exactly one strict JSON value in valid UTF-8. It needs no external tool.
- `hadolint` checks `Dockerfile`, `Dockerfile.*`, `*.Dockerfile` and `*.dockerfile` against [shared rules](#configuration--external-providers-preflightproviderv1).
- `markdownlint`: Lints changed `*.md` files with `markdownlint-cli2`.
- `editorconfig`: Verifies changed files against `.editorconfig` via `editorconfig-checker`.
- `running-service-rules`: Validates a configuration file with the rules that the service reading it uses now. It is off until `runningServiceRules` is set in the [user config](#configuration--external-providers-preflightproviderv1).

For `yamllint`, `tombi` and `hadolint`, `automation.json` can set `checks.staticAnalysis.tools.<id>.enabled`, `mode` and `exclude` (entries with `glob`, `reason` and an optional `rule`). Braces in `glob` are literal. An explicit `checks.runChecks.<id>` or `<id>Mode` takes precedence. To turn `json-syntax` off, pass `--skip json-syntax` or add it to `disabledChecks` in the repository's `.preflight.json`. `checks.staticAnalysis.mode` sets the default mode for all four checks. Advisory findings are warnings. Other findings block locally. CI handles comparisons with the base branch.

Pass `--jobs <n>` (or set `GH_PREFLIGHT_JOBS`) to configure maximum concurrent checks (precedence: `--jobs` > `GH_PREFLIGHT_JOBS` > bounded default `min(CPU, 6)`, minimum `1`).

Pass `--budget-ms <ms>` (or set `GH_PREFLIGHT_BUDGET_MS`, e.g. `3000` for 3 seconds) to emit an advisory latency diagnostic naming the slowest providers whenever wall-clock runtime exceeds the target budget.

Exit codes: `0` nothing blocks, `1` at least one blocking finding, `2` usage or configuration error, `3` no blocking finding, but a check did not run.

A check is `unverified` when a changed file needs it and its tool is missing, or when an external provider exceeds its `timeoutSeconds`: neither a pass nor a finding. A missing tool that no changed file needs changes nothing. In `--json` output, `ok` is `false`, and that check's entry in `results` has `"status": "unverified"`, a `reason` and a `remediation`. The built-in `running-service-rules` check is different: without an answer it [warns and passes](#configuration--external-providers-preflightproviderv1).

### `gh preflight pr create`

Drop-in wrapper around `gh pr create`:

```bash
gh preflight pr create [-C <dir>] [--scaffold] [gh pr create flags...]
```

Runs `check --changed --profile=fast` and PR contract validation before invoking `gh pr create`. A finding (exit `1`) or an unverified check (exit `3`) stops it. Pass `--scaffold` to emit the repository's contract-compliant PR body skeleton (or combine `--scaffold --editor` to open an interactive editor pre-populated with the scaffold). When `-R`/`--repo` targets a different repository than the current checkout, local git diff checks are skipped and the target repository's contract is loaded remotely instead of applying the current directory's contract. Supports all `gh pr create` flags including `-F -` (buffers stdin safely to a temporary file before forwarding), `-C <dir>`, `--repo-dir <dir>`, and `--help` passthrough.

### `gh preflight issue`

Validate and create contract-compliant GitHub issues and declarative dependency trees:

```bash
gh preflight issue validate [--contract <path>] --type <type> [--title <title>] [--body <text> | --body-file <path|->] [--json]
gh preflight issue create [-R owner/repo] [--contract <path>] --type <type> --title <title> [--body <text> | --body-file <path|->] [--field Name=Value ...] [--parent <number>] [--blocked-by <n1,n2>] [--artifact <name=path> ...] [--dry-run] [--json]
gh preflight issue tree [-R owner/repo] -f <plan.yaml|plan.json> [--contract <path>] [--dry-run] [--json]
```

- Validates plain verb-first titles, required/optional headings, empty answers, and dropdown options against the configured `issueBodyContract` JSON before creating anything.
- `issue create` and `issue tree` create issues with native GitHub Issue Types, link parent sub-issues and `blocked_by` edges, assign organization issue fields, and attach native GitHub Issue Artifacts.
- `issue tree` verifies acyclic `parent` and `blocked_by` DAGs (topological order) and validates every item atomically before creating any issue.

### `gh preflight dispatch`

Validate repository capability/stage policies (`automation.json`) and target `workflow_dispatch` input schemas before invoking `gh workflow run`:

```bash
gh preflight dispatch [-R owner/repo] [--workflow <file>] [--capability <cap>] [--mode readonly|draft-pr|pr] [--hold] [--instructions <text> | --instructions-file <path>] [--issue-artifact <ref>] [--context-repo <owner/repo> ...] [--prefetch-url <url> ...] [--exclude-paths <globs>] [--base-branch <branch>] [--watch] [--watch-timeout <duration>] [--dry-run] [--json]
```

Fails fast locally if the capability or stage is disabled, the listed `allowedEffects` leave out a required one (`branch-push`, `pull-request-write`, or `label` for `--hold`), or requested inputs are unsupported by the target workflow.

### `gh preflight peers`

Inspect local linked worktrees (including external worktree roots), optional configured external workspace probes (`preflight.workspace-probe.v1`), and GitHub peer activity (open PRs, claimed issues, recent non-default branches, and `origin/HEAD` freshness) concurrently:

```bash
gh preflight [-C <dir>] peers [-R owner/repo] [--related owner/repo,...] [--claim-label <label>] [--recent-minutes <n>] [--no-remote] [--no-providers] [--all-repos] [--fail-on-overlap] [--json]
```

- Batches the target repository and up to 9 `--related` (or configured `relatedRepos`) repositories into **one** aliased GitHub GraphQL call (55 connection nodes/repo, no nested label connections; pass `--no-remote` for 0 API points).
- Emits a canonical one-line `Peer overlap: none|FOUND (...)` summary (with `UNVERIFIED: ...` on partial/unreachable probes) and exits `0` by default (pass `--fail-on-overlap` to exit `1` on overlap).

## Configuration & External Providers (`preflight.provider.v1`)

### User Config (`~/.config/gh-preflight/config.json` or `$XDG_CONFIG_HOME/gh-preflight/config.json`)

```json
{
  "trustedRepos": ["/path/to/trusted/repo"],
  "providerManifests": ["/path/to/custom-providers/manifest.json"],
  "prContractPolicy": "/path/to/pr-contract-policy.json",
  "checkPolicies": { "typos": "/path/to/_typos.toml", "zizmor": "/path/to/zizmor.yaml" },
  "issueBodyContract": "/path/to/issue-body-contract.json",
  "issueFieldsContract": "/path/to/issue-fields-contract.json",
  "peerClaimLabel": "session-owned",
  "usageAllowanceSignal": { "variable": "BUILD_BUDGET", "availableValue": "within-plan" },
  "runningServiceRules": {
    "address": "https://service.example/token",
    "file": "service.json",
    "schemaRepository": "owner/rules",
    "schemaPath": "schemas/service.schema.json"
  },
  "relatedRepos": {
    "owner/repo-a": ["owner/repo-b"]
  },
  "workspaceProbeProviders": [
    {
      "id": "fleet-workspaces",
      "summary": "Optional cross-host workspace probe emitting preflight.workspace-probe.v1 JSON",
      "command": ["my-workspace-probe", "workspaces", "--format", "preflight-v1"],
      "timeoutSeconds": 10
    }
  ],
  "dispatchBindings": {
    "code-audit": {
      "provider": "actions",
      "workflow": "run-task.yml",
      "capability": "code-worker",
      "defaultInputs": { "capability": "code-audit" },
      "inputMap": { "instructions": "task_instructions" }
    }
  }
}
```

**One set of rules with the commit hooks:** when [Lefthook](https://lefthook.dev/configuration/remotes/) keeps a checkout of the default branch of the repository that holds a `providerManifests` file, the command reads that file and everything it names from the checkout, so hooks and preflight apply the same version. A checkout of another repository or ref is never used. The named clone stays the fallback, and `gh preflight describe` shows which file is in use. `check` and `pr create` keep that checkout current without a manual step. When they pass, a background process fetches it for the next run. When they fail, they fetch it at once, and if the rules changed they run again and report only the second result. When that fetch fails, they report the first result and say on `stderr` when the rules were last fetched. A repository without such a checkout, and the named clone, are never fetched. Providers get the folder of the configured manifest in `GH_PREFLIGHT_CONFIGURED_PROVIDER_DIR`, for example to find installed packages.

Additional provider manifests can also be passed via `GH_PREFLIGHT_PROVIDERS` (path-list separated by `:` on Unix or `;` on Windows).

`checkPolicies` names, by check ID, the policy file that a built-in check applies to every repository.

- `yamllint` and `hadolint` require shared rules. Set their policy paths explicitly or set `STANDARDS_DIR` to a directory containing `.yamllint.yaml` and `.hadolint.yaml`. If the variable is unset, the checks look in the configured `prContractPolicy` checkout. They never discover policy files in the repository being checked.
- `actionlint`: passed as `actionlint -config-file` when the repository has no `.github/actionlint.yaml` or `.github/actionlint.yml` of its own.
- `powershell-analyzer`: passed as `Invoke-ScriptAnalyzer -Settings` when the repository root has no `PSScriptAnalyzerSettings.psd1` of its own.
- `shellcheck`: passed as `shellcheck --rcfile` (ShellCheck 0.10.0 or later) when the repository root has no `.shellcheckrc` or `shellcheckrc` of its own.
- `editorconfig`: passed as `editorconfig-checker -config` when the repository has no `.editorconfig-checker.json` or `.ecrc` of its own. The repository still needs an `.editorconfig`.
- `markdownlint` uses `markdownlint-cli2 --config` to load a base before repository settings. Without an explicit policy, a repository with a `.markdownlint-cli2.jsonc` overlay inherits the file of the same name at the root of the configured `prContractPolicy` checkout. With a base, `--no-globs` keeps the check scoped to the selected files.
- `zizmor`: a repository's own `.github/zizmor.yaml`, and then its `.github/zizmor-local.yaml`, are laid over it: their values win, and their `ignore` entries are added.
- `typos`: it is passed as [`typos --config`](https://github.com/crate-ci/typos/blob/master/docs/reference.md#sources), which `typos` lays over the repository's own config: the named file's values win, and words and `extend-exclude` entries of both apply.
- User config and provider manifests can set it. A repository's `.preflight.json` cannot.
- If the named file is missing or not valid, the check fails.

`runningServiceRules` lets `check` find settings that a deployed service does not know yet and would refuse. All four keys are required: while one is missing, every command that reads the user config stops and names it. Only the user config can set them, and an untrusted repository cannot disable the check.

- `address`: receives a `POST` without a token or a body. The check ignores the HTTP status, because a refusal is the normal answer. The JSON answer names the rules in use, and the top-level sections of the file that the service does not read:

  ```json
  { "config_contract": { "source_commit": "<full commit of schemaRepository>", "ignored_sections": ["checks"] } }
  ```

- `file`: the file to validate, relative to the repository root. The check runs when `--changed` finds a change in it, and always in the `full` profile.
- `schemaRepository` and `schemaPath`: where the rules are published as a JSON Schema. `gh` reads them at the commit that the service names. A schema can reference others in its own directory.
- An unknown setting or a refused value fails the check. If the service gives no answer in time or names no rules, or if the rules cannot be read, the check warns and passes.

### External Provider Manifest (`preflight.provider.v1`)

```json
{
  "schemaVersion": "preflight.provider.v1",
  "prContractPolicy": "../pr-policy/policy.json",
  "checkPolicies": { "typos": "../typos/_typos.toml", "zizmor": "../zizmor/zizmor.yaml" },
  "providers": [
    {
      "id": "custom-policy",
      "summary": "Repository or organization custom checks",
      "surfaces": ["workflows", "code"],
      "profile": "fast",
      "matchGlobs": [".github/workflows/*.{yml,yaml}"],
      "command": ["node", "${PROVIDER_DIR}/provider.mjs"],
      "checkArgs": ["check", "--repo", "${REPO_ROOT}", "--files-stdin"],
      "timeoutSeconds": 10
    }
  ]
}
```

The PR contract policy may set `body.sectionAliases`, for example `{"Fix": ["Changes"]}`: a populated alias heading then satisfies its required section. Each key must be a section in the policy's `requiredSections`, and each alias must not repeat another alias or a declared section.

**Wire protocol:**

- Matched repo-relative file paths are passed on newline-delimited `stdin`.
- `${PROVIDER_DIR}`, `${REPO_ROOT}`, and `${BASE_REF}` tokens are expanded in `command` and `checkArgs` when executing `gh preflight check` (or `gh preflight pr create`). When a base git ref is resolved, `GH_PREFLIGHT_BASE_REF` is also set in the provider subprocess environment.
- `gh preflight describe` executes **zero subprocesses**; `describeArgs` in manifests is informational/optional metadata for direct provider invocation and is never executed or expanded by `gh preflight describe`.
- Providers write JSON to `stdout`:

  ```json
  {
    "schemaVersion": "preflight.provider.v1",
    "diagnostics": [
      {
        "checkId": "custom-policy",
        "rule": "example-rule",
        "severity": "error",
        "file": ".github/workflows/ci.yml",
        "line": 12,
        "column": 3,
        "message": "Description of the finding",
        "remediation": "How to fix it"
      }
    ]
  }
  ```

- Exit `0`: clean or advisory diagnostics; exit `1`: blocking findings; exit `2` or invalid payload: fail-closed provider error. A provider that is not installed or exceeds `timeoutSeconds` is reported as `unverified`, not as a finding.

**Security boundary:** External providers declared in user config or `GH_PREFLIGHT_PROVIDERS` are trusted. External providers declared inside a repository's `.preflight.json` are **never executed** unless the repository is listed in `trustedRepos`, `--trust-repo-providers` is passed, or `GH_PREFLIGHT_TRUST_REPO_PROVIDERS` is set to a truthy value (`1`, `true`, or `yes`) — honored consistently across `describe`, `check`, and `pr create` (failing closed with a diagnostic explaining why). Untrusted repository `.preflight.json` `disabledChecks` entries also cannot silently disable user-config or `GH_PREFLIGHT_PROVIDERS` providers (failing closed while keeping those providers active).

## Glossary

Repository-local domain vocabulary lives in [`GLOSSARY.md`](GLOSSARY.md).

## License

[MIT](LICENSE)
