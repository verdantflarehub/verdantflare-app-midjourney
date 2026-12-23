#!/usr/bin/env bash
set -euo pipefail
trap 'echo desktop_focus_failed; exit 4' ERR
[[ "${1:-}" =~ ^(default|acct_[0-9a-f]{8})$ ]] || exit 2
export DISPLAY=:1
target="mj-$1"
# 实测 Camoufox/Firefox GTK3 主窗口 WM_CLASS 固定为 ("Navigator", "mj-<account_id>")；按 _NET_CLIENT_LIST 顺序（最早映射在前）
wm_class() { xprop -id "$1" WM_CLASS 2>/dev/null | sed -n 's/^WM_CLASS(STRING) = "\(.*\)", "\(.*\)"$/\1 \2/p'; }
mapfile -t all < <(wmctrl -l | awk '{print $1}')
targets=(); others=()
for w in "${all[@]}"; do
  read -r inst cls <<<"$(wm_class "$w")" || true
  if [ "$inst" = "Navigator" ] && [ "$cls" = "$target" ]; then targets+=("$w")
  elif [ "$inst" = "Navigator" ] && [[ "$cls" == mj-* ]]; then others+=("$w"); fi
done
[ "${#targets[@]}" -gt 0 ] || { echo slot_not_running; exit 3; }
wid="${targets[${#targets[@]}-1]}"
for w in "${targets[@]}"; do
  title=$(xprop -id "$w" _NET_WM_NAME 2>/dev/null | sed -n 's/^_NET_WM_NAME(UTF8_STRING) = "\(.*\)"$/\1/p' || true)
  [ -n "$title" ] || title=$(xprop -id "$w" WM_NAME 2>/dev/null | sed -n 's/^WM_NAME(STRING) = "\(.*\)"$/\1/p' || true)
  if [ -n "$title" ] && [ "$title" != "Camoufox" ] && [ "$title" != "Mozilla Firefox" ]; then
    wid="$w"
    break
  fi
done
for w in "${others[@]}"; do xdotool windowminimize "$w" || true; done
wmctrl -i -r "$wid" -b remove,maximized_vert,maximized_horz || true
wmctrl -i -r "$wid" -b add,maximized_vert,maximized_horz
xdotool windowactivate --sync "$wid"
active=$(printf '0x%08x' "$(xdotool getactivewindow)")
[ "$active" = "$(printf '0x%08x' "$wid")" ] || { echo desktop_focus_failed; exit 4; }
echo "focused ${target} windows=${#targets[@]}"
