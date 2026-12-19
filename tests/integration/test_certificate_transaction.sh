#!/usr/bin/env bash

set -Eeuo pipefail

readonly TEST_ROOT=$(mktemp -d "${TMPDIR:-/tmp}/xrayctl-cert-transaction.XXXXXX")
cleanup() { rm -rf "$TEST_ROOT"; }
trap cleanup EXIT

export XRAYCTL_TESTING=1
export XRAYCTL_CONFIG_DIR="$TEST_ROOT/config"
export XRAYCTL_META_FILE="$TEST_ROOT/meta.json"
export XRAYCTL_CERT_DIR="$TEST_ROOT/certs"
export XRAYCTL_TMP_DIR="$TEST_ROOT/tmp"
export XRAYCTL_RUNTIME_OWNER
XRAYCTL_RUNTIME_OWNER=$(id -un)
export XRAYCTL_RUNTIME_GROUP
XRAYCTL_RUNTIME_GROUP=$(id -gn)

mkdir -p "$XRAYCTL_CONFIG_DIR" "$XRAYCTL_CERT_DIR" "$XRAYCTL_TMP_DIR"
printf '%s\n' '{"schema":4,"inbounds":{},"certificates":{"example.com":{"source":"old"}},"managedResources":{},"migrations":{}}' >"$XRAYCTL_META_FILE"
printf 'old certificate\n' >"$XRAYCTL_CERT_DIR/example.com.crt"
printf 'old key\n' >"$XRAYCTL_CERT_DIR/example.com.key"

readonly REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
grep -Fq 'apk) install_packages python3 py3-pip py3-virtualenv' "$REPO_ROOT/src/certificate.sh"

source "$REPO_ROOT/xrayctl.sh"
trap - ERR

ensure_runtime_dependencies() { :; }
test_http_webroot() (
  local webroot_dir="$TEST_ROOT/www with spaces" expected_id expected_subject_args fixture_version
  mkdir -p "$webroot_dir" "$CERT_DIR"
  ensure_certbot_environment() { touch "$TEST_ROOT/webroot-prepared"; }
  setup_certbot_renewal_timer() { :; }
  detect_port80_owner() { touch "$TEST_ROOT/webroot-port-checked"; printf other; }
  platform_service_stop() { exit 1; }
  service_is_active() { return 1; }
  sync_managed_certificate() { printf -v "$3" '%s' 0; }
  restart_xray_if_certificate_changed() { [[ $1 == 0 ]]; }
  certbot_cmd() {
    local IFS=' '
    case $1 in
      certonly)
        [[ $2 == --webroot && $3 == --webroot-path && $4 == "$webroot_dir" ]] || exit 1
        [[ $* == *"--cert-name $expected_id"* && $* == *"$expected_subject_args" ]] || exit 1
        ;;
      renew)
        [[ $# == 4 && $2 == --cert-name && $3 == "$expected_id" && $4 == --quiet ]] || exit 1
        touch "$TEST_ROOT/webroot-renewed"
        ;;
      *) exit 1;;
    esac
  }

  if issue_certificate webroot.example owner@example.com <<<4; then exit 1; fi
  [[ ! -e $TEST_ROOT/webroot-prepared ]]

  expected_id=webroot.example
  expected_subject_args='-d webroot.example'
  issue_certificate "$expected_id" owner@example.com <<<"$(
    printf '4\nrelative/path\n%s\n' "$webroot_dir"
  )"
  [[ $(meta_cert_get_field "$expected_id" validation) == http-webroot ]]
  [[ $(meta_cert_auto_renew_certs) == "$expected_id" ]]
  renew_managed_certificates
  [[ -f $TEST_ROOT/webroot-renewed ]]
  rm "$TEST_ROOT/webroot-renewed"

  expected_id=$(certificate_identifier_for_subject '2001:db8::1')
  expected_subject_args='--preferred-profile shortlived --ip-address 2001:db8::1'
  issue_certificate '2001:db8::1' owner@example.com <<<"$(printf '2\n%s\n' "$webroot_dir")"
  [[ $(meta_cert_get_field "$expected_id" validation) == http-webroot ]]
  renew_certificate_command "$expected_id"
  [[ -f $TEST_ROOT/webroot-renewed && ! -e $TEST_ROOT/webroot-port-checked ]]

  issue_ip_certificate() { [[ $1 == 192.0.2.1 && $2 == owner@example.com ]]; }
  issue_certificate 192.0.2.1 owner@example.com </dev/null
  [[ $(meta_cert_get_field "$(certificate_identifier_for_subject 192.0.2.1)" validation) == http-standalone ]]

  certbot_distribution_version() { printf '%s' "$fixture_version"; }
  certbot_supports_ip() { :; }
  fixture_version=5.3.0
  if certbot_version_supported; then exit 1; fi
  fixture_version=5.4.0
  certbot_version_supported
)
META_FILE="$TEST_ROOT/webroot-meta.json" CERT_DIR="$TEST_ROOT/webroot-certs" test_http_webroot

