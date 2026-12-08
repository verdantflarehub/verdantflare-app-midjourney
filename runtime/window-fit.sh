#!/usr/bin/env bash
set -u
export DISPLAY=:1
last=""
while true; do
  if [ -S /tmp/.X11-unix/X1 ]; then
    cur=$(xprop -root _NET_DESKTOP_GEOMETRY 2>/dev/null || true)
    if [ -n "$cur" ] && [ "$cur" != "$last" ]; then
      last="$cur"
      sleep 0.3
      active=$(xdotool getactivewindow 2>/dev/null || true)
      if [ -n "$active" ]; then
        wid=$(printf '0x%08x' "$active")
        wmctrl -i -r "$wid" -b remove,maximized_vert,maximized_horz 2>/dev/null || true
        wmctrl -i -r "$wid" -b add,maximized_vert,maximized_horz 2>/dev/null || true
      fi
    fi
  fi
  sleep 1.5
done
