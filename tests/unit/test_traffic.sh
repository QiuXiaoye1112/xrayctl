#!/usr/bin/env bash
set -Eeuo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
cd "$ROOT"

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

XRAYCTL_TESTING=1 \
XRAYCTL_TRAFFIC_NOW='2026-08-24 12:00:00' \
XRAYCTL_CONFIG_DIR="$TMP/cfg" \
XRAYCTL_CONFIG_FILE="$TMP/cfg/config.json" \
XRAYCTL_META_FILE="$TMP/meta.json" \
XRAYCTL_TRAFFIC_FILE="$TMP/traffic.json" \
XRAYCTL_CERT_DIR="$TMP/cfg/certs" \
XRAYCTL_LOG_DIR="$TMP/log" \
XRAYCTL_BACKUP_DIR="$TMP/backups" \
XRAYCTL_LOCK_FILE="$TMP/lock" \
bash <<'BASH'
set -Eeuo pipefail
source ./xrayctl.sh

write_default_config
candidate=$(temp_file)
jq '.inbounds=[
  {"protocol":"vless","tag":"vless","listen":"0.0.0.0","port":17225,"settings":{"clients":[]}},
  {"protocol":"socks","tag":"socks","listen":"0.0.0.0","port":5000,"settings":{"accounts":[]}},
  {"protocol":"http","tag":"http","listen":"0.0.0.0","port":24443,"settings":{"accounts":[]}}
]' "$CONFIG_FILE" >"$candidate"
mv -f "$candidate" "$CONFIG_FILE"
traffic_init_file
jq -e '.enabled==true' "$TRAFFIC_FILE" >/dev/null

[[ $(traffic_limit_next_timestamp '2026-08-07 18:00:00' 7 '18:00:00') == '2026-09-07 18:00:00' ]]
[[ $(traffic_limit_next_timestamp '2026-01-31 18:00:00' 31 '18:00:00') == '2026-02-28 18:00:00' ]]
[[ $(traffic_limit_next_timestamp '2026-02-28 18:00:00' 31 '18:00:00') == '2026-03-31 18:00:00' ]]
[[ $(traffic_limit_first_cycle_end '2026-08-10 12:00:00' 15 '12:34:56') == '2026-08-15 12:34:56' ]]
[[ $(traffic_limit_first_cycle_end '2026-08-20 12:00:00' 15 '12:34:56') == '2026-09-15 12:34:56' ]]
[[ $(traffic_limit_first_cycle_end '2026-01-20 12:00:00' 31 '12:34:56') == '2026-01-31 12:34:56' ]]
traffic_iso_compare '2026-01-31 12:34:56' gt '2026-01-20 12:00:00'
traffic_iso_compare 2026-08-24 ge 2026-08-24
! traffic_iso_compare 2026-08-23 ge 2026-08-24
traffic_validate_date 2024-02-29
! traffic_validate_date 2025-02-29
! traffic_validate_date 2026-13-01
traffic_validate_timestamp '2026-08-07 18:00:00'
! traffic_validate_timestamp '2026-08-07 24:00:00'

# Backups include the retained traffic file and restore it atomically with the
# rest of xrayctl state.
jq -e '.enabled==true' "$TRAFFIC_FILE" >/dev/null
traffic_disable >/dev/null
jq -e '.enabled==true' "$TRAFFIC_FILE" >/dev/null
traffic_collect() { :; }
traffic_timer_install() { :; }
traffic_runtime_stop() { :; }
archive="${TRAFFIC_FILE%/*}/traffic-backup.tar.gz"
require_root() { :; }
ensure_runtime_dependencies() { :; }
jq '.inbounds.vless.users.alice.limit={enabled:true,quotaBytes:500,usedBytes:42}' "$TRAFFIC_FILE" >"$candidate"
mv "$candidate" "$TRAFFIC_FILE"
backup_all "$archive" >/dev/null
tmp=$(temp_file)
jq '.inbounds.vless.users.alice.limit.usedBytes=1' "$TRAFFIC_FILE" >"$tmp"
install -m 600 "$tmp" "$TRAFFIC_FILE"; rm -f "$tmp"
confirm() { return 0; }
restart_service() { return 0; }
validate_candidate() { return 0; }
setup_certificate_access() { mkdir -p "$CERT_DIR"; }
setup_runtime_access() { :; }
restore_backup "$archive" >/dev/null
jq -e '.inbounds.vless.users.alice.limit.usedBytes==42' "$TRAFFIC_FILE" >/dev/null