validate_certificate_pair_files() { :; }
replace_certificate_pair() {
  printf 'new certificate\n' >"$3"
  printf 'new key\n' >"$4"
  printf -v "$5" '%s' 1
}
meta_cert_set() { return 1; }
if import_certificate example.com ignored.crt ignored.key; then
  printf 'metadata failure unexpectedly succeeded\n' >&2
  exit 1
fi
[[ $(<"$XRAYCTL_CERT_DIR/example.com.crt") == 'old certificate' ]]
[[ $(<"$XRAYCTL_CERT_DIR/example.com.key") == 'old key' ]]
[[ $(jq -r '.certificates["example.com"].source' "$XRAYCTL_META_FILE") == old ]]

snapshot=''
certificate_transaction_snapshot snapshot "$XRAYCTL_CERT_DIR/example.com.crt" "$XRAYCTL_CERT_DIR/example.com.key"
printf 'new key\n' >"$XRAYCTL_CERT_DIR/example.com.key"
certificate_transaction_rollback "$snapshot" "$XRAYCTL_CERT_DIR/example.com.crt" "$XRAYCTL_CERT_DIR/example.com.key"
[[ $(<"$XRAYCTL_CERT_DIR/example.com.crt") == 'old certificate' ]]
[[ $(<"$XRAYCTL_CERT_DIR/example.com.key") == 'old key' ]]
[[ $(jq -r '.certificates["example.com"].source' "$XRAYCTL_META_FILE") == old ]]

rm -f "$XRAYCTL_CERT_DIR/example.com.crt" "$XRAYCTL_CERT_DIR/example.com.key" "$XRAYCTL_META_FILE"
certificate_transaction_snapshot snapshot "$XRAYCTL_CERT_DIR/example.com.crt" "$XRAYCTL_CERT_DIR/example.com.key"
certificate_transaction_rollback "$snapshot" "$XRAYCTL_CERT_DIR/example.com.crt" "$XRAYCTL_CERT_DIR/example.com.key"
[[ ! -e $XRAYCTL_CERT_DIR/example.com.crt ]]
[[ ! -e $XRAYCTL_CERT_DIR/example.com.key ]]
[[ ! -e $XRAYCTL_META_FILE ]]

(
  QUICK_COMMAND=$(type -P true)
  SYSTEMD_UNIT_DIR="$TEST_ROOT/systemd"
  mkdir -p "$SYSTEMD_UNIT_DIR"
  platform_init_system() { printf systemd; }
  meta_resource_register() { :; }
  systemctl() { [[ $1 != daemon-reload ]]; }
  if setup_certbot_renewal_timer; then exit 1; fi
  systemctl() { [[ $1 != enable ]]; }
  if setup_certbot_renewal_timer; then exit 1; fi
  systemctl() { :; }
  setup_certbot_renewal_timer
)

(
  CLOUDFLARE_INI="$TEST_ROOT/letsencrypt/cloudflare.ini"
  choose() { [[ $* == *'Cloudflare DNS 自动验证'* ]] && printf -v "$1" '%s' 1; }
  ensure_certbot_environment() { :; }
  meta_resource_register() { :; }
  issue_domain_cloudflare() { load_cloudflare_credentials && touch "$TEST_ROOT/cloudflare-attempt"; return 1; }
  if issue_certificate example.com owner@example.com <<'INPUT'
owner@example.com
fixture-key
INPUT
  then exit 1; fi
  [[ -e $TEST_ROOT/cloudflare-attempt && $(stat -c %a "$CLOUDFLARE_INI") == 600 ]]
)

(
  certificate_server_names() { printf '%s\n' '*.example.com'; }
  chosen_sni=''
  prompt_certificate_server_name chosen_sni ignored.crt <<'INPUT'
wrong.test
deep.node.example.com
node.EXAMPLE.com
INPUT
  [[ $chosen_sni == node.EXAMPLE.com ]]
)

printf 'ok - certificate transactions restore certificate pairs and metadata\n'

# Empty metadata must yield one numeric zero for the TLS/menu arithmetic.
init_meta
[[ $(certificate_count) == 0 ]]
[[ $(managed_certificate_count) == 0 ]]
[[ $(jq '.certificates | length' "$META_FILE") == 0 ]]
jq '.certificates={"first.example":{},"second.example":{}}' "$META_FILE" >"$TEST_ROOT/count.json"
cp "$TEST_ROOT/count.json" "$META_FILE"
[[ $(certificate_count) == 2 ]]
[[ $(managed_certificate_count) == 2 ]]
printf 'ok - certificate counts handle empty and populated metadata\n'
