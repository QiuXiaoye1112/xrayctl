#!/usr/bin/env bash
# Build the Linux amd64 test binary without modifying the installed core.
set -Eeuo pipefail
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
git clone --quiet --depth 1 --branch v26.12.22 https://github.com/XTLS/Xray-core.git "$work/core"
cd "$work/core"
[[ $(git rev-parse HEAD) == cb0b20ee851d7fd68a903756b0c6ae3cd6486349 ]]
git apply "$root/patches/xr-account.patch"
mkdir -p "$root/dist"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -mod=readonly \
  -ldflags '-s -w -X github.com/xtls/xray-core/core.build=xctl-scoped-v1' \
  -o "$root/dist/xray-scoped" ./main
