#!/usr/bin/env bash
set -euo pipefail

if [[ "${TEST_RESULT:-}" != "success" ]]; then
  echo "Required job 'test' did not succeed (result: ${TEST_RESULT:-unset})"
  exit 1
fi