# Runtime setup automatically migrates stopped installations and installs the
# user collector timer without a separate user toggle.
printf '%s\n' '{"schema":1,"enabled":false,"backend":"","lastCollectedAt":"","period":{"day":1,"time":"00:00:00"},"periodsSeeded":false,"inbounds":{}}' >"$TRAFFIC_FILE"
traffic_timer_install() { : >"${TRAFFIC_FILE}.timer-installed"; }
traffic_collect() { : >"${TRAFFIC_FILE}.collected"; }
traffic_runtime_ensure
jq -e '.enabled==true' "$TRAFFIC_FILE" >/dev/null
[[ -f ${TRAFFIC_FILE}.timer-installed && ! -e ${TRAFFIC_FILE}.collected ]]
BASH


# The systemd timer is installed as a one-minute user collector.
mkdir -p "$TMP/runtime/bin" "$TMP/runtime/systemd" "$TMP/runtime/cfg"
printf '#!/usr/bin/env bash\nexit 0\n' >"$TMP/runtime/bin/xrayctl"
chmod 755 "$TMP/runtime/bin/xrayctl"
XRAYCTL_TESTING=1 \
XRAYCTL_CONFIG_DIR="$TMP/runtime/cfg" \
XRAYCTL_CONFIG_FILE="$TMP/runtime/cfg/config.json" \
XRAYCTL_META_FILE="$TMP/runtime/meta.json" \
XRAYCTL_TRAFFIC_FILE="$TMP/runtime/traffic.json" \
XRAYCTL_CERT_DIR="$TMP/runtime/cfg/certs" \
XRAYCTL_LOG_DIR="$TMP/runtime/log" \
XRAYCTL_LOCK_FILE="$TMP/runtime/lock" \
XRAYCTL_SYSTEMD_UNIT_DIR="$TMP/runtime/systemd" \
XRAYCTL_COMMAND_PATH="$TMP/runtime/bin/xrayctl" \
XRAYCTL_SYMLINK_PATH="$TMP/runtime/bin/xrayctl-link" \
CASE_DIR="$TMP/runtime" \
bash <<'BASH_RUNTIME'
set -Eeuo pipefail
source ./xrayctl.sh
write_default_config
platform_init_system() { printf systemd; }
systemctl() { local IFS=' '; printf '%s\n' "$*" >>"$CASE_DIR/systemctl-calls"; }
traffic_timer_install
grep -Fxq 'OnUnitInactiveSec=1min' "$TRAFFIC_SYSTEMD_TIMER"
grep -Fxq 'NoNewPrivileges=true' "$TRAFFIC_SYSTEMD_SERVICE"
grep -Fxq 'ProtectSystem=strict' "$TRAFFIC_SYSTEMD_SERVICE"
grep -Fxq "ExecStart=$QUICK_COMMAND internal-traffic-collect" "$TRAFFIC_SYSTEMD_SERVICE"
[[ $(jq -r '.managedResources.trafficService' "$META_FILE") == "$TRAFFIC_SYSTEMD_SERVICE" ]]
[[ $(jq -r '.managedResources.trafficTimer' "$META_FILE") == "$TRAFFIC_SYSTEMD_TIMER" ]]
traffic_timer_remove
[[ ! -e $TRAFFIC_SYSTEMD_SERVICE && ! -e $TRAFFIC_SYSTEMD_TIMER ]]
BASH_RUNTIME

