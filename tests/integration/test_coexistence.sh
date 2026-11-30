#!/usr/bin/env bash

set -Eeuo pipefail

readonly TEST_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
readonly REPO_ROOT=$(cd "${TEST_DIR}/../.." && pwd)
readonly TEST_ROOT=$(mktemp -d "${TMPDIR:-/tmp}/xrayctl-coexistence.XXXXXX")
trap 'rm -rf "$TEST_ROOT"' EXIT

export XRAYCTL_CONFIG_DIR="${TEST_ROOT}/xray"
export XRAYCTL_CONFIG_FILE="${XRAYCTL_CONFIG_DIR}/config.json"
export XRAYCTL_META_FILE="${XRAYCTL_CONFIG_DIR}/meta.json"
export XRAYCTL_BBR_CONFIG="${TEST_ROOT}/99-xrayctl-bbr.conf"
export XRAYCTL_SBCTL_BBR_CONFIG="${TEST_ROOT}/99-sbctl-bbr.conf"
export XRAYCTL_CERTBOT_VENV="${TEST_ROOT}/certbot-venv"
export XRAYCTL_CERTBOT_CONFIG_DIR="${TEST_ROOT}/certbot-config"
export XRAYCTL_CERTBOT_SHARED_LOCK="${TEST_ROOT}/certbot.lock"
export XRAYCTL_CERTBOT_SHARED_LOCK_WAIT=0

mkdir -p "$XRAYCTL_CONFIG_DIR"
cat >"$XRAYCTL_CONFIG_FILE" <<'JSON'
{"inbounds":[{"tag":"existing","port":10000,"protocol":"socks"}],"outbounds":[],"routing":{"rules":[]}}
JSON

# shellcheck source=../helpers/assert.sh
source "${REPO_ROOT}/tests/helpers/assert.sh"
# shellcheck source=../../xrayctl.sh
source "${REPO_ROOT}/xrayctl.sh"
trap - ERR
trap 'rm -rf "$TEST_ROOT"' EXIT

random_file="$TEST_ROOT/random-values"
printf '%s\n' 0000 0001 4e20 >"$random_file"
random_hex() {
  local value
  IFS= read -r value <"$random_file"
  tail -n +2 "$random_file" >"$random_file.next"
  mv "$random_file.next" "$random_file"
  printf '%s' "$value"
}
port_in_use_os() { [[ $1 == 10001 ]]; }
automatic_port=""
suggest_available_port automatic_port
assert_eq 50001 "$automatic_port" "automatic port did not skip own/listening ports"
((automatic_port < 30000 || automatic_port > 50000)) || fail 'automatic port entered the default HY2 hopping range'

prompt_values=(10000 10001 10002)
prompt_index=0
prompt_value() {
  printf -v "$1" '%s' "${prompt_values[$prompt_index]}"
  ((prompt_index+=1)) || true
}
selected=""
prompt_port selected 10000
assert_eq 10002 "$selected" "prompt did not reject own/listening ports"

touch "$SBCTL_BBR_CONFIG"
assert_eq sbctl "$(bbr_manager)" "sbctl BBR ownership was not detected"
touch "$BBR_CONFIG"
assert_eq both "$(bbr_manager)" "duplicate BBR ownership was not detected"
external_bbr="$TEST_ROOT/third-party-bbr.conf"
touch "$external_bbr"
bbr_remove_known_persistence
[[ ! -e $BBR_CONFIG && ! -e $SBCTL_BBR_CONFIG ]] || fail 'known BBR persistence was not removed'
[[ -e $external_bbr ]] || fail 'unrelated BBR persistence was removed'
if declare -f _disable_bbr | grep -Fq '拒绝关闭'; then fail 'global BBR disable is still ownership-gated'; fi

mkdir -p "$CERTBOT_VENV/bin"
cat >"$CERTBOT_BIN" <<'SH'
#!/usr/bin/env bash
[[ ${CERTBOT_STUB_FAIL:-0} != 1 ]]
SH
chmod +x "$CERTBOT_BIN"
certbot_cmd certonly --cert-name example >/dev/null
[[ ! -e $CERTBOT_SHARED_LOCK ]] || fail 'xrayctl left the shared Certbot lock behind'

mkdir "$CERTBOT_SHARED_LOCK"
printf '%s\n' "$$" >"$CERTBOT_SHARED_LOCK/pid"
printf 'sbctl\n' >"$CERTBOT_SHARED_LOCK/tool"
if certbot_cmd certonly --cert-name busy >/dev/null 2>&1; then fail 'xrayctl ignored a live sbctl Certbot lock'; fi
rm -f "$CERTBOT_SHARED_LOCK/pid" "$CERTBOT_SHARED_LOCK/tool"
rmdir "$CERTBOT_SHARED_LOCK"

mkdir "$CERTBOT_SHARED_LOCK"
printf '99999999\n' >"$CERTBOT_SHARED_LOCK/pid"
printf 'sbctl\n' >"$CERTBOT_SHARED_LOCK/tool"
certbot_cmd certonly --cert-name stale >/dev/null
[[ ! -e $CERTBOT_SHARED_LOCK ]] || fail 'xrayctl did not clean a stale shared Certbot lock'

if CERTBOT_STUB_FAIL=1 certbot_cmd certonly --cert-name failed >/dev/null 2>&1; then fail 'Certbot failure was not propagated'; fi
[[ ! -e $CERTBOT_SHARED_LOCK ]] || fail 'xrayctl did not release the lock after Certbot failure'

