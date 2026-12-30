#!/usr/bin/env bash

set -Eeuo pipefail

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
readonly SCRIPT_DIR
REPO_ROOT=$(cd "${SCRIPT_DIR}/.." && pwd)
readonly REPO_ROOT

source_commit=${XRAYCTL_BUILD_COMMIT:-$(git -C "$REPO_ROOT" rev-parse --short=12 HEAD 2>/dev/null || printf unknown)}
readonly LDFLAGS="-s -w -X github.com/QiuXiaoye1112/xrayctl/internal/config.Commit=${source_commit}"
mkdir -p "${REPO_ROOT}/dist"

build_target() {
  local goos=$1 goarch=$2 goarm=$3 out=$4
  if [[ -n $goarm ]]; then
    CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" GOARM="$goarm" \
      go build -trimpath -ldflags "$LDFLAGS" -o "$out" "${REPO_ROOT}/cmd/xrayctl"
  else
    CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
      go build -trimpath -ldflags "$LDFLAGS" -o "$out" "${REPO_ROOT}/cmd/xrayctl"
  fi
  printf 'built %s (commit %s)\n' "$out" "$source_commit"
}

if [[ ${1-} == --release ]]; then
  build_target linux amd64 "" "${REPO_ROOT}/dist/xrayctl-linux-amd64"
  build_target linux arm64 "" "${REPO_ROOT}/dist/xrayctl-linux-arm64"
  build_target linux arm 7 "${REPO_ROOT}/dist/xrayctl-linux-armv7"
  (
    cd "${REPO_ROOT}/dist"
    sha256sum xrayctl-linux-amd64 xrayctl-linux-arm64 xrayctl-linux-armv7 >SHA256SUMS
  )
  printf 'wrote %s/dist/SHA256SUMS\n' "$REPO_ROOT"
else
  build_target linux "$(go env GOARCH)" "" "${REPO_ROOT}/dist/xrayctl"
fi
