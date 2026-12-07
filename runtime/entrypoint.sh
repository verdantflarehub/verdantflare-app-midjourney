#!/usr/bin/env bash
set -euo pipefail
mkdir -p /data/midjourney /run/midjourney /home/app/.cache
exec /usr/bin/supervisord -n -c /opt/midjourney/runtime/supervisord.conf
