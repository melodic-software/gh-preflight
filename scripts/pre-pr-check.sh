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

if command -v go >/dev/null 2>&1; then
  go vet ./...
  go test -count=1 ./...
else
  echo "SKIP: go not on PATH; go vet and go test skipped (CI runs them)" >&2
fi
