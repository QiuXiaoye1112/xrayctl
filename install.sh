#!/usr/bin/env bash
# Bootstrap installer for nulleaf/flubox (Go static binary).

set -Eeuo pipefail

readonly BINARY_OVERRIDE="${FLUBOX_BINARY_URL:-${FLUBOX_SCRIPT_URL:-}}"
readonly TARGET="${FLUBOX_COMMAND_PATH:-/usr/local/sbin/flubox}"
readonly RELEASE_BASE="https://github.com/nulleaf/flubox/releases/latest/download"

info() { printf '\n信息 · %s\n' "$*"; }
die() { printf '\n错误 · %s\n' "$*" >&2; exit 1; }

[[ $(uname -s) == Linux ]] || die "仅支持 Linux。"
[[ $(id -u) -eq 0 ]] || die "请使用 root 运行，例如：curl ... | sudo bash"
command -v curl >/dev/null 2>&1 || die "缺少 curl，请先安装 curl。"
command -v install >/dev/null 2>&1 || die "缺少 install 命令（通常由 coreutils 提供）。"

case "$(uname -m)" in
  x86_64|amd64) asset=flubox-linux-amd64 ;;
  *) die "仅支持 Linux AMD64。" ;;
esac

is_flubox_file() {
  local path=$1
  [[ -f $path ]] || return 1
  if [[ -x $path ]]; then
    local out
    out=$("$path" version 2>/dev/null || true)
    [[ $out == "flubox "* ]] && return 0
  fi
  return 1
}

bootstrap_tmp_dir() {
  local base=${FLUBOX_TMP_DIR:-/var/tmp}
  mkdir -p "$base" && mktemp -d "$base/flubox-bootstrap.XXXXXX"
}

temp_dir=$(bootstrap_tmp_dir) || die "无法创建引导安装临时目录。"
staged=""
cleanup() { rm -rf "$temp_dir"; [ -z "$staged" ] || rm -f "$staged"; }
trap cleanup EXIT

info "正在下载 ${asset}..."
if [[ -n $BINARY_OVERRIDE ]]; then
  download_url=$BINARY_OVERRIDE
  curl --fail --location --proto '=https' --tlsv1.2 --retry 3 --connect-timeout 15 --max-time 120 "$download_url" -o "${temp_dir}/flubox"
else
  command -v sha256sum >/dev/null 2>&1 || die "缺少 sha256sum，请先安装 coreutils。"
  curl --fail --location --proto '=https' --tlsv1.2 --retry 3 --connect-timeout 15 --max-time 120 "${RELEASE_BASE}/${asset}" -o "${temp_dir}/flubox"
  curl --fail --location --proto '=https' --tlsv1.2 --retry 3 --connect-timeout 15 --max-time 30 "${RELEASE_BASE}/SHA256SUMS" -o "${temp_dir}/SHA256SUMS"
  expected=$(awk -v f="$asset" '$2==f {print $1; exit}' "${temp_dir}/SHA256SUMS")
  [[ $expected =~ ^[0-9a-f]{64}$ ]] || die "SHA256SUMS 中未找到 ${asset} 的校验摘要。"
  printf '%s  %s\n' "$expected" "${temp_dir}/flubox" | sha256sum -c - >/dev/null || die "${asset} SHA-256 校验失败。"
fi

chmod 755 "${temp_dir}/flubox"
ver_out=$("${temp_dir}/flubox" version 2>/dev/null || true)
[[ $ver_out == "flubox "* ]] || die "下载内容不是有效的 flubox 二进制发行版。"

[[ ! -L $TARGET ]] || die "目标路径是符号链接，拒绝覆盖：${TARGET}"
if [[ -e $TARGET ]] && ! is_flubox_file "$TARGET"; then
  die "${TARGET} 已存在且不是 flubox，拒绝覆盖。"
fi

mode=install
if [[ $# -eq 0 && -f $TARGET && -x ${FLUBOX_XRAY_BIN:-/usr/local/lib/flubox/xray} && -f ${FLUBOX_CONFIG_FILE:-${FLUBOX_CONFIG_DIR:-/etc/flubox}/config.json} ]]; then
  mode=update
fi
install -d -m 755 "$(dirname "$TARGET")"
staged=$(mktemp "${TARGET}.tmp.XXXXXX")
install -m 755 "${temp_dir}/flubox" "$staged"
mv -f "$staged" "$TARGET"

if [[ $mode == update ]]; then
  info "正在更新 flubox..."
  "$TARGET" internal-script-update
else
  info "正在安装/修复 Xray 核心和快捷命令..."
  "$TARGET" install "${1-}"
fi

info "安装完成。运行 flubox 打开管理菜单。"
