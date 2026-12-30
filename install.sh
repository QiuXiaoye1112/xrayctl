#!/usr/bin/env bash
# Bootstrap installer for QiuXiaoye1112/xrayctl (Go static binary).

set -Eeuo pipefail

readonly BINARY_OVERRIDE="${XRAYCTL_BINARY_URL:-${XRAYCTL_SCRIPT_URL:-}}"
readonly TARGET="${XRAYCTL_COMMAND_PATH:-/usr/local/sbin/xrayctl}"
readonly RELEASE_BASE="https://github.com/QiuXiaoye1112/xrayctl/releases/latest/download"

info() { printf '\n信息 · %s\n' "$*"; }
die() { printf '\n错误 · %s\n' "$*" >&2; exit 1; }

[[ $(uname -s) == Linux ]] || die "仅支持 Linux。"
[[ $(id -u) -eq 0 ]] || die "请使用 root 运行，例如：curl ... | sudo bash"
command -v curl >/dev/null 2>&1 || die "缺少 curl，请先安装 curl。"
command -v install >/dev/null 2>&1 || die "缺少 install 命令（通常由 coreutils 提供）。"

detect_arch() {
  case "$(uname -m)" in
    x86_64|amd64) printf 'amd64' ;;
    aarch64|arm64) printf 'arm64' ;;
    armv7l|armv7) printf 'armv7' ;;
    *) die "不支持的 CPU 架构：$(uname -m)" ;;
  esac
}

is_xrayctl_file() {
  local path=$1
  [[ -f $path ]] || return 1
  if grep -q '^# xrayctl - Xray Linux terminal manager' "$path" 2>/dev/null; then
    return 0
  fi
  if [[ -x $path ]]; then
    local out
    out=$("$path" version 2>/dev/null || true)
    [[ $out == "xrayctl "* ]] && return 0
  fi
  return 1
}

bootstrap_tmp_dir() {
  local base=${XRAYCTL_TMP_DIR:-/var/tmp}
  mkdir -p "$base" && mktemp -d "$base/xrayctl-bootstrap.XXXXXX"
}

arch=$(detect_arch)
asset="xrayctl-linux-${arch}"
temp_dir=$(bootstrap_tmp_dir) || die "无法创建引导安装临时目录。"
staged=""
cleanup() { rm -rf "$temp_dir"; [ -z "$staged" ] || rm -f "$staged"; }
trap cleanup EXIT

info "正在下载 ${asset}..."
if [[ -n $BINARY_OVERRIDE ]]; then
  download_url=$BINARY_OVERRIDE
  curl --fail --location --proto '=https' --tlsv1.2 --retry 3 --connect-timeout 15 --max-time 120 "$download_url" -o "${temp_dir}/xrayctl"
else
  command -v sha256sum >/dev/null 2>&1 || die "缺少 sha256sum，请先安装 coreutils。"
  curl --fail --location --proto '=https' --tlsv1.2 --retry 3 --connect-timeout 15 --max-time 120 "${RELEASE_BASE}/${asset}" -o "${temp_dir}/xrayctl"
  curl --fail --location --proto '=https' --tlsv1.2 --retry 3 --connect-timeout 15 --max-time 30 "${RELEASE_BASE}/SHA256SUMS" -o "${temp_dir}/SHA256SUMS"
  expected=$(awk -v f="$asset" '$2==f {print $1; exit}' "${temp_dir}/SHA256SUMS")
  [[ $expected =~ ^[0-9a-f]{64}$ ]] || die "SHA256SUMS 中未找到 ${asset} 的校验摘要。"
  printf '%s  %s\n' "$expected" "${temp_dir}/xrayctl" | sha256sum -c - >/dev/null || die "${asset} SHA-256 校验失败。"
fi

chmod 755 "${temp_dir}/xrayctl"
ver_out=$("${temp_dir}/xrayctl" version 2>/dev/null || true)
[[ $ver_out == "xrayctl "* ]] || die "下载内容不是有效的 xrayctl 二进制发行版。"

[[ ! -L $TARGET ]] || die "目标路径是符号链接，拒绝覆盖：${TARGET}"
if [[ -e $TARGET ]] && ! is_xrayctl_file "$TARGET"; then
  die "${TARGET} 已存在且不是 xrayctl，拒绝覆盖。"
fi

mode=install
if [[ $# -eq 0 && -f $TARGET && -x ${XRAYCTL_XRAY_BIN:-/usr/local/bin/xray} && -f ${XRAYCTL_CONFIG_FILE:-${XRAYCTL_CONFIG_DIR:-/usr/local/etc/xray}/config.json} ]]; then
  mode=update
fi
install -d -m 755 "$(dirname "$TARGET")"
staged=$(mktemp "${TARGET}.tmp.XXXXXX")
install -m 755 "${temp_dir}/xrayctl" "$staged"
mv -f "$staged" "$TARGET"

if [[ $mode == update ]]; then
  info "正在更新 xrayctl..."
  "$TARGET" internal-script-update
else
  info "正在安装/修复 Xray 核心和快捷命令..."
  "$TARGET" install "${1-}"
fi

info "安装完成。运行 xrayctl 打开管理菜单。"
