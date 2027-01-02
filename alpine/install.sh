#!/bin/sh
# Alpine Linux bootstrap installer for the flubox Go static binary.

set -eu

BINARY_OVERRIDE="${FLUBOX_BINARY_URL:-${FLUBOX_ALPINE_SCRIPT_URL:-}}"
TARGET="${FLUBOX_COMMAND_PATH:-/usr/local/sbin/flubox}"
RELEASE_BASE="https://github.com/nulleaf/flubox/releases/latest/download"

info() { printf '\n信息 · %s\n' "$*"; }
die() { printf '\n错误 · %s\n' "$*" >&2; exit 1; }

[ "$(uname -s)" = Linux ] || die "仅支持 Linux。"
[ "$(id -u)" -eq 0 ] || die "请使用 root 运行。"
if [ ! -r /etc/os-release ] || ! grep -q '^ID=alpine$' /etc/os-release; then
  die "此安装包仅支持 Alpine Linux。"
fi
command -v apk >/dev/null 2>&1 || die "未找到 apk。"

case "$(uname -m)" in
  x86_64|amd64) asset=flubox-linux-amd64 ;;
  *) die "仅支持 Linux AMD64。" ;;
esac

is_flubox_file() {
  target_file=$1
  [ -f "$target_file" ] || return 1
  if [ -x "$target_file" ]; then
    out=$("$target_file" version 2>/dev/null || true)
    case $out in
      "flubox "*) return 0 ;;
    esac
  fi
  return 1
}

info "正在准备运行环境。"
apk add --no-cache curl ca-certificates unzip iproute2
update-ca-certificates >/dev/null 2>&1 || true

tmp_base="${FLUBOX_TMP_DIR:-/var/tmp}"
mkdir -p "$tmp_base" || die "无法创建引导安装临时目录。"
temp_dir=$(mktemp -d "$tmp_base/flubox-alpine-bootstrap.XXXXXX")
staged=""
cleanup() { rm -rf "$temp_dir"; [ -z "$staged" ] || rm -f "$staged"; }
trap cleanup EXIT HUP INT TERM

info "正在下载 ${asset}。"
if [ -n "$BINARY_OVERRIDE" ]; then
  curl --fail --location --proto '=https' --tlsv1.2 --retry 3 \
    --connect-timeout 15 --max-time 120 "$BINARY_OVERRIDE" -o "${temp_dir}/flubox"
else
  command -v sha256sum >/dev/null 2>&1 || die "缺少 sha256sum。"
  curl --fail --location --proto '=https' --tlsv1.2 --retry 3 \
    --connect-timeout 15 --max-time 120 "${RELEASE_BASE}/${asset}" -o "${temp_dir}/flubox"
  curl --fail --location --proto '=https' --tlsv1.2 --retry 3 \
    --connect-timeout 15 --max-time 30 "${RELEASE_BASE}/SHA256SUMS" -o "${temp_dir}/SHA256SUMS"
  expected=$(awk -v f="$asset" '$2==f {print $1; exit}' "${temp_dir}/SHA256SUMS")
  [ "${#expected}" -eq 64 ] || die "SHA256SUMS 中未找到 ${asset} 的校验摘要。"
  printf '%s  %s\n' "$expected" "${temp_dir}/flubox" | sha256sum -c - >/dev/null || die "${asset} SHA-256 校验失败。"
fi

chmod 755 "${temp_dir}/flubox"
ver_out=$("${temp_dir}/flubox" version 2>/dev/null || true)
case $ver_out in
  "flubox "*) ;;
  *) die "下载内容校验失败。" ;;
esac

[ ! -L "$TARGET" ] || die "目标路径是符号链接，拒绝覆盖：${TARGET}"
if [ -e "$TARGET" ] && ! is_flubox_file "$TARGET"; then
  die "${TARGET} 已存在且不是 flubox，拒绝覆盖。"
fi

mode=install
if [ "$#" -eq 0 ] && [ -f "$TARGET" ] && [ -x "${FLUBOX_XRAY_BIN:-/usr/local/lib/flubox/xray}" ] && [ -f "${FLUBOX_CONFIG_FILE:-${FLUBOX_CONFIG_DIR:-/etc/flubox}/config.json}" ]; then
  mode=update
fi
install -d -m 755 "$(dirname "$TARGET")"
staged=$(mktemp "${TARGET}.tmp.XXXXXX")
install -m 755 "${temp_dir}/flubox" "$staged"
mv -f "$staged" "$TARGET"
if [ "$mode" = update ]; then
  info "正在更新 flubox。"
  "$TARGET" internal-script-update
else
  info "正在安装或修复 Xray。"
  "$TARGET" install "${1-}"
fi
info "安装完成。运行 flubox 打开管理菜单。"
