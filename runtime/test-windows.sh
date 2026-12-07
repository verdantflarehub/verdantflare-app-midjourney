#!/usr/bin/env bash
set -euo pipefail
Xvfb :1 -screen 0 1600x900x24 &
xpid=$!
trap 'kill "$xpid" "${opid:-}" 2>/dev/null || true' EXIT
for _ in $(seq 1 100); do test -S /tmp/.X11-unix/X1 && break; sleep 0.1; done
openbox --config-file /opt/midjourney/runtime/openbox-rc.xml &
opid=$!
for _ in $(seq 1 50); do wmctrl -m >/dev/null 2>&1 && break; sleep 0.1; done
/opt/camoufox/venv/bin/python -B /opt/midjourney/tests/windowcheck.py
