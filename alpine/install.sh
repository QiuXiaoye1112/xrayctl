#!/bin/sh
# Alpine Linux bootstrap installer for the xrayctl Go static binary.

set -eu

BINARY_OVERRIDE="${XRAYCTL_BINARY_URL:-${XRAYCTL_ALPINE_SCRIPT_URL:-}}"
TARGET="${XRAYCTL_COMMAND_PATH:-/usr/local/sbin/xrayctl}"
RELEASE_BASE="https://github.com/QiuXiaoye1112/xrayctl/releases/latest/download"

info() { printf '\n信息 · %s\n' "$*"; }
die() { printf '\n错误 · %s\n' "$*" >&2; exit 1; }

[ "$(uname -s)" = Linux ] || die "仅支持 Linux。"
[ "$(id -u)" -eq 0 ] || die "请使用 root 运行。"
if [ ! -r /etc/os-release ] || ! grep -q '^ID=alpine$' /etc/os-release; then
  die "此安装包仅支持 Alpine Linux。"
fi
command -v apk >/dev/null 2>&1 || die "未找到 apk。"

detect_arch() {
  case "$(uname -m)" in
    x86_64|amd64) printf 'amd64' ;;
    aarch64|arm64) printf 'arm64' ;;
    armv7l|armv7) printf 'armv7' ;;
    *) die "不支持的 CPU 架构：$(uname -m)" ;;
  esac
}

is_xrayctl_file() {
  target_file=$1
  [ -f "$target_file" ] || return 1
  if grep -q '^# xrayctl - Xray Linux terminal manager' "$target_file" 2>/dev/null; then
    return 0
  fi
  if [ -x "$target_file" ]; then
    out=$("$target_file" version 2>/dev/null || true)
    case $out in
      "xrayctl "*) return 0 ;;
    esac
  fi
  return 1
}

info "正在准备运行环境。"
apk add --no-cache curl ca-certificates unzip iproute2
update-ca-certificates >/dev/null 2>&1 || true

arch=$(detect_arch)
asset="xrayctl-linux-${arch}"
tmp_base="${XRAYCTL_TMP_DIR:-/var/tmp}"
mkdir -p "$tmp_base" || die "无法创建引导安装临时目录。"
temp_dir=$(mktemp -d "$tmp_base/xrayctl-alpine-bootstrap.XXXXXX")
staged=""
cleanup() { rm -rf "$temp_dir"; [ -z "$staged" ] || rm -f "$staged"; }
trap cleanup EXIT HUP INT TERM

info "正在下载 ${asset}。"
if [ -n "$BINARY_OVERRIDE" ]; then
  curl --fail --location --proto '=https' --tlsv1.2 --retry 3 \
    --connect-timeout 15 --max-time 120 "$BINARY_OVERRIDE" -o "${temp_dir}/xrayctl"
else
  command -v sha256sum >/dev/null 2>&1 || die "缺少 sha256sum。"
  curl --fail --location --proto '=https' --tlsv1.2 --retry 3 \
    --connect-timeout 15 --max-time 120 "${RELEASE_BASE}/${asset}" -o "${temp_dir}/xrayctl"
  curl --fail --location --proto '=https' --tlsv1.2 --retry 3 \
    --connect-timeout 15 --max-time 30 "${RELEASE_BASE}/SHA256SUMS" -o "${temp_dir}/SHA256SUMS"
  expected=$(awk -v f="$asset" '$2==f {print $1; exit}' "${temp_dir}/SHA256SUMS")
  [ "${#expected}" -eq 64 ] || die "SHA256SUMS 中未找到 ${asset} 的校验摘要。"
  printf '%s  %s\n' "$expected" "${temp_dir}/xrayctl" | sha256sum -c - >/dev/null || die "${asset} SHA-256 校验失败。"
fi

chmod 755 "${temp_dir}/xrayctl"
ver_out=$("${temp_dir}/xrayctl" version 2>/dev/null || true)
case $ver_out in
  "xrayctl "*) ;;
  *) die "下载内容校验失败。" ;;
esac

[ ! -L "$TARGET" ] || die "目标路径是符号链接，拒绝覆盖：${TARGET}"
if [ -e "$TARGET" ] && ! is_xrayctl_file "$TARGET"; then
  die "${TARGET} 已存在且不是 xrayctl，拒绝覆盖。"
fi

mode=install
if [ "$#" -eq 0 ] && [ -f "$TARGET" ] && [ -x "${XRAYCTL_XRAY_BIN:-/usr/local/bin/xray}" ] && [ -f "${XRAYCTL_CONFIG_FILE:-${XRAYCTL_CONFIG_DIR:-/usr/local/etc/xray}/config.json}" ]; then
  mode=update
fi
install -d -m 755 "$(dirname "$TARGET")"
staged=$(mktemp "${TARGET}.tmp.XXXXXX")
install -m 755 "${temp_dir}/xrayctl" "$staged"
mv -f "$staged" "$TARGET"
if [ "$mode" = update ]; then
  info "正在更新 xrayctl。"
  "$TARGET" internal-script-update
else
  info "正在安装或修复 Xray。"
  "$TARGET" install "${1-}"
fi
info "安装完成。运行 xrayctl 打开管理菜单。"
