#!/usr/bin/env bash

set -Eeuo pipefail

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
readonly SCRIPT_DIR
REPO_ROOT=$(cd "${SCRIPT_DIR}/.." && pwd)
readonly REPO_ROOT

# CI passes a zero-based shard number. No arguments runs the full local suite.
shard=0
shards=1
if (($#)); then
  if [[ $# != 3 || $1 != --shard || ! $2 =~ ^(0|[1-9][0-9]?)$ || ! $3 =~ ^[1-9][0-9]?$ ]] || (( $2 >= $3 )); then
    printf 'usage: %s [--shard INDEX COUNT] (0 <= INDEX < COUNT <= 99)\n' "$0" >&2
    exit 2
  fi
  shard=$2
  shards=$3
fi

bash_files=()
while IFS= read -r file; do
  bash_files+=("$file")
done < <(
  find "$REPO_ROOT" \
    -path "$REPO_ROOT/.git" -prune -o \
    -type f -name '*.sh' -print | sort
)

for file in "${bash_files[@]}"; do
  bash -n "$file"
done

if [[ -f ${REPO_ROOT}/dist/xrayctl ]]; then
  bash -n "${REPO_ROOT}/dist/xrayctl"
fi

if command -v shellcheck >/dev/null 2>&1; then
  if ((shard == 0)); then
    shellcheck -x \
      "${REPO_ROOT}/dist/xrayctl" \
      "${REPO_ROOT}/xrayctl.sh" \
      "${REPO_ROOT}/install.sh" \
      "${REPO_ROOT}/alpine/install.sh" \
      "${REPO_ROOT}/scripts/build.sh" \
      "${REPO_ROOT}/scripts/lint.sh"
  fi
  test_files=()
  while IFS= read -r file; do test_files+=("$file"); done < <(find "${REPO_ROOT}/tests" -type f -name '*.sh' | sort)
  # Keep source following enabled for every test, including shared helpers.
  selected=()
  for ((i=shard; i<${#test_files[@]}; i+=shards)); do
    selected+=("${test_files[i]}")
  done
  if ((${#selected[@]})); then
    printf 'ShellCheck: %s\n' "${selected[@]#"$REPO_ROOT"/}"
    shellcheck -x -e SC1091,SC2034,SC2155,SC2218,SC2317,SC2329 "${selected[@]}"
  fi
elif [[ ${REQUIRE_SHELLCHECK:-0} == 1 ]]; then
  printf 'shellcheck is required but not installed\n' >&2
  exit 1
else
  printf 'warning: shellcheck is not installed; syntax checks completed\n' >&2
fi

printf 'syntax/lint checks passed (%d shell files)\n' "${#bash_files[@]}"
