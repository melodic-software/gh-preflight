# gh-preflight

Fast, vendor-agnostic [GitHub CLI](https://cli.github.com/) extension for repository, issue, and pull request preflight checks.

## Install

```bash
gh extension install melodic-software/gh-preflight
```

To pin a specific release:

```bash
gh extension install melodic-software/gh-preflight --pin <tag>
```

## Commands

Run `gh preflight --help` and `gh preflight <command> --help` for flags and defaults (`gh preflight check --help` lists check exit codes). Run `gh preflight describe` to inspect a repository's effective PR contract, `automation.json` readiness, and registered built-in and external check providers without spawning subprocesses.

### `gh preflight facts`

Emits `repository-facts.v1` JSON for a remote repository:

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

- `crossRepositoryRead`: whether automated runs may read other repositories (`false` when undeclared).
- `usageAllowance`: whether included usage is left for automated runs:
  - `available`: the repository is public, or the organization variable named by `usageAllowanceSignal` in user config holds its `availableValue`.
  - `exhausted`: that variable holds any other value.
  - `unknown`: the signal is not configured, not shared with the repository, or not readable (reason goes to `stderr`, exit `0`).
- `changesAllowed`: whether the repository's policy lets `--capability` push a branch and open a pull request (`true` when enabled and `allowedEffects` includes both; `false` when disabled or either effect is omitted; `null` when `--capability` is omitted or the policy leaves either undeclared). Stage and activity switches are not considered, so the automation can still refuse.

A missing or unreadable repository, or a malformed policy, exits non-zero with no output.

### `gh preflight check`

Run `gh preflight describe` to list built-in and external checks and profiles (add `--json` for file globs). Non-obvious built-in behavior:

- `--changed` stops with exit `2` when the clone has no default branch to compare with, as after `git clone --single-branch`, and `--base` is not given. The message says how to fetch it.
- `--changed --base <ref>` compares with `origin/<ref>` when the clone has only that. When it has neither, the command stops with exit `2`, names the ref, and says how to fetch it.
- `shellcheck` and `shfmt` also inspect extensionless files whose first line names `sh`, `bash`, or `dash`.
- `tombi` reads root configuration files through `stdin` so they cannot exclude themselves.
- For `yamllint`, `tombi`, and `hadolint`, `automation.json` can set `checks.staticAnalysis.tools.<id>.enabled`, `mode`, and `exclude` (entries with `glob`, `reason`, and optional `rule`; braces in `glob` are literal). An explicit `checks.runChecks.<id>` or `<id>Mode` takes precedence. `checks.staticAnalysis.mode` sets the default mode for those checks and `json-syntax` (disable `json-syntax` via `--skip json-syntax` or `disabledChecks` in `.preflight.json`). Advisory findings warn; other findings block locally.
- A check is [`unverified`](GLOSSARY.md#unverified) (exit `3`) when a changed file needs it and its tool is missing, when `actions-lock` needs a GitHub login and there is none, or when an external provider exceeds `timeoutSeconds`. A missing tool that no changed file needs changes nothing. In `--json` output, `ok` is `false` and the check entry has `"status": "unverified"`, `reason`, and `remediation`. `running-service-rules` warns and passes instead when it gets no answer.

### `gh preflight pr create`

Drop-in wrapper around `gh pr create` (passes `--help` through to `gh pr create`). Runs `check --changed --profile=fast` and PR contract validation before invoking `gh pr create`; a finding (exit `1`) or an unverified check (exit `3`) stops it, and so does a clone without a base to compare with (exit `2`). With `--base <branch>`, it compares with `origin/<branch>` when the clone has only that, and stops when the clone has neither; the target branch of the pull request stays `<branch>`. Adds `--scaffold` (prints the repository's contract-compliant PR body skeleton and exits `0` without creating a pull request; combine with `--editor` to open an editor pre-populated with it), `-C <dir>` / `--repo-dir <dir>`, `--trust-repo-providers`, safe stdin buffering for `-F -`, and remote contract loading (skipping local git diff checks) when `-R`/`--repo` targets a different repository than the current checkout.

### `gh preflight issue create`

Validates an issue against the issue body contract, then creates it with its type, labels, fields, relations, and artifacts. `--relates-to` sets GitHub's relation "Relates to", so the text needs no list of related issues:

```bash
gh preflight issue create --type task --title "Add the export" --body-file body.md \
  --relates-to 12,https://github.com/acme/widget/issues/34
```

- **Values:** a number names an issue of the same repository, and a URL one of any repository on the same host. Separate several with commas, or repeat the option.
- **Before creation:** the command looks up the issues of `--blocked-by` and `--relates-to` first. When one cannot be read, it creates nothing.
- **After creation:** when a relation, a field, or an artifact fails, the command still tries the others. It names each failure, prints the `gh api` command that sets a failed relation, and exits with `2`. Do not run it again, because that creates a second issue.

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
  ]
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

With a PR contract policy, `body.requiredSections` decides which sections a pull request needs, and the repository's pull request template adds none. Only `prContract.requiredSections` in the repository's `.preflight.json`, or under `checks` in its `automation.json`, replaces that list. Without a policy, every section of the template is required.

The PR contract policy may set `body.sectionAliases`, for example `{"Fix": ["Changes"]}`: a populated alias heading then satisfies its required section. Each key must be a section in the policy's `requiredSections`, and each alias must not repeat another alias or a declared section.

`body.sectionLines` says what a section holds, line by line:

```json
{
  "body": {
    "requiredSections": ["Summary", "Verification"],
    "sectionLines": {
      "Verification": [
        { "description": "One proof for each acceptance criterion." },
        { "label": "Not checked", "description": "What, and why.", "missing": "Nothing" }
      ]
    }
  }
}
```

- **Keys:** each key must be a section in the policy's `requiredSections` or `optionalSections`.
- **`label`:** plain text. In the body, the line starts with it in bold, as in `**Not checked:**`. An entry without a label describes the text before the first label.
- **`missing`:** the word to write when the fact is missing. It counts as content.

The issue body contract (`issueBodyContract`) takes the same entries as `lines` of a section, where `label` is required. A section without `lines` may have `missing` itself.

- **Empty text:** `pr`, `pr create` and `issue` refuse a section or a labeled line of the contract that is present without visible content, such as one that holds only a comment. The content of a line ends at the next label or heading.
- **Scaffold:** with `sectionLines`, `pr scaffold` also prints the optional sections.

When `nonClosingMarkers` and `noIssueMarkers` are both empty lists, a pull request needs no issue link, and the scaffold puts the closing keyword after the last section. An absent list keeps its default.

`refusedWords`, at the top level of the policy, lists the words that are no content:

```json
{ "refusedWords": ["N/A", "TBD"] }
```

- **Refusal:** `pr`, `pr create` and `issue` treat a section or a labeled line of the contract as empty when its whole content is one of these words. Upper and lower case, and Markdown emphasis, punctuation and symbols around the word, make no difference. A word inside a sentence is content, and so is the word of `missing`.
- **Issues:** the list applies to them too. The issue body contract has no list of its own.
- **No list:** without `refusedWords`, no word is refused.

The policy may also set `evidence`, which says where images, videos, reports and long logs belong:

```json
{
  "evidence": {
    "guidance": "Evidence belongs in {place}: `{command}`.",
    "exampleGuidance": "Put an example in a fenced code block.",
    "places": {
      "pullRequest": { "section": "Verification", "place": "a pull request artifact", "command": "gh pr-artifact publish <number> evidence.md" },
      "issue": { "place": "an issue artifact", "command": "gh issue artifact create <number> evidence.md" }
    },
    "wrongPlaces": [
      { "rule": "A release is not storage.", "patterns": ["https://github\\.com/{repository}/releases/download/\\S+"] }
    ]
  }
}
```

- **Guidance:** each `{name}` in `guidance` is replaced by that value of the place. `pr scaffold` and `pr create --scaffold` show the result in the `section` of `pullRequest`.
- **Refusal:** `pr`, `pr create` and `issue` stop with exit `1` when a line of the body matches a pattern, and name the right place. When a pattern has a group, the first one is the text to show. Fenced code blocks, HTML comments and inline code with spaces, such as commands, are not checked.
- **`{repository}`** in a pattern stands for the repository that the body is for: `-R`, else the `origin` remote, else, for `pr`, `GITHUB_REPOSITORY`. When it is unknown, the pattern is skipped.
- **Attached files:** `pr create` accepts the path of a file that the same command attaches with `--attach`, because `gh` replaces it with the uploaded file.

**Wire protocol:**

- Matched repo-relative file paths are passed on newline-delimited `stdin`. With `--changed`, they include untracked files that Git does not ignore. `git diff <base>` and a plain `git ls-files` leave those out, so a provider that lists files itself that way passes a new file without checking it.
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