# Returning from the user-quota menu is a successful navigation action.
XRAYCTL_TESTING=1 bash <<'BASH_MENU_RETURN'
set -Eeuo pipefail
source ./xrayctl.sh
clear_screen() { :; }
traffic_is_enabled() { return 0; }
traffic_collect() { :; }
traffic_users_show() { :; }
traffic_user_menu() { :; }
traffic_limit_menu <<<"0" >/dev/null
BASH_MENU_RETURN

# Sandbox write paths include actual file logs and distinct management locks.
mkdir -p "$TMP/sandbox"
# Existing directories are resolved physically when building ReadWritePaths.
sandbox_dir=$(cd "$TMP/sandbox" && pwd -P)
CASE_DIR="$sandbox_dir" XRAYCTL_TESTING=1 \
XRAYCTL_CONFIG_FILE="$sandbox_dir/config.json" \
XRAYCTL_LOG_DIR="$sandbox_dir/managed logs" \
XRAYCTL_LOCK_FILE="$sandbox_dir/manager/lock" \
XRAYCTL_TRAFFIC_LOCK="$sandbox_dir/counters/lock" bash <<'BASH_SANDBOX'
set -Eeuo pipefail
source ./xrayctl.sh
mkdir -p "$LOG_DIR"
jq -n --arg path "$CASE_DIR/custom logs%literal/access.log" '{log:{access:$path,error:"none"}}' >"$CONFIG_FILE"
paths=$(traffic_systemd_write_paths)
[[ $paths != *xtables* ]]
[[ $paths == *"\"$CASE_DIR/custom logs%%literal\""* ]]
[[ $paths == *"\"$CASE_DIR/managed logs\""* ]]
[[ $paths == *"\"$CASE_DIR/manager\""* && $paths == *"\"$CASE_DIR/counters\""* ]]
rmdir "$LOG_DIR"
paths=$(traffic_systemd_write_paths)
[[ $paths == *"\"-$LOG_DIR\""* ]]
LOG_DIR="$CASE_DIR/unused logs%literal"
paths=$(traffic_systemd_write_paths)
[[ $paths == *"\"-$CASE_DIR/unused logs%%literal\""* ]]
printf '%s\n' '{"log":{"access":"/access.log"}}' >"$CONFIG_FILE"
if traffic_systemd_write_paths >/dev/null 2>&1; then exit 1; fi
jq -n '{log:{access:"/tmp/log\nInjected"}}' >"$CONFIG_FILE"
if traffic_systemd_write_paths >/dev/null 2>&1; then exit 1; fi
# Editing configured log destinations refreshes only the manager-owned unit.
TRAFFIC_SYSTEMD_SERVICE="$CASE_DIR/collector.service"
META_FILE="$CASE_DIR/meta.json"
jq -n --arg unit "$TRAFFIC_SYSTEMD_SERVICE" '{managedResources:{trafficService:$unit}}' >"$META_FILE"
printf '[Service]\nReadWritePaths=/old\n' >"$TRAFFIC_SYSTEMD_SERVICE"
printf '%s\n' '{"log":{"access":"/var/log/new-xray/access.log"}}' >"$CONFIG_FILE"
platform_init_system() { printf systemd; }
calls=0
traffic_timer_install() {
  calls=$((calls+1))
  printf 'ReadWritePaths=%s\n' "$(traffic_systemd_write_paths)" >"$TRAFFIC_SYSTEMD_SERVICE"
}
traffic_systemd_refresh_write_paths
[[ $calls == 1 ]]
traffic_systemd_refresh_write_paths
[[ $calls == 1 ]]
printf '%s\n' '{"log":{"access":"/var/log/moved-xray/access.log"}}' >"$CONFIG_FILE"
traffic_systemd_refresh_write_paths
[[ $calls == 2 ]]
printf 'ok - sandbox paths cover logs and locks, reject unsafe paths, and refresh after log edits\n'
BASH_SANDBOX
