#!/usr/bin/env bash
# Build the Linux amd64 test binary without modifying the installed core.
set -Eeuo pipefail
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
git clone --quiet --depth 1 --branch v26.6.27 https://github.com/XTLS/Xray-core.git "$work/core"
cd "$work/core"
[[ $(git rev-parse HEAD) == 45cf2898ab12e97a55dd8f1f3d78d903340bdc9e ]]
git apply "$root/patches/xr-account.patch" "$root/patches/local-fallback.patch"
mkdir -p "$root/dist"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -mod=readonly \
  -ldflags '-s -w -X github.com/xtls/xray-core/core.build=flubox-scoped-v1' \
  -o "$root/dist/xray-scoped" ./main
