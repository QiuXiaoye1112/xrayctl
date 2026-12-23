#!/usr/bin/env bash
set -Eeuo pipefail
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
work=$(mktemp -d)
export XRAYCTL_TESTING=1 XRAYCTL_CONFIG_DIR="$work" XRAYCTL_XRAY_BIN="$work/xray"
export XRAYCTL_LOCK_FILE="$work/lock" XRAYCTL_TRAFFIC_FILE="$work/traffic.json"
source "$root/xrayctl.sh"
trap 'rm -rf "$work"' EXIT
trap - ERR
scoped_core_supported || exit 0
printf '{"inbounds":[],"outbounds":[{"protocol":"freedom"}]}' >"$CONFIG_FILE"
rm -f "$XRAY_BIN"
printf '#!/bin/sh\necho original\n' >"$XRAY_BIN"
chmod 755 "$XRAY_BIN"
service_is_active() { [[ $running == yes ]]; }
restart_service() {
  "$XRAY_BIN" version >>"$work/events"
  if [[ $fail == yes ]] && traffic_scoped_accounts; then return 1; fi
  return 0
}
running=yes fail=yes
curl() {
  if [[ -n ${XRAYCTL_TEST_CORE:-} ]]; then cp "$XRAYCTL_TEST_CORE" "${!#}"
  else command curl "$@"; fi
}
(scoped_core_upgrade update) && exit 1
[[ $("$XRAY_BIN" version) == original ]]
grep -q 'xctl-scoped-v1' "$work/events"
grep -q original "$work/events"
fail=no
scoped_core_upgrade update
traffic_scoped_accounts
scoped_core_matches "$XRAY_BIN"
: >"$work/events"
scoped_core_upgrade update
[[ ! -s $work/events ]]
rm -f "$XRAY_BIN"
printf '#!/bin/sh\necho original\n' >"$XRAY_BIN"
chmod 755 "$XRAY_BIN"
running=no
scoped_core_upgrade update
[[ ! -s $work/events ]]
scoped_core_upgrade install
grep -q xctl-scoped-v1 "$work/events"
rm -f "$XRAY_BIN"
printf '#!/bin/sh\necho original\n' >"$XRAY_BIN"
chmod 755 "$XRAY_BIN"
curl() { printf 'corrupt' >"${!#}"; }
if scoped_core_upgrade update; then exit 1; fi
[[ $("$XRAY_BIN" version) == original ]]
printf 'ok - verified scoped core, rollback, stopped service and repeat updates\n'
