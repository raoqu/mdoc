#!/bin/sh
set -eu

root_dir="$(cd "$(dirname "$0")" && pwd)"
source="$root_dir/mdoc"
install_dir="$HOME/mylab/_scripts"
destination="$install_dir/mdoc"

if [ ! -f "$source" ] || [ ! -x "$source" ]; then
  printf '错误：找不到可执行的构建产物 %s，请先运行 ./build.sh。\n' "$source" >&2
  exit 1
fi
if [ ! -d "$install_dir" ] || [ -d "$destination" ]; then
  printf '错误：无法安装到 %s。\n' "$destination" >&2
  exit 1
fi
if ! command -v lsof >/dev/null 2>&1; then
  printf '错误：需要 lsof 来识别正在运行的 mdoc。\n' >&2
  exit 1
fi

# Stage the new executable beside its destination for an atomic replacement.
staged="$(mktemp "$install_dir/.mdoc.XXXXXX")"
trap '[ ! -e "$staged" ] || rm "$staged"' EXIT
trap 'exit 1' HUP INT TERM
install -m 0755 "$source" "$staged"

if [ -e "$destination" ]; then
  # Match the installed executable, so other processes named mdoc are untouched.
  install_user="$(id -un)"
  running_pids() {
    lsof -a -d txt -u "$install_user" -t -- "$destination" || [ "$?" -eq 1 ]
  }
  pids="$(running_pids)"
  for pid in $pids; do
    printf '正在停止 mdoc（PID %s）…\n' "$pid"
    if ! kill -TERM "$pid" 2>/dev/null && kill -0 "$pid" 2>/dev/null; then
      printf '错误：无法停止 mdoc（PID %s）。\n' "$pid" >&2
      exit 1
    fi
  done
  attempts=0
  while [ -n "$pids" ]; do
    if [ "$attempts" -ge 20 ]; then
      printf '错误：mdoc 进程未退出，已取消覆盖。\n' >&2
      exit 1
    fi
    sleep 0.25
    pids="$(running_pids)"
    attempts=$((attempts + 1))
  done
fi

mv -f "$staged" "$destination"
printf '已安装 %s\n' "$destination"

