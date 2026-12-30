#!/usr/bin/env bash
set -Eeuo pipefail
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export XRAYCTL_TMP_DIR="$tmp" XRAYCTL_TESTING=1
export XRAYCTL_TRAFFIC_FILE="$tmp/traffic.json" XRAYCTL_CONFIG_FILE="$tmp/config.json" XRAYCTL_LOCK_FILE="$tmp/lock"
source "$root/xrayctl.sh"
trap - ERR

jq -n '{
  log:{loglevel:"warning"},
  inbounds:[
    {tag:"socks",protocol:"socks",settings:{auth:"password",accounts:[{user:"socks-one",pass:"socks-pass"}],users:[{user:"socks-one",pass:"socks-pass"}] }},
    {tag:"http",protocol:"http",settings:{accounts:[{user:"http-one",pass:"http-pass"}],users:[{user:"http-one",pass:"http-pass"}]}}
  ],
  outbounds:[{tag:"direct",protocol:"freedom"}],routing:{rules:[]}
}' >"$tmp/input.json"
traffic_user_prepare_config "$tmp/input.json" "$tmp/prepared.json" '127.0.0.1:32401'
jq -e '
  .api.listen=="127.0.0.1:32401" and
  (.api.services|index("StatsService")!=null) and
  .policy.levels["0"].statsUserUplink and .policy.levels["0"].statsUserDownlink and
  ([.inbounds[] | select(.protocol=="socks" or .protocol=="http")]|length)==2
' "$tmp/prepared.json" >/dev/null
cp "$tmp/prepared.json" "$CONFIG_FILE"
traffic_user_has_clients
printf '%s\n' '{"inbounds":[{"tag":"legacy-anon","protocol":"socks","settings":{"auth":"noauth"}}]}' >"$tmp/no-auth-only.json"
if CONFIG_FILE="$tmp/no-auth-only.json" traffic_user_has_clients; then exit 1; fi
chosen=''
(
  traffic_scoped_accounts() { return 0; }
  prompt_client_label chosen socks '新用户名' '' '' socks <<< $'socks-one\nhttp-one\n' >"$tmp/scoped-prompt.log" 2>&1
  [[ $chosen == http-one ]]
  grep -Fq '警告 · 此用户名已存在' "$tmp/scoped-prompt.log"
)
prompt_client_label chosen socks '新用户名' '' '' socks <<< $'http-one\nunique-name\n' >"$tmp/duplicate-prompt.log" 2>&1
[[ $chosen == unique-name ]]
grep -Fq '警告 · 此用户名已存在' "$tmp/duplicate-prompt.log"

inventory=$(traffic_user_inventory_json "$CONFIG_FILE")
jq -e 'length==2 and .[0].id=="socks-one" and .[0].tag=="socks" and .[1].id=="http-one" and .[1].tag=="http" and (all(.[];.ambiguous|not))' <<<"$inventory" >/dev/null
traffic_default_json | jq '.enabled=true | .inbounds.socks.users["socks-one"]={label:"socks-one",limit:{enabled:true,quotaBytes:60,usedBytes:0}} | .inbounds.http.users["http-one"]={label:"http-one",limit:{enabled:true,quotaBytes:1000,usedBytes:0}}' >"$TRAFFIC_FILE"
export XRAYCTL_TRAFFIC_NOW='2026-10-30 12:00:00'
samples='{"socks-one":{"uplink":10,"downlink":20},"http-one":{"uplink":5,"downlink":8}}'
traffic_user_update_samples "$samples" epoch1
jq -e '
  .inbounds.socks.users["socks-one"].uplinkBytes==10 and
  .inbounds.socks.users["socks-one"].downlinkBytes==20 and
  .inbounds.socks.users["socks-one"].limit.usedBytes==60 and
  .inbounds.http.users["http-one"].uplinkBytes==5 and
  .inbounds.http.users["http-one"].downlinkBytes==8 and
  .inbounds.http.users["http-one"].limit.usedBytes==26
