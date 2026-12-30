#!/usr/bin/env bash
set -Eeuo pipefail
cd "$(dirname "$0")/../.."
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
export XRAYCTL_TESTING=1 XRAYCTL_CONFIG_DIR="$root/config" XRAYCTL_TRAFFIC_FILE="$root/traffic.json"
export XRAYCTL_CERT_DIR="$root/certs" XRAYCTL_LOG_DIR="$root/log" XRAYCTL_BACKUP_DIR="$root/backups"
export XRAYCTL_LOCK_FILE="$root/lock" XRAYCTL_META_FILE="$root/meta.json" XRAYCTL_TMP_DIR="$root/tmp"
export XRAYCTL_XRAY_BIN="$root/missing-xray" XRAYCTL_TRAFFIC_NOW="2026-11-18 12:00:00"
source ./xrayctl.sh
trap 'rm -rf "$root"' EXIT
write_default_config
traffic_init_file

traffic_timer_install() { : >"$root/timer"; }
nft() {
  printf '%s\n' "$*" >>"$root/nft"
  if [[ $1 == -j ]]; then cat "$root/table"; fi
}
iptables() { : >"$root/iptables"; return 1; }
ip6tables() { iptables "$@"; }
traffic_runtime_ensure
traffic_collect
[[ -f $root/timer && ! -e $root/nft && ! -e $root/iptables ]]
jq -e '.enabled and .backend==null and .totals==null' "$TRAFFIC_FILE" >/dev/null

# Upgrading keeps quota usage and never removes unrelated firewall rules.
jq '.backend="nft" | .inbounds.a.users.b.limit={enabled:true,usedBytes:42,quotaBytes:99}' "$TRAFFIC_FILE" >"$root/legacy"
traffic_write_file "$root/legacy"
printf '%s\n' '{"nftables":[{"rule":{"comment":"other"}}]}' >"$root/table"
traffic_runtime_ensure
if grep -q delete "$root/nft"; then exit 1; fi
[[ $(traffic_recorded_backend) == nft ]]
printf '%s\n' '{"nftables":[{"rule":{"comment":"xrayctl-traffic:count:a"}}]}' >"$root/table"
traffic_runtime_ensure
traffic_runtime_ensure
[[ $(grep -c delete "$root/nft") == 1 ]]
jq -e '.backend==null and .inbounds.a.users.b.limit=={enabled:true,usedBytes:42,quotaBytes:99}' "$TRAFFIC_FILE" >/dev/null
printf 'ok - user quotas start without a firewall and preserve legacy usage\n'
