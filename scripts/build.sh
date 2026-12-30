#!/usr/bin/env bash

set -Eeuo pipefail

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
readonly SCRIPT_DIR
REPO_ROOT=$(cd "${SCRIPT_DIR}/.." && pwd)
readonly REPO_ROOT

source_commit=${XRAYCTL_BUILD_COMMIT:-$(git -C "$REPO_ROOT" rev-parse --short=12 HEAD 2>/dev/null || printf unknown)}
readonly LDFLAGS="-s -w -X github.com/QiuXiaoye1112/xrayctl/internal/config.Commit=${source_commit}"
mkdir -p "$REPO_ROOT/dist"
out=xrayctl
if [[ ${1-} == --release ]]; then out=xrayctl-linux-amd64; fi
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS" -o "$REPO_ROOT/dist/$out" "$REPO_ROOT/cmd/xrayctl"
if [[ ${1-} == --release ]]; then
  (cd "$REPO_ROOT/dist" && sha256sum "$out" > SHA256SUMS)
fi
