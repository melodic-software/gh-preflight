#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

sh_list="$(git ls-files '*.sh' '*.bash')"
if [[ -z "$sh_list" ]]; then
  echo "pre-pr-check: git ls-files returned no shell scripts" >&2
  exit 1
fi
mapfile -t sh_files <<<"$sh_list"
for f in "${sh_files[@]}"; do
  [[ -f "$f" ]] && bash -n "$f"
done

script_list="$(git ls-files 'scripts/*.sh')"
if [[ -n "$script_list" ]]; then
  mapfile -t repo_scripts <<<"$script_list"
  for f in "${repo_scripts[@]}"; do
    if [[ -f "$f" && ! -x "$f" ]]; then
      echo "pre-pr-check: $f is not executable" >&2
      exit 1
    fi
  done
fi

json_list="$(git ls-files '*.json')"
if [[ -n "$json_list" ]]; then
  mapfile -t json_files <<<"$json_list"
  if command -v python3 >/dev/null 2>&1; then
    python3 -c '
import json, sys
for path in sys.argv[1:]:
    with open(path, encoding="utf-8") as fh:
        json.load(fh)
' "${json_files[@]}"
  elif command -v node >/dev/null 2>&1; then
    node -e '
const fs = require("node:fs");
for (const path of process.argv.slice(1)) {
  JSON.parse(fs.readFileSync(path, "utf8"));
}
' "${json_files[@]}"
  else
    echo "SKIP: neither python3 nor node on PATH; JSON validation skipped (CI runs it)" >&2
  fi
fi

run_suite_here() {
  go vet ./...
  go test -count=1 ./...
}

run_suite_in_cloud() {
  local branch pushed run
  branch="$(git symbolic-ref --quiet --short HEAD)" || {
    echo "pre-pr-check: no branch is checked out; check out the branch to test" >&2
    return 1
  }
  pushed="$(git ls-remote origin "refs/heads/$branch" | cut -f1)"
  if [[ -n "$(git status --porcelain)" || "$pushed" != "$(git rev-parse HEAD)" ]]; then
    echo "pre-pr-check: GitHub Actions tests the pushed commit; commit and push $branch, then run this again" >&2
    return 1
  fi
  run="$(gh workflow run pr-require-checks.yml --ref "$branch" | grep -oE '[0-9]+$')"
  echo "pre-pr-check: the tests run in GitHub Actions, run $run"
  if ! gh run watch "$run" --exit-status --interval 10 >/dev/null; then
    gh run view "$run" --log-failed >&2
    return 1
  fi
}

if [[ "${GITHUB_ACTIONS:-}" == true ]]; then
  run_suite_here
else
  run_suite_in_cloud
fi
