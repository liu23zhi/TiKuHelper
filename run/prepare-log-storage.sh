#!/bin/sh
# Host-side preflight for the Compose log bind mount. Never touch receipt data.
set -eu

case "$#:${1-}" in
  0:) repair=false ;;
  1:--repair-existing) repair=true ;;
  *) printf '用法：%s [--repair-existing]\n' "$0" >&2; exit 2 ;;
esac

fail() { printf '%s\n' "$*" >&2; exit 1; }
mode_of() { stat -c '%a' "$1" 2>/dev/null || stat -f '%Lp' "$1"; }
no_shared_write() {
  case "$1" in
    ''|*[!0-7]*) fail '无法读取 POSIX 目录权限。' ;;
  esac
  [ "$((0$1 & 0022))" -eq 0 ]
}

CDPATH= cd -P "$(dirname "$0")"
parent=$(pwd -P)
# WSL may expose a Windows drive as 0777 even for a newly created private
# file. Linux filesystems and drives with Unix metadata keep the POSIX checks.
shared=false
if [ -r /proc/self/mountinfo ] && [ "$(stat -f -c '%T' . 2>/dev/null || true)" = v9fs ] &&
   awk -v p="$parent/" '$5 ~ /^\/mnt\/[A-Za-z]$/ && index(p, $5 "/")==1 && / - 9p / && /aname=drvfs/ {ok=1} END {exit !ok}' /proc/self/mountinfo; then
  probe=$(mktemp ./.tiku-mode-check.XXXXXXXX) || fail "无法在部署目录检查权限。"
  mode=$(mode_of "$probe")
  rm "$probe"
  if [ "$((0$mode & 0077))" -ne 0 ]; then shared=true; fi
fi
"$shared" || no_shared_write "$(mode_of .)" || fail "部署目录 $parent 允许组或其他用户写入，请先核对宿主目录。"
root="$parent/logs"

[ ! -L ./logs ] || fail "$root 是符号链接，不修复。"
if [ ! -d ./logs ]; then
  [ ! -e ./logs ] || fail "$root 不是目录。"
  mkdir -m 0750 ./logs
fi

# Work on the directory itself, never recurse or follow a substituted link.
CDPATH= cd -P ./logs
[ "$(pwd -P)" = "$root" ] || fail "$root 不是预期的真实目录。"
mode=$(mode_of .)
if "$shared"; then
  printf 'Windows 共享目录已就绪。请在 Windows 中限制访问权限，容器启动时将核验挂载。%s\n' "$root"
  exit 0
fi
if ! no_shared_write "$mode"; then
  "$repair" || fail "$(printf '%s 权限为 %04o；请确认这是当前 Compose 的日志挂载源且备份后，使用 --repair-existing。' "$root" "$((0$mode))")"
  chmod go-w . || fail "无法收紧 $root 权限，请核对属主和文件系统。"
  mode=$(mode_of .)
  no_shared_write "$mode" || fail "$root 仍允许组或其他用户写入；请使用支持 POSIX 权限的存储。"
fi
printf '日志目录就绪：%s（%04o）\n' "$root" "$((0$mode))"
