#!/bin/bash
set -u
set +x

# Free Render web services spin down after 15 minutes without inbound traffic.
# The Telegram bot now lives in this container, so a spun-down service means
# commands and button presses get a 502 until the next cold start. A request to
# our own public URL travels through Render's edge and therefore counts as
# inbound traffic, which keeps the single always-on service warm.
#
# Keep the interval below 15 minutes with margin: a slow deploy or a brief
# network blip must not let the instance idle past the spin-down window.
BASE="${RENDER_EXTERNAL_URL:-}"
if [ -z "$BASE" ]; then
  echo "keepalive: RENDER_EXTERNAL_URL is not set; keepalive disabled"
  exec sleep infinity
fi

URL="${BASE%/}/health"
INTERVAL="${KEEPALIVE_INTERVAL_SECONDS:-540}"

# Let nginx bind and the API pass its own health check before the first probe.
sleep 45

while true; do
  CODE="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 "$URL" 2>/dev/null || true)"
  echo "keepalive: GET $URL -> ${CODE:-error}"
  sleep "$INTERVAL"
done
