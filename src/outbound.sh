#!/usr/bin/env bash
# --- Missing function definitions for xrayctl ---
# These functions are called but never defined in the script.

# Convert an IP address to a freedom outbound tag name.
# Replaces dots and colons with hyphens, prefixed with "local-".
_freedom_tag_for_ip() {
  local ip=$1
  printf 'local-%s' "${ip//[.:]/-}"
}

# Check whether an outbound tag exists in the config.
outbound_exists() {
  jq -e --arg tag "$1" '.outbounds[]? | select(.tag==$tag)' "$CONFIG_FILE" >/dev/null 2>&1
}

# Resolve a CLI reference to an existing outbound; exact tags take precedence.
_resolve_outbound_reference() {
  local destination=$1 reference=$2 matched_tags match_count resolved_tag
  if outbound_exists "$reference"; then
    printf -v "$destination" '%s' "$reference"
    return 0
  fi
  validate_ip_literal "$reference" || return 1
  matched_tags=$(jq -c --arg ip "$reference" '
    [.outbounds[]? | select(.protocol=="freedom" and .xrayctlPrefer6==null and (.sendThrough|type)=="string") |
      select((.sendThrough|ascii_downcase)==($ip|ascii_downcase)) | .tag] | unique
  ' "$CONFIG_FILE") || return 1
  match_count=$(jq 'length' <<<"$matched_tags") || return 1
  if ((match_count > 1)); then
    warn "IP ${reference} 对应多个出站，请使用明确的出站标签。"
    return 1
  fi
  ((match_count == 1)) || return 1
  resolved_tag=$(jq -r '.[0]' <<<"$matched_tags") || return 1
  printf -v "$destination" '%s' "$resolved_tag"
}

# List domain templates with exact and suffix counts (TSV).
list_domain_templates() {
  ensure_meta
  jq -r '.domainTemplates.templates[]? | [.name, ((.exact // []) | length), ((.suffix // []) | length)] | @tsv' "$META_FILE"
}

# Check whether a domain template exists in metadata.
domain_template_exists() {
  jq -e --arg name "$1" '.domainTemplates.templates[]? | select(.name==$name)' "$META_FILE" >/dev/null 2>&1
}

# Return a human-readable display name for an outbound tag.
# For local-* tags, show the sendThrough IP; otherwise return the tag as-is.
_outbound_display_name() {
  local tag=$1
  if [[ $tag =~ ^local- ]]; then
    local ip
    ip=$(jq -r --arg tag "$tag" "$OUTBOUND_IP_JQ"' $tag | display' "$CONFIG_FILE" 2>/dev/null)
    if [[ -n $ip ]]; then
      printf '%s' "$ip"
    else
      printf '%s' "$tag"
    fi
  else
    printf '%s' "$tag"
  fi
}

# Display-only indexes are rebuilt from the current config for each page.
# shellcheck disable=SC2016
readonly OUTBOUND_IP_JQ='
      (reduce .outbounds[]? as $o ({};
        if ($o.tag // "" | startswith("local-")) and ($o.sendThrough // "")!=""
        then .[$o.tag]=$o.sendThrough else . end)) as $ips |
      def display:
        if type=="string" and startswith("local-prefer6-") and contains("-via-") then
          (ltrimstr("local-prefer6-") | split("-via-")) as $pair |
          ($ips["local-"+$pair[0]] // $pair[0])+" → "+($pair[1:]|join("-via-")|ltrimstr("proxy-"))
        else $ips[.] // . end;
'
# shellcheck disable=SC2016
readonly OUTBOUND_DEFAULTS_JQ="$OUTBOUND_IP_JQ"'
  (reduce (.routing.rules[]? | select((.inboundTag|type)=="array" and (.inboundTag|length)==1)
    | select((.inboundTag[0]|type)=="string" and .ruleTag==("xrayctl-outbound:"+.inboundTag[0]))) as $r
    ({}; $r.inboundTag[0] as $tag | if has($tag) then . else .[$tag]=$r.outboundTag end)) as $defaults |
'
# shellcheck disable=SC2016
readonly OUTBOUND_USER_OVERVIEW_JQ="$OUTBOUND_IP_JQ"'
      [.routing.rules[]? | select(.inboundTag==[$inbound])] as $rules |
      ([$rules[] | select(.ruleTag==("xrayctl-outbound:"+$inbound)) | .outboundTag][0]
        // .outbounds[0].tag // "未设置" | display) as $fallback |
      ([$rules[] | select(.ruleTag // "" | startswith("xrayctl-domain:"))] | length) as $public |
      (reduce ($rules[] as $r | ([$r.user[]?] | unique[]) |
        select(type=="string" and .!="") | {id:.,rule:$r}) as $entry ({};
        $entry.id as $id | ($entry.rule.ruleTag // "") as $tag |
        if ($tag|startswith("xrayctl-user-domain:")) then .[$id].count+=1
        elif ($tag|startswith("xrayctl-user-outbound:")) and (.[$id]|has("out")|not)
        then .[$id].out=$entry.rule.outboundTag else . end)) as $routes |
      [.inbounds[]? | select(.tag==$inbound) |
        if .protocol=="vless" or .protocol=="shadowsocks" then
          .settings.clients[]? | {name:(.xrayctlLabel // .email // empty),id:(.email // "")}
        elif .protocol=="http" or (.protocol=="socks" and .settings.auth=="password") then
          (.settings.accounts // .settings.users // [])[]? | {name:(.user // ""),id:(.user // "")}
        else empty end] as $users |
      (reduce $users[] as $u ({};
        .ids[$u.id]+=1 | .names[$u.name]+=1)) as $counts |
'

# Format address:port for display. Wraps IPv6 in brackets.
_outbound_endpoint_display() {
  local address=$1 port=$2 raw=${1#[} first last
  raw=${raw%]}
  if [[ $raw == *:* ]]; then
    first=${raw%%:*}; last=${raw##*:}
    printf '[%s:...:%s]:%s' "${first:-:}" "${last:-:}" "$port"
  else
    printf '%s:%s' "$address" "$port"
  fi
}

# Xray binds a single source per freedom. Keep the IPv4 fallback as the
# managed rule's target and derive an adjacent IPv6 rule at commit time.
_stage_prefer6_outbound() {
  local candidate=$1 v6=$2 v4=$3 tag tmp proxy=""
  [[ $v6 == *:* ]] && validate_ip_literal "$v6" || return 1
  if [[ $v4 == 出站：* ]]; then
    proxy=${v4#出站：}
    validate_tag "$proxy" || return 1
  else
    validate_ipv4 "$v4" || return 1
  fi
  tag=$(_prefer6_tag "$v6" "$v4")
  tmp=$(temp_file) || return 1
  if ! jq --arg proxy "$proxy" --arg tag "$tag" --arg six "$(_freedom_tag_for_ip "$v6")" --arg v6 "$v6" --arg v4 "$v4" '
    if $proxy=="" or any(.outbounds[]; .tag==$proxy and (.protocol=="socks" or .protocol=="http"))
    then . else error("回退代理不存在") end |
    reduce [
      {tag:$six,protocol:"freedom",sendThrough:$v6,settings:{domainStrategy:"UseIP"}},
      ({tag:$tag,protocol:"freedom",settings:{domainStrategy:"ForceIPv4"},xrayctlPrefer6:$six} +
        (if $proxy=="" then {sendThrough:$v4} else {streamSettings:{sockopt:{dialerProxy:$proxy}}} end))
    ][] as $out (.;
      [.outbounds[]? | select(.tag==$out.tag)] as $existing |
      if $existing==[] then .outbounds+=[$out]
      elif $existing==[$out] then . else error("回退出站标签冲突："+$out.tag) end)
  ' "$candidate" >"$tmp"; then rm -f "$tmp"; return 1; fi
  mv "$tmp" "$candidate"
}

# Rebuild after all domain/template/user edits so moves and deletes cannot
# leave an orphan route. Avoid loopback: it counts authenticated traffic twice.
_outbound_sync_prefer6() {
  local candidate=$1 tmp
  grep -qE '"xrayctlPrefer6"|"xrayctlPreviousStrategy"|"xrayctl-v6:' "$candidate" || return 0
  tmp=$(temp_file) || return 1
  if ! jq '
    def derived: (.ruleTag // "" | startswith("xrayctl-v6:"));
    (.outbounds | INDEX(.tag)) as $outs |
    .routing.rules=[.routing.rules[]? | select(derived|not) |
      $outs[.outboundTag // ""].xrayctlPrefer6 as $six |
      if $six!=null and (.domain|length)>0 then
        if $outs[$six].protocol!="freedom" or ($outs[$six].sendThrough|contains(":")|not)
          then error("IPv6 出站缺失或已更改") else . end |
        (del(.template) | .ruleTag=("xrayctl-v6:"+.ruleTag) | .ip=["::/0"] | .outboundTag=$six), .
      else . end] |
    if any(.routing.rules[]; derived) then
      if has("xrayctlPreviousStrategy")|not then .xrayctlPreviousStrategy=.routing.domainStrategy else . end |
      .routing.domainStrategy="IPOnDemand"
    elif has("xrayctlPreviousStrategy") then
      if .routing.domainStrategy=="IPOnDemand" then
        if .xrayctlPreviousStrategy==null then del(.routing.domainStrategy)
        else .routing.domainStrategy=.xrayctlPreviousStrategy end
      else . end | del(.xrayctlPreviousStrategy)
    else . end
  ' "$candidate" >"$tmp"; then rm -f "$tmp"; return 1; fi
  mv "$tmp" "$candidate"
}

_prefer6_tag() {
  local target=$2
  if [[ $target == 出站：* ]]; then target="proxy-${target#出站：}"; fi
  printf 'local-prefer6-%s-via-%s' "${1//:/-}" "$target"
}

# Stage a local (freedom/sendThrough) outbound into a candidate config file.
# If ip is empty, this is a no-op (the outbound already exists or is not local).
_stage_local_outbound() {
  local candidate=$1 ip=$2
  [[ -n $ip ]] || return 0
  if [[ $ip == *" → "* ]]; then
    _stage_prefer6_outbound "$candidate" "${ip%% → *}" "${ip##* → }"
    return
  fi
  local tag
  tag=$(_freedom_tag_for_ip "$ip")
  # Never repurpose an existing proxy or a local tag belonging to another address.
  if jq -e --arg tag "$tag" --arg ip "$ip"     'any(.outbounds[]?; .tag==$tag and (.protocol!="freedom" or .sendThrough!=$ip))' "$candidate" >/dev/null; then
    warn "本机出站标签 ${tag} 已被其他出站使用，拒绝覆盖。"
    return 1
  fi
  local tmp
  tmp=$(temp_file) || return 1
  jq --arg tag "$tag" --arg ip "$ip" '
    if any(.outbounds[]?; .tag==$tag)
    then .outbounds = [.outbounds[] | if .tag==$tag then .sendThrough=$ip else . end]
    else .outbounds += [{tag:$tag, protocol:"freedom", sendThrough:$ip, settings:{domainStrategy:"UseIP"}}]
    end
  ' "$candidate" >"$tmp" || { rm -f "$tmp"; return 1; }
  mv "$tmp" "$candidate"
}

# Add a new domain template to metadata.
# Called as: _meta_template_add "$META_FILE" "$meta_candidate" "$name"
_meta_template_add() {
  local current=$1 candidate=$2 name=$3
  jq --arg name "$name" '
    .domainTemplates.templates += [{name:$name, exact:[], suffix:[]}]
  ' "$current" >"$candidate"
}

# Add domains to a template in metadata.
# Called as: _meta_template_domains_add "$META_FILE" "$meta_candidate" "$name" "$match" "$domains_json"
_meta_template_domains_add() {
  local current=$1 candidate=$2 name=$3 match=$4 domains_json=$5
  jq --arg name "$name" --arg match "$match" --argjson domains "$domains_json" '
    .domainTemplates.templates = [
      .domainTemplates.templates[]? |
      if .name==$name then
        if $match=="exact" then .exact = (.exact + $domains | unique)
        else .suffix = (.suffix + $domains | unique) end
      else . end
    ]
  ' "$current" >"$candidate"
}

# Delete domains from a template in metadata.
# Called as: _meta_template_domains_delete "$META_FILE" "$meta_candidate" "$name" "$match" "$domains_json"
_meta_template_domains_delete() {
  local current=$1 candidate=$2 name=$3 match=$4 domains_json=$5
  jq --arg name "$name" --arg match "$match" --argjson domains "$domains_json" '
    .domainTemplates.templates = [
      .domainTemplates.templates[]? |
      if .name==$name then
        if $match=="exact" then .exact = [.exact[]? | select(. as $d | $domains | index($d) | not)]
        else .suffix = [.suffix[]? | select(. as $d | $domains | index($d) | not)] end
      else . end
    ]
  ' "$current" >"$candidate"
}
_rebuild_user_template_bindings_config() {
  local __var=$1 metadata=$2 input=${3:-$CONFIG_FILE} candidate current next inbound
  current=$(temp_file) || return 1
  cp "$input" "$current" || { rm -f "$current"; return 1; }
  while IFS= read -r inbound; do
    [[ -n $inbound ]] || continue
    _rebuild_inbound_template_config next "$current" "$inbound" "$metadata" || { rm -f "$current"; return 1; }
    rm -f "$current"
    current=$next
  done < <(jq -r '[.domainTemplates.bindings[]?.inbound] | unique[]' "$metadata")
  candidate=$(temp_file) || { rm -f "$current"; return 1; }
  _rebuild_user_template_config "$current" "$candidate" "$metadata" || { rm -f "$current" "$candidate"; return 1; }
  rm -f "$current"
  printf -v "$__var" '%s' "$candidate"
}

create_domain_template() {
  ensure_runtime_dependencies outbound-template-create; ensure_config; ensure_meta
  local name
  while true; do
    prompt_validated_value name "模板名称" "" validate_tag "模板名称只能包含字母、数字、点、下划线和横线。" || return 0
    if domain_template_exists "$name"; then
      warn "模板已存在：${name}，请重新输入。"
      continue
    fi
    break
  done
  state_commit_metadata _meta_template_add "$name" || return 1
  info "模板 ${name} 已创建。"
}

delete_domain_template() {
  ensure_runtime_dependencies outbound-template-delete; ensure_config; ensure_meta
  local name=${1-} meta_candidate current next config_candidate inbound user_refs
  [[ -n $name ]] || die "请提供要删除的模板名称。"
  domain_template_exists "$name" || die "找不到模板：$name"
  if ! jq -e --arg name "$name" '
    [ .routing.rules[]? |
      select(.template==$name and ((.ruleTag // "")|startswith("xrayctl-domain:"))) |
      select((.inboundTag|type)!="array" or (.inboundTag|length)!=1) ] | length==0
  ' "$CONFIG_FILE" >/dev/null; then
    warn "模板存在无法安全识别归属的入站规则，请先检查配置。"
    return 1
  fi
  confirm "删除模板 ${name}？其入站和用户绑定及对应规则也会移除。" N || return 0

  meta_candidate=$(temp_file) || return 1
  jq --arg name "$name" '
    .domainTemplates.templates = [.domainTemplates.templates[]? | select(.name!=$name)] |
    .domainTemplates.bindings = [.domainTemplates.bindings[]? | select(.template!=$name)] |
    .domainTemplates.userBindings = [.domainTemplates.userBindings[]? | select(.template!=$name)]
  ' "$META_FILE" >"$meta_candidate" || { rm -f "$meta_candidate"; return 1; }
  current=$(temp_file) || { rm -f "$meta_candidate"; return 1; }
  cp "$CONFIG_FILE" "$current" || { rm -f "$meta_candidate" "$current"; return 1; }
  while IFS= read -r inbound; do
    [[ -n $inbound ]] || continue
    _rebuild_inbound_template_config next "$current" "$inbound" "$meta_candidate" || {
      rm -f "$meta_candidate" "$current"; return 1;
    }
    rm -f "$current"
    current=$next
  done < <(jq -r --arg name "$name" --slurpfile config "$CONFIG_FILE" '
    ([.domainTemplates.bindings[]? | select(.template==$name) | .inbound] +
     [$config[0].routing.rules[]? |
       select(.template==$name and ((.ruleTag // "")|startswith("xrayctl-domain:"))) | .inboundTag[0]]) |
    map(select(type=="string" and length>0)) | unique[]
  ' "$META_FILE")
  user_refs=$(jq -r --arg name "$name" --slurpfile config "$CONFIG_FILE" '
    ([.domainTemplates.userBindings[]? | select(.template==$name)] +
     [$config[0].routing.rules[]? |
       select(.template==$name and ((.ruleTag // "")|startswith("xrayctl-user-domain:")))]) | length
  ' "$META_FILE") || { rm -f "$meta_candidate" "$current"; return 1; }
  if ((user_refs > 0)); then
    config_candidate=$(temp_file) || { rm -f "$meta_candidate" "$current"; return 1; }
    _rebuild_user_template_config "$current" "$config_candidate" "$meta_candidate" || {
      rm -f "$meta_candidate" "$current" "$config_candidate"; return 1;
    }
    rm -f "$current"
    current=$config_candidate
  fi
  _commit_template_change "$current" "$meta_candidate" "模板 ${name} 已删除。"
}

_commit_template_change() {
  local config_candidate=$1 meta_candidate=$2 message=$3 rc=0
  if cmp -s "$CONFIG_FILE" "$config_candidate"; then
    state_commit_metadata _state_copy_metadata "$meta_candidate"
    rc=$?
    rm -f "$config_candidate" "$meta_candidate"
    ((rc == 0)) || return "$rc"
  else
    XRAYCTL_QUIET_CONFIG_APPLIED=1 state_commit_candidate_with_metadata "$config_candidate" "$meta_candidate" || {
      rm -f "$config_candidate" "$meta_candidate"
      return 1
    }
    rm -f "$config_candidate" "$meta_candidate"
  fi
  info "$message"
}

add_domain_template_domains() {
  ensure_runtime_dependencies outbound-template-edit; ensure_config; ensure_meta
  local name=$1 match=$2 raw=$3 normalized domains_json meta_candidate config_candidate
  normalized=$(_normalize_domain_list "$raw") || return 1
  domains_json=$(printf '%s\n' "$normalized" | jq -Rsc 'split("\n") | map(select(length>0)) | unique')
  meta_candidate=$(temp_file)
  _meta_template_domains_add "$META_FILE" "$meta_candidate" "$name" "$match" "$domains_json" || {
    rm -f "$meta_candidate"
    return 1
  }
  _rebuild_user_template_bindings_config config_candidate "$meta_candidate" || {
    rm -f "$meta_candidate"
    return 1
  }
  _commit_template_change "$config_candidate" "$meta_candidate" "模板 ${name} 已更新，已同步到已应用的入站和用户。"
}

delete_domain_template_domains() {
  ensure_runtime_dependencies outbound-template-edit; ensure_config; ensure_meta
  local name=$1 match=$2 raw=$3 normalized domains_json meta_candidate config_candidate
  normalized=$(_normalize_domain_list "$raw") || return 1
  domains_json=$(printf '%s\n' "$normalized" | jq -Rsc 'split("\n") | map(select(length>0)) | unique')
  meta_candidate=$(temp_file)
  _meta_template_domains_delete "$META_FILE" "$meta_candidate" "$name" "$match" "$domains_json" || {
    rm -f "$meta_candidate"
    return 1
  }
  _rebuild_user_template_bindings_config config_candidate "$meta_candidate" || {
    rm -f "$meta_candidate"
    return 1
  }
  _commit_template_change "$config_candidate" "$meta_candidate" "模板 ${name} 已更新，已同步到已应用的入站和用户。"
}

list_outbound_overview() {
  local rows number tag protocol address port username outbound
  ensure_config
  heading "入站与出站规则"
  if [[ $(jq '.inbounds|length' "$CONFIG_FILE") == 0 ]]; then
    printf '  %s○ 还没有入站%s\n' "$C_DIM" "$C_RESET"
  else
    printf '  %s' "$C_DIM"
    print_table_cell "入站" 22; printf '  默认出站%s\n' "$C_RESET"
    jq -r "$OUTBOUND_DEFAULTS_JQ"'
      (.outbounds[0].tag // "未设置") as $native |
      .inbounds | to_entries[] |
      (.key+1) as $number | .value.tag as $tag |
      [$number,$tag,($defaults[$tag] // $native | display)] | @tsv' "$CONFIG_FILE" \
      | while IFS=$'\t' read -r number tag outbound; do
          printf '  '
          print_table_cell_clipped "$tag" 22; printf '%s%s  %s\n' "$C_DIM" "$C_RESET" "$outbound"
        done
  fi

  heading "代理出站"
  if jq -e '.outbounds[]?|select(.protocol=="socks" or .protocol=="http")' "$CONFIG_FILE" >/dev/null; then
    rows=$(jq -r '[.outbounds[]?|select(.protocol=="socks" or .protocol=="http")] | to_entries[] |
      [.key+1,.value.tag,.value.protocol,
       .value.settings.address,(.value.settings.port|tostring),
       (if (.value.settings.user // "")=="" then "无" else .value.settings.user end)] | @tsv' "$CONFIG_FILE")
    printf '  %s' "$C_DIM"
    print_table_cell_clipped "标签" 16; printf '  '
    print_table_cell "协议" 6; printf '  '
    printf '地址%s\n' "$C_RESET"
    while IFS=$'\t' read -r number tag protocol address port username; do
      printf '  '
      print_table_cell_clipped "$tag" 16; printf '%s%s  ' "$C_DIM" "$C_RESET"
      print_table_cell "$protocol" 6; printf '%s%s  ' "$C_DIM" "$C_RESET"
      _outbound_endpoint_display "$address" "$port"; printf '\n'
    done <<<"$rows"
  else
    printf '  %s○ 还没有手动添加的代理出站%s\n' "$C_DIM" "$C_RESET"
  fi
}

list_inbound_outbound_status() {
  ensure_config
  heading "入站出站状态"
  printf '入站\t默认出站\t公共域名规则\t用户数\n'
  jq -r '
    (.routing.rules // []) as $rules | (.outbounds[0].tag // "direct") as $native | (.outbounds // []) as $outbounds |
    .inbounds[]? | select(.protocol=="vless" or .protocol=="shadowsocks" or .protocol=="socks" or .protocol=="http") |
    .tag as $tag | .protocol as $protocol |
    [$tag,
     (([$rules[]? | select((.ruleTag // "")==("xrayctl-outbound:"+$tag) and .inboundTag==[$tag]) | .outboundTag][0] // $native) as $route |
       ([$outbounds[]? | select(.tag==$route) | .sendThrough][0] // $route)),
     ([$rules[]? | select(((.ruleTag // "")|startswith("xrayctl-domain:")) and .inboundTag==[$tag])] | length | tostring),
     (if ($protocol=="vless" or $protocol=="shadowsocks") then (.settings.clients // [] | length)
      elif $protocol=="socks" and .settings.auth=="password" then ((.settings.accounts // .settings.users // []) | length)
      elif $protocol=="http" then ((.settings.accounts // .settings.users // []) | length)
      else 0 end | tostring)] | @tsv
  ' "$CONFIG_FILE"
}

show_outbound_details() {
  ensure_config
  local tag=${1-} answer item
  local -a tags=()
  while IFS= read -r item; do
    [[ -n $item ]] && tags+=("$item")
  done < <(jq -r '.outbounds[]?|select(.protocol=="socks" or .protocol=="http")|.tag' "$CONFIG_FILE")
  ((${#tags[@]})) || { info "还没有手动添加的代理出站。"; return 0; }

  if [[ -z $tag ]]; then
    if ((${#tags[@]} == 1)); then
      tag=${tags[0]}
    else
      choose answer "选择要查看的代理出站" "${tags[@]}" || return 0
      tag=${tags[$((answer-1))]}
    fi
  fi
  jq -e --arg tag "$tag" '.outbounds[]?|select((.protocol=="socks" or .protocol=="http") and .tag==$tag)' "$CONFIG_FILE" >/dev/null \
    || die "找不到手动添加的代理出站：$tag"

  heading "出站详情"
  printf '出站：%s\n\n' "$tag"
  jq --arg tag "$tag" '.outbounds[]|select((.protocol=="socks" or .protocol=="http") and .tag==$tag)' "$CONFIG_FILE"
}

prompt_outbound_tag() {
  local __var=$1 default=$2 tag_candidate
  while true; do
    prompt_validated_value tag_candidate "出站标签" "$default" validate_tag "标签只能包含字母、数字、点、下划线和横线。" || return 1
    if outbound_exists "$tag_candidate" || inbound_exists "$tag_candidate"; then
      warn "标签已存在，请重新输入。"
      continue
    fi
    printf -v "$__var" '%s' "$tag_candidate"
    return 0
  done
}

add_outbound() {
  ensure_runtime_dependencies outbound-add; require_xray_installed; ensure_config
  local choice protocol tag address port auth username password settings outbound tmp
  choose choice "选择出站协议" "SOCKS5" "HTTP" || return 1
  if [[ $choice == 1 ]]; then protocol=socks; else protocol=http; fi
  prompt_outbound_tag tag "${protocol}-out-$(random_hex 2)" || return 1
  prompt_validated_value address "代理服务器地址" "" validate_proxy_address "地址不能为空或包含空格，请重新输入。" || return 1
  prompt_validated_value port "代理服务器端口" "" validate_port "端口必须是 1-65535，请重新输入。" || return 1
  choose auth "认证方式" "无认证" "用户名密码" || return 1
  settings=$(jq -n --arg address "$address" --argjson port "$port" '{address:$address,port:$port}')
  if [[ $auth == 2 ]]; then
    prompt_value username "用户名" || return 1
    prompt_secret password "密码" || return 1
    settings=$(jq --arg user "$username" --arg pass "$password" '.+{user:$user,pass:$pass,level:0}' <<<"$settings")
  fi
  outbound=$(jq -n --arg tag "$tag" --arg protocol "$protocol" --argjson settings "$settings" \
    '{tag:$tag,protocol:$protocol,settings:$settings}')
  tmp=$(temp_file)
  jq --argjson outbound "$outbound" '.outbounds += [$outbound]' "$CONFIG_FILE" >"$tmp"
  XRAYCTL_QUIET_CONFIG_APPLIED=1 state_apply_candidate_file "$tmp" apply_candidate || return
  info "出站 ${tag} 已添加。"
}

_outbound_inbound_default() {
  jq -r --arg inbound "$1" '
    [.routing.rules[]? | select(.ruleTag==("xrayctl-outbound:"+$inbound) and .inboundTag==[$inbound]) |
      .outboundTag][0] // .outbounds[0].tag // "未设置"
  ' "$CONFIG_FILE"
}

_outbound_check_inbound_default_scope() {
  jq -e --arg inbound "$1" '
    all(.routing.rules[]? | select(.ruleTag==("xrayctl-outbound:"+$inbound));
      .inboundTag==[$inbound] and (del(.type,.ruleTag,.inboundTag,.outboundTag)=={}))
  ' "$CONFIG_FILE" >/dev/null || {
    warn "入站默认规则的保留标签已被用于其他匹配条件，未修改路由。"
    return 1
  }
}

select_outbound() {
  local __var=$1 include_direct=${2:-0} include_detected_local=${3:-1} __ipvar=${4-} include_blocked=${5:-0} candidate_tag answer local_tag
  # Only user-default selection supplies an inbound and offers inheritance.
  local inherit_inbound=${6-} inherited_outbound label ip iface protocol address
  local -a tags=() display_labels=() addresses=() fallback_ips=()
  local scope=${7-} fallback_ip
  local -A occupied=() seen=()
  if [[ -n $inherit_inbound ]]; then
    inherited_outbound=$(_outbound_inbound_default "$inherit_inbound")
    tags+=("@inherit"); display_labels+=("跟随入站（$(_outbound_display_name "$inherited_outbound")）"); addresses+=("")
  fi
  if ((include_direct)); then tags+=(direct); display_labels+=(direct); addresses+=(""); fi
  if ((include_blocked)); then tags+=(blocked); display_labels+=(blocked); addresses+=(""); fi
  # Read proxy choices and reserved local tags together. The commit path still
  # verifies the selected IP against the live candidate before changing routes.
  while IFS=$'\t' read -r candidate_tag protocol address; do
    [[ -n $candidate_tag ]] || continue
    if [[ $candidate_tag == local-* ]]; then
      if [[ $protocol == freedom ]]; then occupied[$candidate_tag]=$address; else occupied[$candidate_tag]=""; fi
    fi
    if [[ ( $protocol == socks || $protocol == http ) && $candidate_tag != direct && $candidate_tag != blocked ]]; then
      tags+=("$candidate_tag"); display_labels+=("$candidate_tag"); addresses+=("")
    fi
  done < <(jq -r '.outbounds[]? | select((.tag // "")!="") | [.tag,.protocol,(.sendThrough // "")] | @tsv' "$CONFIG_FILE")
  if ((include_detected_local)); then
    while IFS=$'\t' read -r label ip iface; do
      [[ -n $ip ]] || continue
      local_tag=$(_freedom_tag_for_ip "$ip")
      if [[ -n ${occupied[$local_tag]+x} && ${occupied[$local_tag]} != "$ip" ]]; then
        warn "本机 IP ${ip} 的出站标签已被占用，跳过该地址。"
        continue
      fi
      [[ -z ${seen[$local_tag]+x} ]] || continue
      seen[$local_tag]=1
      if [[ $scope == domain ]] && validate_ipv4 "$ip"; then fallback_ips+=("$ip"); fi
      tags+=("$local_tag"); display_labels+=("${label%% *}"); addresses+=("$ip")
    done < <(detect_local_ips 2>/dev/null)
  fi
  ((${#tags[@]} > 0)) || { warn "没有可选出站。"; pause; return 1; }
  choose answer "选择出站" "${display_labels[@]}" || return 1
  local chosen="${tags[$((answer-1))]}"
  ip=${addresses[$((answer-1))]}
  if [[ -n $ip ]]; then
    [[ -n $__ipvar ]] || { error "本机出站需要随路由配置一起保存。"; return 1; }
    if [[ $ip == *:* && ${#fallback_ips[@]} -gt 0 ]]; then
      choose answer "是否选择 IPv4 回退（启用全局按需 DNS 解析）" "${fallback_ips[@]}" "不回退" || return 1
      if ((answer <= ${#fallback_ips[@]})); then
        fallback_ip=${fallback_ips[answer-1]}
        chosen=$(_prefer6_tag "$ip" "$fallback_ip")
        ip="$ip → $fallback_ip"
      fi
    fi
  fi
  if [[ -n $__ipvar ]]; then
    printf -v "$__ipvar" '%s' "$ip"
  fi
  printf -v "$__var" '%s' "$chosen"
}

assign_outbound() {
  ensure_config
  local inbound=${1-} outbound=${2-} selected_local_ip="" rule_tag tmp
  [[ -n $inbound ]] || select_inbound inbound '^(vless|shadowsocks|socks|http)$' || return
  inbound_exists "$inbound" || die "找不到入站：$inbound"
  inbound_require_supported_configuration "$inbound"
  [[ -n $outbound ]] || select_outbound outbound 1 1 selected_local_ip || return
  ensure_runtime_dependencies outbound-assign; ensure_config
  inbound_exists "$inbound" || die "找不到入站：$inbound"
  inbound_require_supported_configuration "$inbound"
  [[ -n $selected_local_ip ]] || _resolve_outbound_reference outbound "$outbound" || [[ $outbound == direct ]] || die "找不到出站：$outbound"
  _outbound_check_inbound_default_scope "$inbound" || return 1
  rule_tag="xrayctl-outbound:${inbound}"
  if jq -e --arg inbound "$inbound" --arg ruleTag "$rule_tag" '
    (.routing.rules // []) as $rules |
    ([$rules[].ruleTag] | index($ruleTag) // ($rules|length)) as $at |
    any($rules[:$at][]; any(.inboundTag[]?; .==$inbound) and
      ((.outboundTag // .balancerTag // "")!="") and
      (del(.type,.ruleTag,.inboundTag,.outboundTag,.balancerTag)=={}))
  ' "$CONFIG_FILE" >/dev/null; then
    warn "该入站已有优先匹配的默认路由，未添加会被覆盖的出站规则。"
    return 1
  fi
  tmp=$(temp_file) || return 1
  jq --arg inbound "$inbound" --arg outbound "$outbound" --arg ruleTag "$rule_tag" '
    .routing=(.routing // {domainStrategy:"IPIfNonMatch",rules:[]}) |
    .routing.rules=(
      (.routing.rules // []) as $rules |
      if any($rules[]; (.ruleTag // "") == $ruleTag) then
        reduce $rules[] as $rule ({rules:[],found:false};
          if $rule.ruleTag!=$ruleTag then .rules+=[$rule]
          elif .found then .
          else .found=true | .rules+=[$rule | .outboundTag=$outbound] end) | .rules
      else $rules + [{type:"field",inboundTag:[$inbound],outboundTag:$outbound,ruleTag:$ruleTag}] end
    )' "$CONFIG_FILE" >"$tmp"
  _stage_local_outbound "$tmp" "$selected_local_ip" || { rm -f "$tmp"; return 1; }
  XRAYCTL_QUIET_CONFIG_APPLIED=1 state_apply_candidate_file "$tmp" apply_candidate || return
  info "入站 ${inbound} 已使用出站 $(_outbound_display_name "$outbound")。"
}

remove_inbound_default_outbound() {
  ensure_runtime_dependencies outbound-inbound-unset; ensure_config
  local inbound=${1-} rule_tag tmp
  [[ -n $inbound ]] || select_inbound inbound '^(vless|shadowsocks|socks|http)$' || return 1
  inbound_exists "$inbound" || die "找不到入站：$inbound"
  _outbound_check_inbound_default_scope "$inbound" || return 1
  rule_tag="xrayctl-outbound:${inbound}"
  tmp=$(temp_file) || return 1
  jq --arg ruleTag "$rule_tag" '.routing.rules |= map(select((.ruleTag // "")!=$ruleTag))' "$CONFIG_FILE" >"$tmp" || { rm -f "$tmp"; return 1; }
  XRAYCTL_QUIET_CONFIG_APPLIED=1 state_apply_candidate_file "$tmp" apply_candidate || return 1
  info "已取消入站 ${inbound} 的默认出站；未设置用户默认出站的用户将使用 Xray 原生默认出站。"
}

# User routing is stored in the same Xray routing.rules array as the inbound
# rules. Keep these functions next to the existing domain rule implementation
# so template reconciliation and outbound deletion can recognize the tags.
_outbound_user_identity() {
  local __var=$1 inbound=$2 label=$3 protocol resolved_identity identity_count
  protocol=$(jq -r --arg inbound "$inbound" '.inbounds[]? | select(.tag==$inbound) | .protocol' "$CONFIG_FILE") || return 1
  case $protocol in
    vless|shadowsocks)
      resolved_identity=$(jq -r --arg inbound "$inbound" --arg user_label "$label" \
        '.inbounds[]? | select(.tag==$inbound) | .settings.clients[]? | select((.xrayctlLabel // .email)==$user_label) | .email // empty' "$CONFIG_FILE") || return 1
      [[ -n $resolved_identity ]] || { warn "该用户没有 Xray email 身份，无法安全添加用户路由。"; return 1; }
      ;;
    socks)
      jq -e --arg inbound "$inbound" '.inbounds[]? | select(.tag==$inbound and .protocol=="socks" and .settings.auth=="password")' "$CONFIG_FILE" >/dev/null || { warn "无认证 SOCKS5 入站不支持用户路由。"; return 1; }
      resolved_identity=$(jq -r --arg inbound "$inbound" --arg user_label "$label" '.inbounds[]? | select(.tag==$inbound) | (.settings.accounts // .settings.users // [])[]? | select(.user==$user_label) | .user' "$CONFIG_FILE") || return 1
      ;;
    http)
      resolved_identity=$(jq -r --arg inbound "$inbound" --arg user_label "$label" '.inbounds[]? | select(.tag==$inbound) | (.settings.accounts // .settings.users // [])[]? | select(.user==$user_label) | .user' "$CONFIG_FILE") || return 1
      ;;
    *) warn "${protocol:-该协议} 入站不支持用户级出站规则。"; return 1;;
  esac
  [[ -n $resolved_identity ]] || { warn "找不到入站 ${inbound} 的用户 ${label}。"; return 1; }
  identity_count=$(jq -r --arg inbound "$inbound" --arg identity "$resolved_identity" '
    [.inbounds[]? | select(.tag==$inbound) |
      if (.protocol=="vless" or .protocol=="shadowsocks") then [.settings.clients[]? | select(.email==$identity)]
      else [(.settings.accounts // .settings.users // [])[]? | select(.user==$identity)] end] | flatten | length
  ' "$CONFIG_FILE") || return 1
  [[ $identity_count == 1 ]] || { warn "该入站中的用户身份不唯一，拒绝创建可能同时匹配多个用户的规则。"; return 1; }
  printf -v "$__var" '%s' "$resolved_identity"
}

_outbound_user_rules_safe() {
  local inbound=$1
  # Xray routing is first-match. Refuse to guess what an unowned rule means,
  # and refuse managed rules whose current order would make user rules bypass
  # quota/security rules or put the inbound fallback before public domains.
  jq -e --arg inbound "$inbound" '
    def tag: (.ruleTag // "");
    def scoped:
      ((.inboundTag|type)!="array" or ((.inboundTag|index($inbound))!=null));
    def known_managed:
      (((tag|startswith("xrayctl-user-limit:")) or (tag|startswith("xrayctl-user-outbound:")) or
        (tag|startswith("xrayctl-user-domain:")) or (tag|startswith("xrayctl-domain:")) or
        (tag|startswith("xrayctl-v6:")) or
        (tag==("xrayctl-outbound:"+$inbound))) and .inboundTag==[$inbound]) or
      (tag|startswith("xrayctl-security:")) or
      (.outboundTag=="blocked" and ((.ip // [])==["geoip:private"] or (.protocol // [])==["bittorrent"]));
    def public_rule:
      (tag|startswith("xrayctl-domain:")) and .inboundTag==[$inbound];
    def inbound_fallback:
      tag==("xrayctl-outbound:"+$inbound) and .inboundTag==[$inbound];
    def protected_rule:
      (((tag|startswith("xrayctl-user-limit:")) and .inboundTag==[$inbound]) or
       (tag|startswith("xrayctl-security:")) or
       (.outboundTag=="blocked" and ((.ip // [])==["geoip:private"] or (.protocol // [])==["bittorrent"])));
    (.routing.rules // []) as $rules |
    ([ $rules[] | select((known_managed|not) and scoped)]) as $unknown |
    ([range(0;($rules|length)) as $i | select($rules[$i]|public_rule) | $i]) as $public |
    ([range(0;($rules|length)) as $i | select($rules[$i]|inbound_fallback) | $i]) as $fallback |
    ([range(0;($rules|length)) as $i | select($rules[$i]|protected_rule) | $i]) as $protected |
    ([($public[0] // ($rules|length)),($fallback[0] // ($rules|length))] | min) as $boundary |
    (($unknown|length)==0) and
    (($public|length)==0 or ($fallback|length)==0 or all($public[]; . < $fallback[0])) and
    all($protected[]; . < $boundary)
  ' "$CONFIG_FILE" >/dev/null || {
    warn "该入站存在无法安全调整的自定义路由或托管规则顺序；为保留现有语义，拒绝修改用户路由。"
    return 1
  }
}

_outbound_user_rebuild_rules() {
  local input=$1 output=$2 inbound=$3
  jq --arg inbound "$inbound" '
    def xrayctl_domain_rule:
      type=="object" and ((.ruleTag // "")|type)=="string" and ((.ruleTag // "")|startswith("xrayctl-domain:"));
    def xrayctl_user_outbound_rule:
      ((.ruleTag // "")|type)=="string" and ((.ruleTag // "")|startswith("xrayctl-user-outbound:"));
    def xrayctl_user_domain_rule:
      ((.ruleTag // "")|type)=="string" and ((.ruleTag // "")|startswith("xrayctl-user-domain:"));
    def is_personal:
      xrayctl_user_domain_rule and ((.inboundTag // [])==[$inbound]);
    def is_managed_default:
      xrayctl_user_outbound_rule and ((.inboundTag // [])==[$inbound]);
    def is_public:
      xrayctl_domain_rule and ((.inboundTag // [])==[$inbound]);
    def is_inbound_default:
      ((.ruleTag // "")==("xrayctl-outbound:"+$inbound));
    def specificity:
      (.domain[0] // "") as $d |
      (if ($d|startswith("full:")) then $d[5:] elif ($d|startswith("domain:")) then $d[7:] else "" end) as $name |
      [-(($name|split(".")|length)), (if ($d|startswith("full:")) then 0 else 1 end), $name];
    .routing=(.routing // {domainStrategy:"IPIfNonMatch",rules:[]}) |
    (.routing.rules // []) as $rules |
    ([$rules[] | select(is_personal)] | sort_by(specificity)) as $personal |
    ([$rules[] | select(is_managed_default)]) as $user_defaults |
    [$rules[] | select((is_personal or is_managed_default)|not)] as $base |
    # Preserve legacy inbound domain rules and the inbound fallback. Place
    # user domain rules before them and user defaults after them.
    ([$base[]] as $b |
      ([range(0;($b|length)) as $i | select(($b[$i]|is_public) or ($b[$i]|is_inbound_default)) | $i] | .[0] // ($b|length)) as $public_at |
      ([range(0;($b|length)) as $i | select($b[$i]|is_inbound_default) | $i] | .[0] // ($b|length)) as $default_at |
      [$b[0:$public_at][]] + $personal + [$b[$public_at:$default_at][]] + $user_defaults + [$b[$default_at:][]]
    ) as $ordered |
    .routing.rules=$ordered
  ' "$input" >"$output"
}

# User template bindings are metadata; generated rules remain scoped to one
# inbound and one Xray identity. Direct user rules take precedence on overlap.
_rebuild_user_template_config() {
  local input=$1 output=$2 metadata=$3 inbound tmp current resolved
  while IFS= read -r inbound; do
    [[ -z $inbound ]] || _outbound_user_rules_safe "$inbound" || return 1
  done < <(jq -r --slurpfile meta "$metadata" '
    ([.routing.rules[]? | select((.template // "")!="" and ((.ruleTag // "")|startswith("xrayctl-user-domain:"))) | .inboundTag[0]] +
     [$meta[0].domainTemplates.userBindings[]?.inbound]) | unique[]' "$input")
  tmp=$(temp_file) || return 1
  resolved=$(temp_file) || { rm -f "$tmp"; return 1; }
  if ! _state_resolve_user_template_bindings "$input" "$metadata" >"$resolved"; then
    rm -f "$tmp" "$resolved"
    return 1
  fi
  jq --slurpfile meta "$resolved" "$OUTBOUND_USER_MATCH_JQ"'
    (.routing.rules // []) as $old |
    [$old[] | select((((.ruleTag // "")|startswith("xrayctl-user-domain:")) and (.template // "")!="")|not)] as $base |
    ([ $meta[0].domainTemplates.userBindings[]? as $b |
      ($meta[0].domainTemplates.templates[]? | select(.name==$b.template)) as $t |
      (($t.exact[]? | "full:"+.), ($t.suffix[]? | "domain:"+.)) as $domain |
      {inbound:$b.inbound,user:$b.user,domain:$domain,template:$b.template,outbound:$b.outbound}
    ] | group_by([.inbound,.user,.domain]) | map(.[-1])) as $desired |
    .routing=(.routing // {domainStrategy:"IPIfNonMatch",rules:[]}) |
    .routing.rules=($base + [ $desired[] as $d |
      select(any($base[]; user_rule("xrayctl-user-domain:";$d.inbound;$d.user) and .domain==[$d.domain])|not) |
      {type:"field",inboundTag:[$d.inbound],user:[$d.user],domain:[$d.domain],outboundTag:$d.outbound,
       ruleTag:("xrayctl-user-domain:template:"+([$d.inbound,$d.user,$d.domain]|@json|@base64)),template:$d.template}
    ])' "$input" >"$tmp" || { rm -f "$tmp" "$resolved"; return 1; }
  rm -f "$resolved"
  current=$tmp
  while IFS= read -r inbound; do
    [[ -n $inbound ]] || continue
    tmp=$(temp_file) || { rm -f "$current"; return 1; }
    _outbound_user_rebuild_rules "$current" "$tmp" "$inbound" || { rm -f "$current" "$tmp"; return 1; }
    rm -f "$current"
    current=$tmp
  done < <(jq -r --slurpfile meta "$metadata" '
    ([.routing.rules[]? | select((.template // "")!="" and ((.ruleTag // "")|startswith("xrayctl-user-domain:"))) | .inboundTag[0]] +
     [$meta[0].domainTemplates.userBindings[]?.inbound]) | unique[]' "$input")
  cp "$current" "$output"
  rm -f "$current"
}

user_template_apply() {
  ensure_runtime_dependencies outbound-user-template; ensure_config; ensure_meta
  local inbound=$1 label=$2 name=$3 outbound=$4 local_ip=${5-} identity meta_candidate candidate display_outbound
  inbound_require_supported_configuration "$inbound"
  _outbound_user_identity identity "$inbound" "$label" || return 1
  domain_template_exists "$name" || die "找不到模板：$name"
  [[ -n $local_ip ]] || outbound_exists "$outbound" || die "找不到出站：$outbound"
  _outbound_user_rules_safe "$inbound" || return 1
  meta_candidate=$(temp_file); candidate=$(temp_file)
  _state_resolve_user_template_bindings "$CONFIG_FILE" "$META_FILE" |
    jq --arg inbound "$inbound" --arg user "$identity" --arg name "$name" --arg outbound "$outbound" '
    .domainTemplates.userBindings = ([.domainTemplates.userBindings[]? |
      select(.inbound!=$inbound or .user!=$user or .template!=$name)] +
      [{inbound:$inbound,user:$user,template:$name,outbound:$outbound}])' >"$meta_candidate" || { rm -f "$meta_candidate" "$candidate"; return 1; }
  _rebuild_user_template_config "$CONFIG_FILE" "$candidate" "$meta_candidate" || { rm -f "$meta_candidate" "$candidate"; return 1; }
  _stage_local_outbound "$candidate" "$local_ip" || { rm -f "$meta_candidate" "$candidate"; return 1; }
  display_outbound=${local_ip:-$(_outbound_display_name "$outbound")}
  _commit_template_change "$candidate" "$meta_candidate" "已为用户 ${label} 应用模板 ${name}，出站为 ${display_outbound}。"
}

user_template_remove() {
  ensure_runtime_dependencies outbound-user-template; ensure_config; ensure_meta
  local inbound=$1 label=$2 name=$3 identity meta_candidate candidate
  _outbound_user_identity identity "$inbound" "$label" || return 1
  _outbound_user_rules_safe "$inbound" || return 1
  meta_candidate=$(temp_file); candidate=$(temp_file)
  _state_resolve_user_template_bindings "$CONFIG_FILE" "$META_FILE" |
    jq --arg inbound "$inbound" --arg user "$identity" --arg name "$name" '
    .domainTemplates.userBindings = [.domainTemplates.userBindings[]? |
      select(.inbound!=$inbound or .user!=$user or .template!=$name)]' >"$meta_candidate" || { rm -f "$meta_candidate" "$candidate"; return 1; }
  _rebuild_user_template_config "$CONFIG_FILE" "$candidate" "$meta_candidate" || { rm -f "$meta_candidate" "$candidate"; return 1; }
  _commit_template_change "$candidate" "$meta_candidate" "已移除用户 ${label} 的模板 ${name}。"
}

_outbound_user_commit_if_changed() {
  local candidate=$1 message=$2 current_json candidate_json
  OUTBOUND_USER_NO_CHANGE=0
  current_json=$(jq -cS . "$CONFIG_FILE") || { rm -f "$candidate"; return 1; }
  candidate_json=$(jq -cS . "$candidate") || { rm -f "$candidate"; return 1; }
  if [[ $current_json == "$candidate_json" ]]; then
    rm -f "$candidate"
    OUTBOUND_USER_NO_CHANGE=1
    info "$message"
    return 0
  fi
  XRAYCTL_QUIET_CONFIG_APPLIED=1 state_apply_candidate_file "$candidate" apply_candidate
}

# Managed rules can retain aliases or several exact identities after migration.
# shellcheck disable=SC2016
readonly OUTBOUND_USER_MATCH_JQ='
  def user_rule($prefix; $scope; $id):
    ((.ruleTag // "") | startswith($prefix)) and
    .inboundTag==[$scope] and $id!="" and any(.user[]?; .==$id);
  def replace_user_term($id; $replacement):
    .user |= (map(if .!=$id then . elif $replacement=="" then empty else $replacement end) |
      reduce .[] as $term ([]; if index($term)==null then .+[$term] else . end)) |
    select(.user|length>0);
  def managed_user_rule($scope; $id):
    user_rule("xrayctl-user-outbound:";$scope;$id) or user_rule("xrayctl-user-domain:";$scope;$id);
'
# shellcheck disable=SC2016
readonly OUTBOUND_USER_DEFAULT_JQ="$OUTBOUND_USER_MATCH_JQ"'
  def user_default: user_rule("xrayctl-user-outbound:";$inbound;$identity);
  def without_user_default:
    if user_default then replace_user_term($identity;"") else . end;
'

_outbound_user_default() {
  jq -r --arg inbound "$1" --arg identity "$2" "$OUTBOUND_USER_DEFAULT_JQ"'
    [.routing.rules[]? | select(user_default) | .outboundTag][0] // empty
  ' "$CONFIG_FILE"
}

outbound_user_default_set() {
  ensure_runtime_dependencies outbound-user-set; ensure_config
  local inbound=${1-} label=${2-} outbound=${3-} identity id existing_count current_outbound defaults candidate tmp local_ip='' display_outbound
  [[ -n $inbound && -n $label ]] || die "用法：xrayctl outbound user set <入站> <用户> <出站>"
  inbound_exists "$inbound" || die "找不到入站：$inbound"
  inbound_require_supported_configuration "$inbound"
  client_label_exists "$inbound" "$label" || die "找不到入站 ${inbound} 的用户 ${label}。"
  _outbound_user_identity identity "$inbound" "$label" || return 1
  [[ -n $outbound ]] || select_outbound outbound 1 1 local_ip 0 "$inbound" || return 1
  if [[ $outbound == '@inherit' ]]; then
    _outbound_user_default_unset_locked "$inbound" "$label"
    return $?
  fi
  [[ -n $local_ip ]] || _resolve_outbound_reference outbound "$outbound" || [[ $outbound == direct ]] || die "找不到出站：$outbound"
  defaults=$(jq -r --arg inbound "$inbound" --arg identity "$identity" "$OUTBOUND_USER_DEFAULT_JQ"'
    [.routing.rules[]? | select(user_default)] as $matches |
    [($matches|length), ($matches[0].outboundTag // ""),
      ([$matches[] | select(.user==[$identity]) | .ruleTag | ltrimstr("xrayctl-user-outbound:")][0] // "")] |
    @tsv
  ' "$CONFIG_FILE") || return 1
  IFS=$'\t' read -r existing_count current_outbound id <<<"$defaults"
  if [[ $existing_count == 1 && $current_outbound == "$outbound" ]]; then
    info "用户 ${label} 的默认出站已是 $(_outbound_display_name "$outbound")。"
    return 0
  fi
  _outbound_user_rules_safe "$inbound" || return 1
  [[ -n $id ]] || id=$(random_hex 12)
  candidate=$(temp_file) || return 1
  jq --arg inbound "$inbound" --arg identity "$identity" --arg outbound "$outbound" \
    --arg ruleTag "xrayctl-user-outbound:${id}" "$OUTBOUND_USER_DEFAULT_JQ"'
    .routing=(.routing // {domainStrategy:"IPIfNonMatch",rules:[]}) |
    .routing.rules=([.routing.rules[]? | without_user_default] +
      [{type:"field",inboundTag:[$inbound],user:[$identity],outboundTag:$outbound,ruleTag:$ruleTag}])
  ' "$CONFIG_FILE" >"$candidate" || { rm -f "$candidate"; return 1; }
  _stage_local_outbound "$candidate" "$local_ip" || { rm -f "$candidate"; return 1; }
  tmp=$(temp_file) || { rm -f "$candidate"; return 1; }
  _outbound_user_rebuild_rules "$candidate" "$tmp" "$inbound" || { rm -f "$candidate" "$tmp"; return 1; }
  rm -f "$candidate"
  display_outbound=${local_ip:-$(_outbound_display_name "$outbound")}
  _outbound_user_commit_if_changed "$tmp" "用户 ${label} 的默认出站已是 ${display_outbound}。" || return 1
  ((OUTBOUND_USER_NO_CHANGE == 0)) || return 0
  info "已设置用户 ${label} 默认出站为 ${display_outbound}。"
}

outbound_user_list() {
  ensure_config
  local inbound=${1-} row
  [[ -n $inbound ]] || die "用法：xrayctl outbound user list <入站>"
  inbound_exists "$inbound" || die "找不到入站：$inbound"
  jq -r --arg inbound "$inbound" "$OUTBOUND_USER_OVERVIEW_JQ"'
    "入站：\($inbound) | 入站默认：\($fallback)",
    ($users[] | select(.name!="") | .id as $id |
      if $id=="" then "missing"
      elif $counts.ids[$id]!=1 or $counts.names[.name]!=1 then "duplicate"
      else
        ($routes[$id].out // "") as $out |
        [.name,(if $out=="" then "继承入站" else $out|display end),
         (if $out=="" then "是" else "否" end),($routes[$id].count // 0)] | join("\t")
      end)
  ' "$CONFIG_FILE" | while IFS= read -r row; do
    # Every data row contains tabs. Keep diagnostics off the CLI data stream.
    case $row in
      missing) warn "该用户没有 Xray email 身份，无法安全添加用户路由。" ;;
      duplicate) warn "该入站中的用户身份不唯一，拒绝创建可能同时匹配多个用户的规则。" ;;
      *) printf '%s\n' "$row" ;;
    esac
  done
}

outbound_user_default_unset() {
  ensure_runtime_dependencies outbound-user-unset; ensure_config
  _outbound_user_default_unset_locked "$@"
}

_outbound_user_default_unset_locked() {
  local inbound=${1-} label=${2-} identity tmp
  [[ -n $inbound && -n $label ]] || die "用法：xrayctl outbound user unset <入站> <用户>"
  inbound_exists "$inbound" || die "找不到入站：$inbound"
  client_label_exists "$inbound" "$label" || die "找不到入站 ${inbound} 的用户 ${label}。"
  _outbound_user_identity identity "$inbound" "$label" || return 1
  tmp=$(temp_file) || return 1
  jq --arg inbound "$inbound" --arg identity "$identity" "$OUTBOUND_USER_DEFAULT_JQ"'
    .routing.rules |= map(without_user_default)
  ' "$CONFIG_FILE" >"$tmp" || { rm -f "$tmp"; return 1; }
  _outbound_user_commit_if_changed "$tmp" "${inbound} / ${label} 没有独立默认出站。" || return 1
  ((OUTBOUND_USER_NO_CHANGE == 0)) || return 0
  info "已取消 ${inbound} / ${label} 的独立默认出站。"
}

outbound_user_domain_add() {
  ensure_runtime_dependencies outbound-user-rule-add; ensure_config
  local inbound=${1-} label=${2-} match=${3-} domains_input=${4-} outbound=${5-} local_ip=${6-}
  local identity normalized domain domains_json existing rule_tag rule rules_json='[]' candidate tmp
  local -a domains=()
  [[ -n $inbound && -n $label && -n $match && -n $domains_input && -n $outbound ]] || die "用法：xrayctl outbound user rule add <入站> <用户> <suffix|exact> <域名[,域名...]> <出站>"
  case $match in suffix|exact) ;; *) die "匹配方式只能是 suffix 或 exact。";; esac
  inbound_exists "$inbound" || die "找不到入站：$inbound"
  inbound_require_supported_configuration "$inbound"
  client_label_exists "$inbound" "$label" || die "找不到入站 ${inbound} 的用户 ${label}。"
  _outbound_user_identity identity "$inbound" "$label" || return 1
  [[ -n $local_ip ]] || outbound_exists "$outbound" || [[ $outbound == direct || $outbound == blocked ]] || die "找不到出站：$outbound"
  normalized=$(_normalize_domain_list "$domains_input") || return 1
  while IFS= read -r domain; do [[ -n $domain ]] && domains+=("$domain"); done <<<"$normalized"
  domains_json=$(printf '%s\n' "${domains[@]}" | jq -Rsc 'split("\n")|map(select(length>0))|unique') || return 1
  existing=$(jq -r --arg inbound "$inbound" --arg identity "$identity" --arg match "$match" --argjson domains "$domains_json" "$OUTBOUND_USER_MATCH_JQ"'
    [.routing.rules[]? | select(user_rule("xrayctl-user-domain:";$inbound;$identity)) | .domain[0] as $d |
      select(any($domains[]; $d==((if $match=="suffix" then "domain:" else "full:" end)+.))) |
      if $match=="suffix" then $d[7:] else $d[5:] end] | unique | join(",")
  ' "$CONFIG_FILE") || return 1
  [[ -z $existing ]] || { warn "已跳过该用户已有规则：${existing}"; }
  for domain in "${domains[@]}"; do
    [[ ,$existing, != *,${domain},* ]] || continue
    while :; do
      rule_tag="xrayctl-user-domain:$(random_hex 12)"
      if ! jq -e --arg ruleTag "$rule_tag" --argjson rules "$rules_json" \
        '([.routing.rules[]?, $rules[]] | any(.[]?; .ruleTag==$ruleTag))' "$CONFIG_FILE" >/dev/null 2>&1; then break; fi
    done
    rule=$(jq -n --arg inbound "$inbound" --arg identity "$identity" --arg match "$match" \
      --arg domain "$domain" --arg outbound "$outbound" --arg ruleTag "$rule_tag" '
      {type:"field",inboundTag:[$inbound],user:[$identity],
       domain:(if $match=="suffix" then ["domain:"+$domain] else ["full:"+$domain] end),
       outboundTag:$outbound,ruleTag:$ruleTag}') || return 1
    rules_json=$(jq -n -c --argjson rules "$rules_json" --argjson rule "$rule" '$rules+[$rule]') || return 1
  done
  [[ $rules_json != '[]' ]] || { info "没有需要添加的新域名规则。"; return 0; }
  _outbound_user_rules_safe "$inbound" || return 1
  candidate=$(temp_file) || return 1
  jq --argjson rules "$rules_json" '.routing=(.routing // {rules:[]}) | .routing.rules += $rules' \
    "$CONFIG_FILE" >"$candidate" || { rm -f "$candidate"; return 1; }
  _stage_local_outbound "$candidate" "$local_ip" || { rm -f "$candidate"; return 1; }
  tmp=$(temp_file) || { rm -f "$candidate"; return 1; }
  _outbound_user_rebuild_rules "$candidate" "$tmp" "$inbound" || { rm -f "$candidate" "$tmp"; return 1; }
  rm -f "$candidate"
  _outbound_user_commit_if_changed "$tmp" "${inbound} / ${label} 的域名规则没有变化。" >/dev/null || return 1
  info "已更新 ${inbound} / ${label} 的专属域名分流。"
}

outbound_user_domain_list() {
  local inbound=${1-} label=${2-} identity
  ensure_config
  [[ -n $inbound && -n $label ]] || die "用法：xrayctl outbound user rule list <入站> <用户>"
  _outbound_user_identity identity "$inbound" "$label" || return 1
  jq -r --arg inbound "$inbound" --arg identity "$identity" "$OUTBOUND_USER_MATCH_JQ"'
    [.routing.rules[]? | select(user_rule("xrayctl-user-domain:";$inbound;$identity)) |
      [(.domain[0] // ""),(.outboundTag // ""),(.ruleTag // "")]][] | @tsv
  ' "$CONFIG_FILE" \
    | while IFS=$'\t' read -r domain outbound rule_tag; do
        case $domain in full:*) domain=${domain#full:}; printf '精确域名 %s → %s [%s]\n' "$domain" "$outbound" "$rule_tag";;
          domain:*) domain=${domain#domain:}; printf '域名及子域名 %s → %s [%s]\n' "$domain" "$outbound" "$rule_tag";; esac
      done
}

outbound_user_domain_delete() {
  ensure_runtime_dependencies outbound-user-rule-delete; ensure_config
  local inbound=${1-} label=${2-} match=${3-} domains_input=${4-} identity normalized domain domains_json tmp rebuilt
  [[ -n $inbound && -n $label && -n $match && -n $domains_input ]] || die "用法：xrayctl outbound user rule delete <入站> <用户> <suffix|exact> <域名[,域名...]>"
  case $match in suffix|exact) ;; *) die "匹配方式只能是 suffix 或 exact。";; esac
  _outbound_user_identity identity "$inbound" "$label" || return 1
  normalized=$(_normalize_domain_list "$domains_input") || return 1
  domains_json=$(printf '%s\n' "$normalized" | jq -Rsc 'split("\n")|map(select(length>0))|unique') || return 1
  if jq -e --arg inbound "$inbound" --arg identity "$identity" --arg match "$match" --argjson domains "$domains_json" "$OUTBOUND_USER_MATCH_JQ"'
    any(.routing.rules[]?; . as $rule |
      user_rule("xrayctl-user-domain:";$inbound;$identity) and (.template // "")!="" and
      any($domains[]; . as $domain | $rule.domain[0]==((if $match=="suffix" then "domain:" else "full:" end)+$domain)))' "$CONFIG_FILE" >/dev/null; then
    warn "所选域名属于用户模板，请在模板库修改域名；变更会同步到应用该模板的用户。"
    return 1
  fi
  tmp=$(temp_file) || return 1
  jq --arg inbound "$inbound" --arg identity "$identity" --arg match "$match" --argjson domains "$domains_json" "$OUTBOUND_USER_MATCH_JQ"'
    .routing.rules |= map(. as $rule |
      if user_rule("xrayctl-user-domain:";$inbound;$identity) and
        any($domains[]; $rule.domain[0]==((if $match=="suffix" then "domain:" else "full:" end)+.))
      then replace_user_term($identity;"") else . end)
  ' "$CONFIG_FILE" >"$tmp" || { rm -f "$tmp"; return 1; }
  ensure_meta
  rebuilt=$(temp_file) || { rm -f "$tmp"; return 1; }
  _rebuild_user_template_config "$tmp" "$rebuilt" "$META_FILE" || { rm -f "$tmp" "$rebuilt"; return 1; }
  rm -f "$tmp"; tmp=$rebuilt
  _outbound_user_commit_if_changed "$tmp" "${inbound} / ${label} 的域名规则没有变化。" || return 1
  ((OUTBOUND_USER_NO_CHANGE == 0)) || return 0
  info "已删除 ${inbound} / ${label} 指定类型的匹配域名规则。"
}

outbound_user_restore() {
  local inbound=${1-} label=${2-} assume_yes=${3:-0} identity defaults rules tmp
  [[ $assume_yes != --yes ]] || assume_yes=1
  [[ -n $inbound && -n $label ]] || die "用法：xrayctl outbound user restore <入站> <用户> [--yes]"
  if [[ ! -t 0 && $assume_yes != 1 ]]; then
    error "非交互恢复继承必须显式添加 --yes；未修改用户路由。"
    return 2
  fi
  ensure_runtime_dependencies outbound-user-restore; ensure_config
  inbound_exists "$inbound" || die "找不到入站：$inbound"
  client_label_exists "$inbound" "$label" || die "找不到入站 ${inbound} 的用户 ${label}。"
  _outbound_user_identity identity "$inbound" "$label" || return 1
  defaults=$(jq -r --arg inbound "$inbound" --arg identity "$identity" "$OUTBOUND_USER_DEFAULT_JQ"'
    [.routing.rules[]? | select(user_default) | .outboundTag] | unique | join(",")
  ' "$CONFIG_FILE")
  rules=$(jq -r --arg inbound "$inbound" --arg identity "$identity" "$OUTBOUND_USER_MATCH_JQ"'
    [.routing.rules[]? | select(user_rule("xrayctl-user-domain:";$inbound;$identity)) |
      if (.domain[0]|startswith("full:")) then .domain[0][5:] else .domain[0][7:] end] | unique | join(",")
  ' "$CONFIG_FILE")
  printf '即将删除用户 %s 的独立默认出站：%s\n' "$label" "${defaults:-无}"
  printf '即将删除用户 %s 的专属域名规则：%s\n' "$label" "${rules:-无}"
  [[ $assume_yes == 1 ]] || confirm "恢复继承入站规则？" N || return 0
  tmp=$(temp_file) || return 1
  jq --arg inbound "$inbound" --arg identity "$identity" "$OUTBOUND_USER_DEFAULT_JQ"'
    .routing.rules |= map(if managed_user_rule($inbound;$identity) then replace_user_term($identity;"") else . end)
  ' "$CONFIG_FILE" >"$tmp" || { rm -f "$tmp"; return 1; }
  XRAYCTL_QUIET_CONFIG_APPLIED=1 state_apply_candidate_file "$tmp" state_commit_user_template_identity "$inbound" "$identity" "" || return 1
  info "${inbound} / ${label} 已恢复继承入站路由。"
}

_normalize_domain_input() {
  local __var=$1 candidate
  candidate=$(printf '%s' "${2-}" | tr '[:upper:]' '[:lower:]')
  if [[ $candidate == \*.* ]]; then
    # shellcheck disable=SC1111
    warn "请输入 ${candidate#\*.}，并选择“域名及所有子域名”。"
    return 1
  fi
  validate_domain "$candidate" || {
    warn "域名格式无效，请输入类似 openai.com 的域名。"
    return 1
  }
  printf -v "$__var" '%s' "$candidate"
}

_normalize_domain_list() {
  local raw=$1 candidate normalized
  local -a candidates=()

  [[ $raw != ,* && $raw != *, && $raw != *,,* ]] || {
    warn "域名列表中不能有空项，请使用英文逗号分隔。"
    return 1
  }
  IFS=',' read -r -a candidates <<<"$raw"
  ((${#candidates[@]} > 0)) || return 1

  for candidate in "${candidates[@]}"; do
    candidate="${candidate#"${candidate%%[![:space:]]*}"}"
    candidate="${candidate%"${candidate##*[![:space:]]}"}"
    [[ -n $candidate ]] || {
      warn "域名列表中不能有空项，请使用英文逗号分隔。"
      return 1
    }
    _normalize_domain_input normalized "$candidate" || return 1
    printf '%s\n' "$normalized"
  done
}

prompt_domain_list() {
  local __var=$1 prompt=$2 input_val
  while true; do
    prompt_value input_val "$prompt" || return 1
    if _normalize_domain_list "$input_val" >/dev/null; then
      printf -v "$__var" '%s' "$input_val"
      return 0
    fi
  done
}

_meta_template_remove_user_bindings() {
  local current=$1 candidate=$2 outbound=$3
  jq --arg tag "$outbound" '
    .domainTemplates = (.domainTemplates // {templates:[],userBindings:[]}) |
    .domainTemplates.userBindings = [.domainTemplates.userBindings[]? | select(.outbound != $tag)] |
    .domainTemplates.bindings = [.domainTemplates.bindings[]? | select(.outbound != $tag)]' \
    "$current" >"$candidate"
}

delete_outbound() {
  ensure_runtime_dependencies outbound-delete; ensure_config; ensure_meta
  local tag=${1-} tmp rebuilt default_refs legacy_domain_refs user_default_refs user_domain_refs custom_refs template_refs meta_candidate=""
  [[ -n $tag ]] || select_outbound tag 0 0 || return
  outbound_exists "$tag" || die "找不到出站：$tag"
  [[ $tag != direct && $tag != blocked ]] || { warn "${tag} 出站不能删除。"; return 0; }

  default_refs=$(jq -r --arg tag "$tag" '
    [.routing.rules[]? |
      select(.outboundTag==$tag and (.ruleTag|type)=="string" and (.ruleTag|startswith("xrayctl-outbound:")))] | length' "$CONFIG_FILE")
  legacy_domain_refs=$(jq -r --arg tag "$tag" '
    [.routing.rules[]? |
      select(.outboundTag==$tag and (.ruleTag|type)=="string" and (.ruleTag|startswith("xrayctl-domain:")))] | length' "$CONFIG_FILE")
  user_default_refs=$(jq -r --arg tag "$tag" '[.routing.rules[]? | select(.outboundTag==$tag and ((.ruleTag // "")|startswith("xrayctl-user-outbound:")))] | length' "$CONFIG_FILE")
  user_domain_refs=$(jq -r --arg tag "$tag" '[.routing.rules[]? | select(.outboundTag==$tag and ((.ruleTag // "")|startswith("xrayctl-user-domain:")))] | length' "$CONFIG_FILE")
  custom_refs=$(jq -r --arg tag "$tag" '
    [.routing.rules[]? |
      select(.outboundTag==$tag) |
      select(
        ((.ruleTag|type)!="string") or
        (((.ruleTag|startswith("xrayctl-outbound:"))|not) and
         ((.ruleTag|startswith("xrayctl-domain:"))|not) and
         ((.ruleTag|startswith("xrayctl-user-outbound:"))|not) and
         ((.ruleTag|startswith("xrayctl-user-domain:"))|not))
      )] | length' "$CONFIG_FILE")
  template_refs=$(jq -r --arg tag "$tag" '[.domainTemplates.userBindings[]?, .domainTemplates.bindings[]? | select(.outbound==$tag)] | length' "$META_FILE")
  if ((custom_refs > 0)); then
    die "该出站仍被自定义路由规则引用，请先在完整配置中处理。"
  fi
  # A pair may outlive its last domain. Remove unused wrappers with the
  # proxy while protecting active routes and empty template bindings.
  local wrappers
  wrappers=$(jq -c --arg tag "$tag" '[.outbounds[]? | select(.xrayctlPrefer6!=null and
    .streamSettings.sockopt.dialerProxy==$tag) | .tag]' "$CONFIG_FILE") || return 1
  if [[ $wrappers != '[]' ]] && jq -e --argjson pairs "$wrappers" --slurpfile meta "$META_FILE" '
    any(.routing.rules[]?.outboundTag, $meta[0].domainTemplates.bindings[]?.outbound,
        $meta[0].domainTemplates.userBindings[]?.outbound, .outbounds[]?.streamSettings.sockopt.dialerProxy,
        .outbounds[]?.proxySettings.tag; . as $t | $t!=null and ($pairs|index($t))!=null)
  ' "$CONFIG_FILE" >/dev/null; then
    warn "该代理仍用于 IPv4 回退，请先修改对应域名规则或模板。"; return 1
  fi
  if jq -e --arg tag "$tag" '
    any(.outbounds[]?; .tag!=$tag and .xrayctlPrefer6==null and
      (.proxySettings.tag==$tag or .streamSettings.sockopt.dialerProxy==$tag))
  ' "$CONFIG_FILE" >/dev/null; then
    die "该出站仍被其他出站用作代理或拨号链路，请先修改依赖它的出站。"
  fi
  if ((default_refs > 0 || legacy_domain_refs > 0 || user_default_refs > 0 || user_domain_refs > 0 || template_refs > 0)); then
    warn "出站 ${tag} 仍被引用：入站默认 ${default_refs}，旧入站域名规则 ${legacy_domain_refs}，用户默认 ${user_default_refs}，用户域名 ${user_domain_refs}，用户模板 ${template_refs}。"
    confirm "继续删除出站 ${tag}？" N || return 0
  else
    confirm "删除出站 ${tag}？" N || return 0
  fi
  tmp=$(temp_file)
  jq --arg tag "$tag" --argjson pairs "$wrappers" '
    .outbounds |= map(select(.tag!=$tag and (.tag as $t | ($pairs|index($t))==null))) |
    .routing.rules=((.routing.rules // []) | map(select(.outboundTag!=$tag)))' "$CONFIG_FILE" >"$tmp"
  if ((template_refs > 0)); then
    meta_candidate=$(temp_file)
    _meta_template_remove_user_bindings "$META_FILE" "$meta_candidate" "$tag" || {
      rm -f "$tmp" "$meta_candidate"
      return 1
    }
    _rebuild_user_template_bindings_config rebuilt "$meta_candidate" "$tmp" || { rm -f "$tmp" "$meta_candidate"; return 1; }
    rm -f "$tmp"; tmp=$rebuilt
    XRAYCTL_QUIET_CONFIG_APPLIED=1 state_commit_candidate_with_metadata "$tmp" "$meta_candidate" || return
    rm -f "$meta_candidate"
  else
    XRAYCTL_QUIET_CONFIG_APPLIED=1 state_apply_candidate_file "$tmp" apply_candidate || return
  fi
  info "出站 ${tag} 已删除。"
}

_xrayctl_domain_rule_jq() {
  cat <<'JQ'
def xrayctl_domain_rule:
  type == "object" and
  ((.ruleTag // "") | type == "string") and
  ((.ruleTag // "") | startswith("xrayctl-domain:"));
JQ
}

_meta_template_bind() {
  local current=$1 candidate=$2 inbound=$3 name=$4 outbound=$5
  jq --arg inbound "$inbound" --arg name "$name" --arg outbound "$outbound" '
    .domainTemplates = (.domainTemplates // {templates:[],bindings:[]}) |
    if any(.domainTemplates.templates[]?; .name==$name) then
      .domainTemplates.bindings = ([.domainTemplates.bindings[]? |
        select(.inbound!=$inbound or .template!=$name)] +
        [{inbound:$inbound,template:$name,outbound:$outbound}])
    else error("找不到模板") end' "$current" >"$candidate"
}

_meta_template_unbind() {
  local current=$1 candidate=$2 inbound=$3 name=$4
  jq --arg inbound "$inbound" --arg name "$name" '
    .domainTemplates = (.domainTemplates // {templates:[],bindings:[]}) |
    .domainTemplates.bindings = [.domainTemplates.bindings[]? |
      select(.inbound!=$inbound or .template!=$name)]' "$current" >"$candidate"
}

_meta_template_set_outbound() {
  local current=$1 candidate=$2 inbound=$3 name=$4 outbound=$5
  jq --arg inbound "$inbound" --arg name "$name" --arg outbound "$outbound" '
    .domainTemplates = (.domainTemplates // {templates:[],bindings:[]}) |
    if any(.domainTemplates.bindings[]?; .inbound==$inbound and .template==$name) then
      .domainTemplates.bindings |= map(
        if .inbound==$inbound and .template==$name then .outbound=$outbound else . end)
    else error("该入站未应用此模板")
    end' "$current" >"$candidate"
}

list_inbound_template_bindings() {
  ensure_meta
  jq -r --arg inbound "$1" '.domainTemplates.bindings[]? |
    select(.inbound==$inbound) | [.template,.outbound] | @tsv' "$META_FILE"
}

_desired_to_additions() {
  local __var=$1 desired_json=$2 inbound=$3
  local count i item match domain template outbound tag rule result='[]'
  count=$(jq 'length' <<<"$desired_json")
  for ((i=0; i<count; i++)); do
    item=$(jq -c ".[$i]" <<<"$desired_json")
    match=$(jq -r '.match' <<<"$item")
    domain=$(jq -r '.domain' <<<"$item")
    template=$(jq -r '.template' <<<"$item")
    outbound=$(jq -r '.outbound' <<<"$item")
    tag="xrayctl-domain:$(random_hex 4)"
    rule=$(jq -n --arg inbound "$inbound" --arg outbound "$outbound" \
      --arg match "$match" --arg domain "$domain" --arg tag "$tag" --arg template "$template" '
      {type:"field",inboundTag:[$inbound],
       domain:(if $match=="suffix" then ["domain:"+$domain] else ["full:"+$domain] end),
       outboundTag:$outbound,ruleTag:$tag,template:$template}')
    result=$(jq -c --argjson rule "$rule" --arg inbound "$inbound" \
      --arg match "$match" --arg domain "$domain" \
      '. + [{rule:$rule,inbound:$inbound,match:$match,domain:$domain}]' <<<"$result")
  done
  printf -v "$__var" '%s' "$result"
}

_inbound_desired_entries() {
  local __var=$1 metadata=$2 inbound=$3 result
  result=$(jq -c --arg inbound "$inbound" '
    .domainTemplates as $dt |
    [$dt.bindings[]? | select(.inbound==$inbound)] as $bound |
    reduce (
      $bound[] as $b |
      ($dt.templates[]? | select(.name==$b.template)) as $t |
      (($t.exact[]? | {match:"exact", domain:., key:("full:"+.)}),
       ($t.suffix[]? | {match:"suffix", domain:., key:("domain:"+.)})) |
      {key:.key, match:.match, domain:.domain, template:$b.template, outbound:$b.outbound}
    ) as $entry ({}; .[$entry.key]=$entry) |
    [.[]]
  ' "$metadata")
  printf -v "$__var" '%s' "$result"
}

_template_key_jq() {
  cat <<'JQ'
def template_rule_key:
  if has("domain_suffix") then .domain_suffix[0]
  elif has("domain") then .domain[0]
  else null end;
JQ
}

_reconcile_template_rules_jq() {
  _xrayctl_domain_rule_jq
  _template_key_jq
  cat <<'JQ'
def inbound_template_rule($inbound):
  xrayctl_domain_rule and (.inboundTag // [])==[$inbound] and ((.template // "")!="");
($desired | map({key:.key, value:.}) | from_entries) as $desired_map |
.routing=(.routing // {}) |
.routing.rules=[(.routing.rules // [])[] |
  if inbound_template_rule($inbound) then
    (template_rule_key) as $k |
    if $desired_map[$k] != null then
      .outboundTag=$desired_map[$k].outbound | .template=$desired_map[$k].template
    else empty end
  else . end]
JQ
}

_missing_template_rules_jq() {
  _xrayctl_domain_rule_jq
  _template_key_jq
  cat <<'JQ'
def inbound_managed($inbound):
  xrayctl_domain_rule and (.inboundTag // [])==[$inbound];
([.routing.rules[]? | select(inbound_managed($inbound)) | template_rule_key]) as $present |
[$desired[] | select(((.key) as $k | $present | index($k)) == null)]
JQ
}

_rebuild_inbound_template_config() {
  local __var=$1 base=$2 inbound=$3 metadata=$4
  local desired missing additions tmpA out
  _inbound_desired_entries desired "$metadata" "$inbound"
  tmpA=$(temp_file)
  if ! jq --arg inbound "$inbound" --argjson desired "$desired" \
    "$(_reconcile_template_rules_jq)" "$base" >"$tmpA"; then
    rm -f "$tmpA"
    return 1
  fi
  missing=$(jq -c --arg inbound "$inbound" --argjson desired "$desired" \
    "$(_missing_template_rules_jq)" "$tmpA") || {
    rm -f "$tmpA"
    return 1
  }
  if [[ $missing == '[]' ]]; then
    printf -v "$__var" '%s' "$tmpA"
    return 0
  fi
  _desired_to_additions additions "$missing" "$inbound"
  out=$(temp_file)
  if ! _build_template_config_candidate "$tmpA" "$out" "$additions"; then
    rm -f "$tmpA" "$out"
    return 1
  fi
  rm -f "$tmpA"
  printf -v "$__var" '%s' "$out"
}

_build_template_config_candidate() {
  local current=$1 candidate=$2 additions_json=$3
  jq --argjson additions "$additions_json" "$(_template_config_jq)" "$current" >"$candidate"
}

_template_config_jq() {
  _xrayctl_domain_rule_jq
  cat <<'JQ'
def managed_for($rule; $inbound):
  ($rule | xrayctl_domain_rule) and (($rule.inboundTag // []) == [$inbound]);
def same_rule($rule; $new):
  managed_for($rule; $new.inbound) and
  ($rule.domain == [(if $new.match=="suffix" then "domain:" else "full:" end)+$new.domain]);
def insert_rule($rules; $new):
  ([range(0; ($rules|length)) as $i |
    select(
      if $new.match=="exact" then
        ($rules[$i] | managed_for(.; $new.inbound) and (.domain[0] | startswith("domain:")))
      else
        ($rules[$i] | managed_for(.; $new.inbound) and (.domain[0] | startswith("domain:")) and
          ((.domain[0][7:]|split(".")|length) < ($new.domain|split(".")|length) or
           ((.domain[0][7:]|split(".")|length) == ($new.domain|split(".")|length) and
            (.domain[0][7:]|length) < ($new.domain|length))))
      end
    ) | $i] | .[0] // null) as $priority |
  ([range(0; ($rules|length)) as $i |
    select((($rules[$i].ruleTag // "") == ("xrayctl-outbound:"+$new.inbound)) or
      (((($rules[$i].ruleTag // "")|startswith("xrayctl-user-outbound:"))) and (($rules[$i].inboundTag // [])==[$new.inbound]))) | $i] | .[0] // null) as $default |
  ([range(0; ($rules|length)) as $i |
    select($rules[$i] | managed_for(.; $new.inbound)) | $i] | .[-1] // null) as $last |
  (if $priority != null then $priority
   elif $default != null then $default
   elif $last != null then $last + 1
   else ($rules|length) end) as $index |
  [range(0; (($rules|length)+1)) as $i |
    if $i==$index then $new.rule
    elif $i < $index then $rules[$i]
    else $rules[$i-1] end];
.routing=(.routing // {domainStrategy:"IPIfNonMatch",rules:[]}) |
.routing.rules=reduce $additions[] as $new (.routing.rules;
  if any(.[]; same_rule(.; $new)) then
    map(if same_rule(.; $new) and ((.template // "") == ($new.rule.template // ""))
        then .outboundTag=$new.rule.outboundTag else . end)
  else insert_rule(.; $new) end)
JQ
}

apply_domain_template() {
  ensure_runtime_dependencies outbound-template-apply; ensure_config; ensure_meta
  local inbound=$1 name=$2 outbound=$3 local_ip=${4-} meta_candidate config_candidate
  inbound_exists "$inbound" || die "找不到入站：$inbound"
  domain_template_exists "$name" || die "找不到模板：$name"
  [[ -n $local_ip ]] || outbound_exists "$outbound" || [[ $outbound == direct ]] || die "找不到出站：$outbound"
  meta_candidate=$(temp_file)
  _meta_template_bind "$META_FILE" "$meta_candidate" "$inbound" "$name" "$outbound" || {
    rm -f "$meta_candidate"
    return 1
  }
  _rebuild_inbound_template_config config_candidate "$CONFIG_FILE" "$inbound" "$meta_candidate" || {
    rm -f "$meta_candidate"
    return 1
  }
  _stage_local_outbound "$config_candidate" "$local_ip" || { rm -f "$config_candidate" "$meta_candidate"; return 1; }
  _commit_template_change "$config_candidate" "$meta_candidate" "模板 ${name} 已应用到入站 ${inbound}（出站：${outbound}）。"
}

remove_domain_template() {
  ensure_runtime_dependencies outbound-template-remove; ensure_config; ensure_meta
  local inbound=$1 name=$2 meta_candidate config_candidate
  meta_candidate=$(temp_file)
  _meta_template_unbind "$META_FILE" "$meta_candidate" "$inbound" "$name" || {
    rm -f "$meta_candidate"
    return 1
  }
  _rebuild_inbound_template_config config_candidate "$CONFIG_FILE" "$inbound" "$meta_candidate" || {
    rm -f "$meta_candidate"
    return 1
  }
  _commit_template_change "$config_candidate" "$meta_candidate" "已从入站 ${inbound} 移除模板 ${name}。"
}

update_domain_template_outbound() {
  ensure_runtime_dependencies outbound-template-set-outbound; ensure_config; ensure_meta
  local inbound=$1 name=$2 outbound=$3 local_ip=${4-} meta_candidate config_candidate
  inbound_exists "$inbound" || die "找不到入站：$inbound"
  domain_template_exists "$name" || die "找不到模板：$name"
  [[ -n $local_ip ]] || outbound_exists "$outbound" || [[ $outbound == direct ]] || die "找不到出站：$outbound"
  meta_candidate=$(temp_file)
  _meta_template_set_outbound "$META_FILE" "$meta_candidate" "$inbound" "$name" "$outbound" || {
    rm -f "$meta_candidate"
    return 1
  }
  _rebuild_inbound_template_config config_candidate "$CONFIG_FILE" "$inbound" "$meta_candidate" || {
    rm -f "$meta_candidate"
    return 1
  }
  _stage_local_outbound "$config_candidate" "$local_ip" || { rm -f "$config_candidate" "$meta_candidate"; return 1; }
  _commit_template_change "$config_candidate" "$meta_candidate" "模板 ${name} 的出站已更新为 ${outbound}（入站：${inbound}）。"
}

generate_domain_rule_id() {
  local config=${1:-$CONFIG_FILE} id
  while true; do
    id=$(random_hex 4)
    if ! jq -e --arg ruleTag "xrayctl-domain:${id}" \
      '[.routing.rules[]?|select(.ruleTag==$ruleTag)]|length>0' "$config" >/dev/null 2>&1; then
      printf '%s' "$id"
      return 0
    fi
  done
}

list_domain_rules() {
  ensure_config
  local inbound=${1-} context=${2-} rows group_inbound="" number=0 match domain outbound group_start display display_match hide_templates=0
  [[ -z $inbound ]] || inbound_exists "$inbound" || die "找不到入站：$inbound"
  [[ $context == --menu ]] && hide_templates=1
  rows=$(jq -r --arg inbound "$inbound" --arg hideTemplates "$hide_templates" "$(_xrayctl_domain_rule_jq)
    $OUTBOUND_IP_JQ
    ([.routing.rules[]? |
       select(xrayctl_domain_rule and (\$hideTemplates!=\"1\" or (.template // \"\")==\"\")) |
      (if (.inboundTag|type)==\"array\" then (.inboundTag[0] // \"?\") else \"?\" end) as \$rule_inbound |
      (if (.domain|type)==\"array\" then (.domain[0] // \"\") else \"\" end) as \$domain_value |
      (if (\$domain_value|startswith(\"full:\")) then \"exact\" elif (\$domain_value|startswith(\"domain:\")) then \"suffix\" else \"?\" end) as \$match |
      (if \$match==\"exact\" then \$domain_value[5:] elif \$match==\"suffix\" then \$domain_value[7:] else \$domain_value end) as \$domain |
      [\$rule_inbound,\$match,\$domain,(.outboundTag // \"?\")]] ) as \$rows |
    [.inbounds[].tag] as \$inbound_order |
    \$inbound_order[] as \$group |
    select(\$inbound==\"\" or \$group==\$inbound) |
    (\$rows |
      map(select(.[0]==\$group)) |
      sort_by([(if .[1]==\"suffix\" then 0 else 1 end), .[3]]) |
      group_by([.[1], .[3]])[] |
      sort_by([(.[2] | ascii_downcase), .[2]]) |
      to_entries[] |
      (.value | .[3] |= display) + [(if .key==0 then \"first\" else \"\" end)]
    ) | @tsv" "$CONFIG_FILE")
  heading "域名分流规则"
  [[ -n $rows ]] || { info "还没有直接域名规则。"; return 0; }
  while IFS=$'\t' read -r inbound match domain outbound group_start; do
    [[ -n $inbound ]] || continue
    if [[ $inbound != "$group_inbound" ]]; then
      group_inbound=$inbound
      number=0
      [[ $context == --menu ]] || printf '\n%s入站：%s%s\n' "$C_BOLD$C_CYAN" "$group_inbound" "$C_RESET"
    fi
    if [[ $group_start == first ]]; then
      [[ $match == suffix ]] && display_match="子域名" || display_match="精确"
      display=$outbound
      printf '\n%s%s%s → %s%s%s\n' \
        "$C_BOLD$C_CYAN" "$display_match" "$C_RESET" \
        "$C_BOLD$C_GREEN" "$display" "$C_RESET"
    fi
    ((number+=1))
    print_table_cell "$number" 4; printf '  '
    print_table_cell "$domain" 24; printf '\n'
  done <<<"$rows"
}

add_domain_rule() {
  ensure_runtime_dependencies outbound-rule-add; ensure_config
  local inbound=${1-} match=${2-} domain=${3-} outbound=${4-} prompt_details=${5-}
  local choice normalized_domains rule_tag new_rule tmp candidate existing_domains existing_domains_json domains_json local_ip=""
  local -a domains=()
  local cli=0
  if [[ $prompt_details == --prompt ]]; then
    [[ -n $inbound && -z $match && -z $domain && -z $outbound ]] || die "内部调用参数无效。"
    inbound_exists "$inbound" || die "找不到入站：$inbound"
    inbound_require_supported_configuration "$inbound"
  elif [[ -n $inbound || -n $match || -n $domain || -n $outbound ]]; then
    cli=1
    [[ -n $inbound && -n $match && -n $domain && -n $outbound ]] || \
      die "用法：xrayctl outbound rule add <入站> <suffix|exact> <域名[,域名...]> <出站>"
    inbound_exists "$inbound" || die "找不到入站：$inbound"
    inbound_require_supported_configuration "$inbound"
    case $match in suffix|exact) ;; *) die "匹配方式只能是 suffix 或 exact。";; esac
    normalized_domains=$(_normalize_domain_list "$domain") || die "域名格式无效。"
    outbound_exists "$outbound" || [[ $outbound == direct ]] || die "找不到出站：$outbound"
  else
    select_inbound inbound '^(vless|shadowsocks|socks|http)$' || return
  fi
  if ((cli == 0)); then
    choose choice "匹配方式" "域名及所有子域名" "仅精确域名" || return
    [[ $choice == 1 ]] && match=suffix || match=exact
    while true; do
      prompt_value domain "域名（多个请用英文逗号分隔）" || return
      if normalized_domains=$(_normalize_domain_list "$domain"); then
        break
      fi
    done
    # Domain rules intentionally share the existing outbound selector with
    # default outbound assignment, including direct, local IP, SOCKS and HTTP.
    select_outbound outbound 1 1 local_ip 0 "" domain || return
  fi

  while IFS= read -r domain; do
    [[ -n $domain ]] && domains+=("$domain")
  done <<<"$normalized_domains"
  ((${#domains[@]} > 0)) || die "域名格式无效。"

  domains_json=$(printf '%s\n' "${domains[@]}" | jq -Rsc '
    split("\n") | map(select(length > 0)) |
    reduce .[] as $domain ([]; if index($domain) then . else . + [$domain] end)')
  existing_domains_json=$(jq -c --arg inbound "$inbound" --arg match "$match" --argjson domains "$domains_json" "$(_xrayctl_domain_rule_jq)
    [.routing.rules[]? |
      select(xrayctl_domain_rule and ((.inboundTag // []) == [\$inbound])) |
      .domain[0] as \$rule_domain |
      select(any(\$domains[]; \$rule_domain == ((if \$match==\"suffix\" then \"domain:\" else \"full:\" end) + .))) |
      if \$match==\"suffix\" then \$rule_domain[7:] else \$rule_domain[5:] end] |
      unique" "$CONFIG_FILE")
  existing_domains=$(jq -r 'join(",")' <<<"$existing_domains_json")
  if [[ -n $existing_domains ]]; then
    warn "已跳过已有域名规则：${inbound} ${match} ${existing_domains}。"
  fi

  domains=()
  while IFS= read -r domain; do
    [[ -n $domain ]] && domains+=("$domain")
  done < <(jq -r --argjson existing "$existing_domains_json" '
    .[] as $domain | select(($existing | index($domain)) == null) | $domain' <<<"$domains_json")
  if ((${#domains[@]} == 0)); then
    info "没有需要添加的新域名规则。"
    return 0
  fi

  candidate=$(temp_file)
  cp "$CONFIG_FILE" "$candidate"
  for domain in "${domains[@]}"; do
    rule_tag="xrayctl-domain:$(generate_domain_rule_id "$candidate")"
    new_rule=$(jq -n --arg inbound "$inbound" --arg match "$match" --arg domain "$domain" \
      --arg outbound "$outbound" --arg ruleTag "$rule_tag" '
      {type:"field",inboundTag:[$inbound],
       domain:(if $match=="suffix" then ["domain:"+$domain] else ["full:"+$domain] end),
       outboundTag:$outbound,ruleTag:$ruleTag}')

    tmp=$(temp_file)
    jq --arg inbound "$inbound" --arg match "$match" --arg domain "$domain" \
      --arg outbound "$outbound" --argjson new_rule "$new_rule" "$(_xrayctl_domain_rule_jq)
    def domain_value:
      if (.domain|type)==\"array\" and (.domain|length)==1 and (.domain[0]|type)==\"string\" then .domain[0] else \"\" end;
    def managed_for_inbound:
      xrayctl_domain_rule and ((.inboundTag // []) == [\$inbound]);
    def managed_suffix:
      managed_for_inbound and (domain_value|startswith(\"domain:\"));
    def lower_priority_suffix:
      managed_suffix and
      (((domain_value[7:]|split(\".\")|length) < (\$domain|split(\".\")|length)) or
       (((domain_value[7:]|split(\".\")|length) == (\$domain|split(\".\")|length)) and
        ((domain_value[7:]|length) < (\$domain|length))));
    .routing=(.routing // {domainStrategy:\"IPIfNonMatch\",rules:[]}) |
    (.routing.rules // []) as \$rules |
    ([range(0; (\$rules|length)) as \$i |
      select(\$rules[\$i] | (if \$match==\"exact\" then managed_suffix else lower_priority_suffix end)) |
      \$i] | .[0] // null) as \$priority_index |
    ([range(0; (\$rules|length)) as \$i |
      select(((\$rules[\$i].ruleTag // \"\") == (\"xrayctl-outbound:\"+\$inbound)) or
        (((\$rules[\$i].ruleTag // \"\")|startswith(\"xrayctl-user-outbound:\")) and ((\$rules[\$i].inboundTag // [])==[\$inbound]))) |
      \$i] | .[0] // null) as \$default_index |
    ([range(0; (\$rules|length)) as \$i |
      select(\$rules[\$i] | managed_for_inbound) |
      \$i] | .[-1] // null) as \$last_domain_index |
    (if \$priority_index==null then
       \$default_index
     elif \$default_index==null then
       \$priority_index
     elif \$priority_index < \$default_index then
       \$priority_index
     else
       \$default_index
     end) as \$boundary_index |
    (if \$boundary_index!=null then \$boundary_index
     elif \$last_domain_index!=null then \$last_domain_index+1
     else \$rules|length
     end) as \$insert_index |
    .routing.rules=[range(0; ((\$rules|length)+1)) as \$i |
      if \$i==\$insert_index then \$new_rule
      elif \$i < \$insert_index then \$rules[\$i]
      else \$rules[\$i-1]
      end]" "$candidate" >"$tmp"
    rm -f "$candidate"
    candidate=$tmp
  done
  _stage_local_outbound "$candidate" "$local_ip" || { rm -f "$candidate"; return 1; }
  state_apply_candidate_file "$candidate" apply_candidate >/dev/null || return
  info "已添加域名规则：${inbound} ${match}（${#domains[@]} 条） -> ${outbound}。"
}

delete_domain_rule() {
  ensure_runtime_dependencies outbound-rule-delete; ensure_config
  local inbound=${1-} match=${2-} domain=${3-} scope=${4-} rows choice selected_inbound tmp selection token idx
  local row_inbound row_match row_domain row_outbound template_owned
  [[ -n $scope ]] || scope=--direct-only
  local -a rule_matches=() rule_domains=() rule_outbounds=() delete_indices=()
  local -a inbound_tags=() inbound_labels=() inbound_counts=()

  if [[ -n $match || -n $domain ]]; then
    [[ -n $inbound && -n $match && -n $domain ]] || \
      die "用法：xrayctl outbound rule delete [入站] [suffix|exact] [域名]"
    case $match in suffix|exact) ;; *) die "匹配方式只能是 suffix 或 exact。";; esac
    _normalize_domain_input domain "$domain" || die "域名格式无效。"
    inbound_exists "$inbound" || die "找不到入站：$inbound"
    selected_inbound=$inbound
  elif [[ -n $inbound ]]; then
    inbound_exists "$inbound" || die "找不到入站：$inbound"
    selected_inbound=$inbound
  fi

  rows=$(jq -r --arg inbound "${selected_inbound:-$inbound}" --arg scope "$scope" "$(_xrayctl_domain_rule_jq)
    [.routing.rules[]? |
       select(xrayctl_domain_rule and (\$scope!=\"--direct-only\" or (.template // \"\")==\"\")) |
      select(\$inbound==\"\" or ((.inboundTag // [])|index(\$inbound))!=null) |
      (if (.inboundTag|type)==\"array\" then (.inboundTag[0] // \"?\") else \"?\" end) as \$rule_inbound |
      (if (.domain|type)==\"array\" then (.domain[0] // \"\") else \"\" end) as \$domain_value |
      (if (\$domain_value|startswith(\"full:\")) then \"exact\" elif (\$domain_value|startswith(\"domain:\")) then \"suffix\" else \"?\" end) as \$rule_match |
      (if \$rule_match==\"exact\" then \$domain_value[5:] elif \$rule_match==\"suffix\" then \$domain_value[7:] else \$domain_value end) as \$rule_domain |
      [\$rule_inbound,\$rule_match,\$rule_domain,(.outboundTag // \"?\")] | @tsv] | .[]" "$CONFIG_FILE")

  if [[ -n $match ]]; then
    local matching_count=0
    while IFS=$'\t' read -r row_inbound row_match row_domain row_outbound; do
      [[ $row_inbound == "$selected_inbound" && $row_match == "$match" && $row_domain == "$domain" ]] || continue
      ((matching_count+=1))
    done <<<"$rows"
    if ((matching_count == 0)); then
      template_owned=$(jq -r --arg inbound "$selected_inbound" --arg match "$match" --arg domain "$domain" "$(_xrayctl_domain_rule_jq)
        [.routing.rules[]? |
          select(xrayctl_domain_rule and (.inboundTag // [])==[\$inbound] and ((.template // \"\") != \"\")) |
          select(.domain == [(if \$match==\"suffix\" then \"domain:\" else \"full:\" end) + \$domain])] | length" "$CONFIG_FILE")
      if ((template_owned > 0)); then
        die '该域名规则由模板管理，请在“管理模板”中调整模板或移除模板。'
      fi
      die "找不到域名规则：${selected_inbound} ${match} ${domain}"
    fi
    ((matching_count == 1)) || die "域名规则存在重复项，请先使用交互菜单处理。"
    delete_indices=(1)
    rule_matches=("$match")
    rule_domains=("$domain")
    rule_outbounds=("$(jq -r --arg inbound "$selected_inbound" --arg match "$match" --arg domain "$domain" "$(_xrayctl_domain_rule_jq)
      [.routing.rules[]? | select(xrayctl_domain_rule and (.inboundTag // [])==[\$inbound]) |
       select((if \$match==\"suffix\" then .domain else .domain end)==(if \$match==\"suffix\" then [\"domain:\"+\$domain] else [\"full:\"+\$domain] end)) | .outboundTag][0] // \"?\"" "$CONFIG_FILE")")
  else
    if [[ -z $selected_inbound ]]; then
      while IFS=$'\t' read -r row_inbound row_match row_domain row_outbound; do
        [[ -n $row_inbound ]] || continue
        local found=0 i
        for ((i=0; i<${#inbound_tags[@]}; i++)); do
          if [[ ${inbound_tags[$i]} == "$row_inbound" ]]; then
            inbound_counts[i]=$((inbound_counts[i]+1)); found=1; break
          fi
        done
        if (( !found )); then
          inbound_tags+=("$row_inbound"); inbound_counts+=(1)
        fi
      done <<<"$rows"
      ((${#inbound_tags[@]})) || { warn "没有可删除的域名分流规则。"; return 0; }
      for ((i=0; i<${#inbound_tags[@]}; i++)); do
        inbound_labels+=("${inbound_tags[$i]}（${inbound_counts[$i]} 条）")
      done
      if ((${#inbound_tags[@]} == 1)); then
        selected_inbound=${inbound_tags[0]}
      else
        choose choice "选择入站" "${inbound_labels[@]}" || return
        selected_inbound=${inbound_tags[$((choice-1))]}
      fi
      rows=$(jq -r --arg inbound "$selected_inbound" --arg scope "$scope" "$(_xrayctl_domain_rule_jq)
        [.routing.rules[]? | select(xrayctl_domain_rule and (.inboundTag // [])==[\$inbound]) |
         select(\$scope!=\"--direct-only\" or (.template // \"\")==\"\") |
         (if .domain[0]|startswith(\"full:\") then \"exact\" else \"suffix\" end) as \$match |
         (if \$match==\"exact\" then .domain[0][5:] else .domain[0][7:] end) as \$domain |
         [\$match,\$domain,(.outboundTag // \"?\")]] as \$rules |
        (\$rules |
          sort_by([(if .[0]==\"suffix\" then 0 else 1 end), .[2]]) |
          group_by([.[0], .[2]])[] |
          sort_by([(.[1] | ascii_downcase), .[1]])[]
        ) | @tsv" "$CONFIG_FILE")
    else
      rows=$(jq -r --arg inbound "$selected_inbound" --arg scope "$scope" "$(_xrayctl_domain_rule_jq)
        [.routing.rules[]? | select(xrayctl_domain_rule and (.inboundTag // [])==[\$inbound]) |
         select(\$scope!=\"--direct-only\" or (.template // \"\")==\"\") |
         (if .domain[0]|startswith(\"full:\") then \"exact\" else \"suffix\" end) as \$match |
         (if \$match==\"exact\" then .domain[0][5:] else .domain[0][7:] end) as \$domain |
         [\$match,\$domain,(.outboundTag // \"?\")]] as \$rules |
        (\$rules |
          sort_by([(if .[0]==\"suffix\" then 0 else 1 end), .[2]]) |
          group_by([.[0], .[2]])[] |
          sort_by([(.[1] | ascii_downcase), .[1]])[]
        ) | @tsv" "$CONFIG_FILE")
    fi

    while IFS=$'\t' read -r row_match row_domain row_outbound; do
      [[ -n $row_domain ]] || continue
      rule_matches+=("$row_match"); rule_domains+=("$row_domain"); rule_outbounds+=("$row_outbound")
    done <<<"$rows"
    ((${#rule_domains[@]})) || { warn "没有可删除的域名分流规则。"; return 0; }
    printf '\n入站：%s\n\n' "$selected_inbound"
    for ((idx=0; idx<${#rule_domains[@]}; idx++)); do
      printf '%d) %s\n' "$((idx+1))" "${rule_domains[$idx]}"
    done
    while true; do
      read -r -p '  请选择要删除的规则（支持 1,3,2）: ' selection || { cancel_input; return 1; }
      selection=$(printf '%s' "$selection" | tr -d '[:space:]')
      delete_indices=()
      IFS=',' read -r -a tokens <<<"$selection"
      local valid=1
      for token in "${tokens[@]}"; do
        if [[ ! $token =~ ^[0-9]+$ ]] || ((10#$token < 1 || 10#$token > ${#rule_domains[@]})); then
          valid=0; break
        fi
        idx=$((10#$token))
        if ((${#delete_indices[@]})); then
          for choice in "${delete_indices[@]}"; do
            if ((choice == idx)); then valid=0; break 2; fi
          done
        fi
        delete_indices+=("$idx")
      done
      ((valid)) && ((${#delete_indices[@]})) && break
      warn "请输入有效且不重复的序号，例如 1,3,2。"
    done

    printf '\n将删除：\n'
    local match_label display selected_json='[]'
    for choice in "${delete_indices[@]}"; do
      idx=$((choice-1))
      [[ ${rule_matches[$idx]} == suffix ]] && match_label=子域名 || match_label=精确
      display=$(_outbound_display_name "${rule_outbounds[$idx]}")
      printf -- '- %s（%s → %s）\n' "${rule_domains[$idx]}" "$match_label" "$display"
      selected_json=$(jq -c --arg match "${rule_matches[$idx]}" --arg domain "${rule_domains[$idx]}" \
        '. + [{match:$match,domain:$domain}]' <<<"$selected_json")
    done
    confirm "确认删除这些规则？" N || return
  fi

  if [[ -n $match ]]; then
    local selected_json='[]'
    selected_json=$(jq -c --arg match "$match" --arg domain "$domain" '. + [{match:$match,domain:$domain}]' <<<"$selected_json")
  fi
  tmp=$(temp_file)
  jq --arg inbound "$selected_inbound" --argjson selected "$selected_json" "$(_xrayctl_domain_rule_jq)
    def selected_rule(\$rule; \$selected):
      any(\$selected[]; . as \$target |
        (\$rule | if \$target.match==\"suffix\" then .domain == [\"domain:\"+\$target.domain] else .domain == [\"full:\"+\$target.domain] end));
    .routing=(.routing // {}) |
    .routing.rules=[(.routing.rules // [])[] |
      (.) as \$rule |
      select(((\$rule | xrayctl_domain_rule) and
        (\$rule.inboundTag // [])==[\$inbound] and
        selected_rule(\$rule;\$selected)) | not)]" "$CONFIG_FILE" >"$tmp"
  if state_apply_candidate_file "$tmp" apply_candidate >/dev/null; then
    if [[ -n $match ]]; then
      info "已删除域名规则：${selected_inbound} ${match} ${domain}。"
    else
      info "已删除 ${#delete_indices[@]} 条域名规则（入站：${selected_inbound}）。"
    fi
  fi
}
