#!/usr/bin/env bash
set -Eeuo pipefail
cd "$(dirname "$0")/../.."
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
export XRAYCTL_TESTING=1 XRAYCTL_CONFIG_DIR="$root/config" XRAYCTL_TRAFFIC_FILE="$root/traffic.json"
export XRAYCTL_META_FILE="$root/meta.json" XRAYCTL_LOCK_FILE="$root/lock" XRAYCTL_TMP_DIR="$root/tmp"
export XRAYCTL_XRAY_BIN=/usr/local/bin/xray XRAYCTL_TRAFFIC_NOW='2026-11-18 12:00:00'
source ./tests/helpers/assert.sh
source ./xrayctl.sh
trap - ERR
trap 'rm -rf "$root"' EXIT

mkdir -p "$CONFIG_DIR"
cat >"$CONFIG_FILE" <<'JSON'
{"inbounds":[
  {"tag":"v4","listen":"192.0.2.10","port":443,"protocol":"vless","settings":{"clients":[]}},
  {"tag":"v6","listen":"2001:db8::10","port":443,"protocol":"vless","settings":{"clients":[]}}
],"outbounds":[]}
JSON
assert_failure port_in_config 443 v6 2001:db8::10 tcp
assert_failure port_in_config 443 v4 192.0.2.10 tcp
if ! port_in_config 443 '' 2001:0db8:0:0:0:0:0:10 tcp; then fail "IPv6 alias missed a duplicate"; fi
if ! port_in_config 443 '' :: tcp; then fail "wildcard must conflict with existing TCP sockets"; fi
assert_failure port_in_config 443 '' 192.0.2.10 udp

# Exercise the real interactive validator against a live socket on the other IP.
original_prompt_value=$(declare -f prompt_value)
prompt_value() { printf -v "$1" '%s' 443; }
ss() { printf '%s\n' "$live_sockets"; }
live_sockets='tcp LISTEN 0 100 192.0.2.10:443 0.0.0.0:* users:(("xray",pid=10,fd=8))'
assert_failure port_in_use_os 443 2001:db8::10 tcp
selected_port=""
prompt_port selected_port 443 v6 2001:db8::10 tcp
assert_eq 443 "$selected_port" "same-port edit should accept an address on the other family"
eval "$original_prompt_value"
if ! port_in_use_os 443 192.0.2.10 tcp; then fail "existing TCP socket was missed"; fi
service_is_active() { return 0; }
assert_failure port_in_use_os 443 192.0.2.10 tcp v4
live_sockets='tcp LISTEN 0 100 *:443 *:* users:(("xray",pid=10,fd=8)) v6only:0'
if ! port_in_use_os 443 2001:db8::10 tcp; then fail "dual-stack socket was missed"; fi

ensure_system_context() { :; }
setup_runtime_access() { :; }
RUNTIME_OWNER=$(id -un)
RUNTIME_GROUP=$(id -gn)
XRAY_BIN="$root/missing/xray"
detect_local_ips() { printf '%s\t%s\teth0\n' IPv4 192.0.2.11 IPv4 192.0.2.12 IPv6 2001:db8::10; }
live_sockets=""
jq -n '{schema:4,inbounds:{v4:{host:"192.0.2.10"}},
  migrations:{legacyCertScanV1:true,legacyCertbotSymlinkV1:true}}' >"$META_FILE"
restart_service() { :; }

modify_inbound_client_address v4 <<<$'1\n1' >/dev/null
assert_eq 443 "$(inbound_effective_port v4)" "switching the listener changed the port"
assert_eq 192.0.2.11 "$(public_host_for_tag v4)" "switching the listener lost the share address"
modify_inbound_port v4 <<<'8443' >/dev/null
assert_eq 8443 "$(inbound_effective_port v4)" "port-only edit failed"
pass "shared-port listener edits work without firewall counters"