' "$TRAFFIC_FILE" >/dev/null

# A duplicated auth username is one global Xray counter. Freeze both affected
# identities and their quota rules rather than assigning the aggregate twice.
jq '(.inbounds[]|select(.tag=="http")|.settings.accounts[0].user)="socks-one" | (.inbounds[]|select(.tag=="http")|.settings.users[0].user)="socks-one"' "$CONFIG_FILE" >"$tmp/duplicate.json"
cp "$tmp/duplicate.json" "$CONFIG_FILE"
traffic_user_core_epoch() { printf 'epoch1'; }
traffic_user_read_samples() { printf '%s' '{"socks-one":{"uplink":200,"downlink":300}}'; }
traffic_user_collect_locked
jq -e '
  .inbounds.socks.users["socks-one"].uplinkBytes==10 and
  .inbounds.socks.users["socks-one"].downlinkBytes==20 and
  .inbounds.socks.users["socks-one"].samplingBlocked==true and
  (.inbounds.http.users["socks-one"].uplinkBytes // 0)==0 and
  .inbounds.http.users["socks-one"].samplingBlocked==true
' "$TRAFFIC_FILE" >/dev/null
jq --arg now '2026-10-30 12:00:00' '.inbounds.http.users["socks-one"]={label:"socks-one",limit:{enabled:true,quotaBytes:1,usedBytes:1}}' "$TRAFFIC_FILE" >"$tmp/duplicate-state.json"
cp "$tmp/duplicate-state.json" "$TRAFFIC_FILE"
inventory=$(traffic_user_inventory_json "$CONFIG_FILE")
jq -e 'all(.[];.ambiguous)' <<<"$inventory" >/dev/null

traffic_user_managed_config() { return 0; }
traffic_user_recover_identities() { cp "$1" "$2"; }
traffic_user_collect_locked() { :; }
state_commit() { cp "$1" "$CONFIG_FILE"; }
traffic_user_reconcile_locked
jq -e '[.routing.rules[]? | select((.ruleTag // "")|startswith("xrayctl-user-limit:"))] | length==0' "$CONFIG_FILE" >/dev/null

# Once renamed to a globally unique username, the next sample establishes a
# baseline; only the following delta is charged to the original account.
jq '(.inbounds[]|select(.tag=="http")|.settings.accounts[0].user)="http-new" | (.inbounds[]|select(.tag=="http")|.settings.users[0].user)="http-new"' "$CONFIG_FILE" >"$tmp/unique.json"
cp "$tmp/unique.json" "$CONFIG_FILE"
samples='{"socks-one":{"uplink":250,"downlink":400},"http-new":{"uplink":10,"downlink":20}}'
traffic_user_update_samples "$samples" epoch1
traffic_user_update_samples '{"socks-one":{"uplink":260,"downlink":410},"http-new":{"uplink":12,"downlink":22}}' epoch1
jq -e '
  .inbounds.socks.users["socks-one"].uplinkBytes==20 and
  .inbounds.socks.users["socks-one"].downlinkBytes==30 and
  .inbounds.http.users["http-new"].uplinkBytes==12 and
  .inbounds.http.users["http-new"].downlinkBytes==22 and
  .inbounds.http.users["socks-one"]==null
' "$TRAFFIC_FILE" >/dev/null

# Quota routing is isolated by inbound tag and account username. Ambiguous
# names produce no user-ban rule; once unique, only the exhausted account bans.
jq '.inbounds.socks.users["socks-one"].limit.usedBytes=60 | .inbounds.socks.users["socks-one"].limit.quotaBytes=60' "$TRAFFIC_FILE" >"$tmp/over.json"
cp "$tmp/over.json" "$TRAFFIC_FILE"
traffic_user_reconcile_locked
jq -e '[.routing.rules[]|select(.ruleTag=="xrayctl-user-limit:socks-one" and .inboundTag==["socks"] and .user==["socks-one"])]|length==1' "$CONFIG_FILE" >/dev/null
jq -e '[.routing.rules[]|select(.ruleTag=="xrayctl-user-limit:http-new")]|length==0' "$CONFIG_FILE" >/dev/null

# Exercise account rename through its config transaction shim and verify both
# the accumulated state and its managed rule follow the new StatsService ID.
ensure_runtime_dependencies() { :; }
require_xray_installed() { :; }
ensure_config() { :; }
inbound_require_supported_configuration() { :; }
state_apply_candidate_file() {
  cp "$1" "$CONFIG_FILE"; rm -f "$1"
  if [[ $2 == state_commit_user_template_identity ]]; then
    _state_migrate_renamed_traffic _state_build_user_template_identity "${@:3}"
  fi
}
rename_client socks socks-one socks-renamed
jq -e '
  .inbounds[]|select(.tag=="socks")|.settings.accounts[0].user=="socks-renamed"
' "$CONFIG_FILE" >/dev/null
jq -e '
  .inbounds.socks.users["socks-renamed"].uplinkBytes==20 and
  .inbounds.socks.users["socks-renamed"].limit.usedBytes==60 and
  .inbounds.socks.users["socks-one"]==null
' "$TRAFFIC_FILE" >/dev/null
jq -e '[.routing.rules[]|select(.ruleTag=="xrayctl-user-limit:socks-renamed" and .user==["socks-renamed"])]|length==1' "$CONFIG_FILE" >/dev/null

delete_client socks socks-renamed 1
jq -e '.inbounds.socks.users["socks-renamed"]==null' "$TRAFFIC_FILE" >/dev/null
jq -e '[.routing.rules[]|select((.ruleTag // "")=="xrayctl-user-limit:socks-renamed")]|length==0' "$CONFIG_FILE" >/dev/null

# Exercise scoped-account lifecycle: renaming to a name already tracked in
# another inbound, renaming/deleting banned users without cross-inbound
# interference, and renaming a scoped inbound without leaving stale ruleTags.
(
  traffic_scoped_accounts() { return 0; }
  inbound_obfs_enabled() { return 1; }
  traffic_after_config_change() {
    if [[ -n ${1-} && -n ${2-} ]]; then traffic_rename_records "$1" "$2"; fi
  }
  stat_rule_tag() {
    printf 'xrayctl-user-limit:xctl:%s:%s' \
      "$(printf '%s' "$1" | base64_nowrap)" \
      "$(printf '%s' "$2" | base64_nowrap)"
  }
  jq -n '{
    log:{loglevel:"warning"},
    api:{tag:"xrayctl-user-stats",listen:"127.0.0.1:32401",services:["StatsService"]},
    stats:{},
    policy:{levels:{"0":{statsUserUplink:true,statsUserDownlink:true}}},
    xrayctlUserStats:{enabled:true},
    inbounds:[
      {tag:"socks",protocol:"socks",settings:{auth:"password",accounts:[{user:"shared",pass:"p1"}],users:[{user:"shared",pass:"p1"}]}},
      {tag:"http",protocol:"http",settings:{accounts:[{user:"http-old",pass:"p2"}],users:[{user:"http-old",pass:"p2"}]}}
    ],
    outbounds:[{tag:"direct",protocol:"freedom"}],
    routing:{rules:[]}
  }' >"$CONFIG_FILE"
  traffic_default_json | jq '
    .enabled=true |
    .inbounds.socks.users["shared"]={label:"shared",uplinkBytes:50,downlinkBytes:70,limit:{enabled:true,quotaBytes:100,usedBytes:240}} |
    .inbounds.http.users["http-old"]={label:"http-old",uplinkBytes:10,downlinkBytes:20,limit:{enabled:true,quotaBytes:50,usedBytes:60}} |
    .inbounds.http.users["stale-local"]={label:"stale-local",uplinkBytes:5,downlinkBytes:5}
  ' >"$TRAFFIC_FILE"
  traffic_user_reconcile_locked
  socks_shared_tag=$(stat_rule_tag socks shared)
  http_old_tag=$(stat_rule_tag http http-old)
  http_shared_tag=$(stat_rule_tag http shared)
  moved_shared_tag=$(stat_rule_tag http-moved shared)
  jq -e --arg s "$socks_shared_tag" --arg h "$http_old_tag" '
    ([.routing.rules[] | select(.ruleTag==$s and .inboundTag==["socks"] and .user==["shared"])] | length)==1 and
    ([.routing.rules[] | select(.ruleTag==$h and .inboundTag==["http"] and .user==["http-old"])] | length)==1
  ' "$CONFIG_FILE" >/dev/null

  # Same-inbound historical traffic collision must still be blocked.
  if rename_client http http-old stale-local >/dev/null 2>&1; then exit 1; fi

  # Cross-inbound rename to a username tracked in another inbound must succeed
  # and rewrite only this inbound's scoped limit rule and traffic record.
  rename_client http http-old shared
  jq -e '
    (.inbounds[] | select(.tag=="http") | .settings.accounts[0].user)=="shared" and
    (.inbounds[] | select(.tag=="socks") | .settings.accounts[0].user)=="shared"
  ' "$CONFIG_FILE" >/dev/null
  jq -e '
    .inbounds.socks.users["shared"].uplinkBytes==50 and
    .inbounds.http.users["shared"].uplinkBytes==10 and
    .inbounds.http.users["shared"].limit.usedBytes==60 and
    .inbounds.http.users["http-old"]==null
  ' "$TRAFFIC_FILE" >/dev/null
  jq -e --arg s "$socks_shared_tag" --arg h "$http_shared_tag" --arg old "$http_old_tag" '
    ([.routing.rules[] | select(.ruleTag==$s and .inboundTag==["socks"] and .user==["shared"])] | length)==1 and
    ([.routing.rules[] | select(.ruleTag==$h and .inboundTag==["http"] and .user==["shared"])] | length)==1 and
    ([.routing.rules[] | select(.ruleTag==$old)] | length)==0
  ' "$CONFIG_FILE" >/dev/null

  # Renaming the inbound updates the scoped ruleTag in-place so reconcile is a no-op.
  rename_inbound http http-moved
  jq -e --arg s "$socks_shared_tag" --arg m "$moved_shared_tag" --arg old "$http_shared_tag" '
    ([.routing.rules[] | select(.ruleTag==$s and .inboundTag==["socks"] and .user==["shared"])] | length)==1 and
    ([.routing.rules[] | select(.ruleTag==$m and .inboundTag==["http-moved"] and .user==["shared"])] | length)==1 and
    ([.routing.rules[] | select(.ruleTag==$old)] | length)==0
  ' "$CONFIG_FILE" >/dev/null
  reconcile_commits=0
  state_commit() { reconcile_commits=$((reconcile_commits + 1)); cp "$1" "$CONFIG_FILE"; }
  traffic_user_reconcile_locked
  ((reconcile_commits == 0))

  # Deleting the banned user removes only its inbound's scoped limit rule.
  delete_client http-moved shared 1
  jq -e '
    .inbounds["http-moved"].users["shared"]==null and
    .inbounds.socks.users["shared"].uplinkBytes==50
  ' "$TRAFFIC_FILE" >/dev/null
  jq -e --arg s "$socks_shared_tag" --arg m "$moved_shared_tag" '
    ([.routing.rules[] | select(.ruleTag==$s and .inboundTag==["socks"] and .user==["shared"])] | length)==1 and
    ([.routing.rules[] | select(.ruleTag==$m)] | length)==0
  ' "$CONFIG_FILE" >/dev/null
)

printf 'ok - authenticated SOCKS/HTTP identities, isolated counters, ambiguity and account lifecycle\n'