# A working Certbot can write more help text than fits in a pipe. Reading
# only up to the option name must not make the environment probe fail.
(
  CERTBOT_VENV="$TEST_ROOT/certbot-probe"
  CERTBOT_BIN="$CERTBOT_VENV/bin/certbot"
  CERTBOT_WORK_DIR="$TEST_ROOT/probe-work"
  CERTBOT_LOGS_DIR="$TEST_ROOT/probe-logs"
  pkg_manager() { fail 'working Python environment fell back to a package manager'; }
  meta_resource_register() { :; }
  mkdir -p "$CERTBOT_VENV/bin"
  cat >"$CERTBOT_BIN" <<'SH'
#!/usr/bin/env bash
printf '%s\n' '--ip-address'
awk 'BEGIN { for (i=0; i<12000; i++) print "another Certbot help option" }'
SH
  cat >"$CERTBOT_VENV/bin/python" <<'SH'
#!/usr/bin/env bash
case ${3-} in
  certbot) printf '5.10.0\n';;
  certbot-dns-cloudflare|certbot-nginx) cat "${0%/*}/$3.version";;
  *)
    case $2 in
      'import certbot_dns_cloudflare') [[ -f ${0%/*}/certbot-dns-cloudflare.version ]];;
      'import certbot_nginx') [[ -f ${0%/*}/certbot-nginx.version ]];;
      *) exit 1;;
    esac
    ;;
esac
SH
  cat >"$CERTBOT_VENV/bin/pip" <<'SH'
#!/usr/bin/env bash
case $1 in
  install)
    printf '%s\n' "$@" >>"${0%/*}/pip.log"
    for spec in "$@"; do
      case $spec in
        certbot-dns-cloudflare==*|certbot-nginx==*)
          printf '%s\n' "${spec#*==}" >"${0%/*}/${spec%%==*}.version"
          ;;
      esac
    done
    ;;
  check) : ;;
  *) exit 1 ;;
esac
SH
  chmod +x "$CERTBOT_BIN" "$CERTBOT_VENV/bin/"{python,pip}
  output=$(ensure_certbot_environment 2>&1) || fail "Certbot setup rejected a valid environment: $output"
  [[ ! -e $CERTBOT_VENV/bin/pip.log ]] || fail 'core setup unnecessarily installed plugins'
  ensure_certbot_plugin certbot-dns-cloudflare || fail 'Cloudflare plugin installation was skipped'
  grep -Fxq 'certbot-dns-cloudflare==5.10.0' "$CERTBOT_VENV/bin/pip.log"
  pip_log=$(<"$CERTBOT_VENV/bin/pip.log")
  ensure_certbot_plugin certbot-dns-cloudflare || fail 'working Cloudflare plugin was rejected'
  [[ $(<"$CERTBOT_VENV/bin/pip.log") == "$pip_log" ]] || fail 'working Cloudflare plugin was reinstalled'
  printf '5.9.0\n' >"$CERTBOT_VENV/bin/certbot-dns-cloudflare.version"
  ensure_certbot_plugin certbot-nginx || fail 'nginx plugin repair failed'
  grep -Fxq 'certbot-nginx==5.10.0' "$CERTBOT_VENV/bin/pip.log"
  [[ $(<"$CERTBOT_VENV/bin/certbot-dns-cloudflare.version") == 5.10.0 ]] || fail 'incompatible installed peer plugin was not repaired'
)

# Multiple Certbot accounts must be resolved deterministically. Existing lineage
# ownership takes priority; otherwise an explicit account is required in a
# non-interactive session.
mkdir -p "$CERTBOT_CONFIG_DIR/accounts/acme-v02.api.letsencrypt.org/directory/acct1"
mkdir -p "$CERTBOT_CONFIG_DIR/accounts/acme-v02.api.letsencrypt.org/directory/acct2"
mkdir -p "$CERTBOT_CONFIG_DIR/renewal"
printf '{}\n' >"$CERTBOT_CONFIG_DIR/accounts/acme-v02.api.letsencrypt.org/directory/acct1/regr.json"
printf '{}\n' >"$CERTBOT_CONFIG_DIR/accounts/acme-v02.api.letsencrypt.org/directory/acct2/regr.json"
printf 'account = acct1\n' >"$CERTBOT_CONFIG_DIR/renewal/existing.example.conf"
selected_account=""
select_certbot_account selected_account existing.example
assert_eq acct1 "$selected_account" 'lineage account was not preferred'
assert_failure select_certbot_account selected_account new.example
XRAYCTL_CERTBOT_ACCOUNT=acct2
select_certbot_account selected_account new.example
assert_eq acct2 "$selected_account" 'explicit Certbot account was not selected'

certbot_args="$TEST_ROOT/certbot-args"
certbot_cmd() { printf '%s\n' "$@" >"$certbot_args"; }
certbot_issue_cmd new.example certonly --cert-name new.example
awk 'previous=="--account" && $0=="acct2" {found=1} {previous=$0} END {exit !found}' "$certbot_args" \
  || fail 'selected Certbot account was not forwarded to issuance'

# Listener detection must distinguish a real IPv6 wildcard listener from a free
# port even when process details are hidden from the current user.
command_exists() { [[ $1 == ss ]]; }
ss() { printf 'LISTEN 0 4096 [::]:80 [::]:*\n'; }
assert_eq other "$(detect_port80_owner)" 'IPv6 port 80 listener was treated as free'

printf 'ok - xrayctl checks active ports and coordinates BBR and Certbot operations\n'
