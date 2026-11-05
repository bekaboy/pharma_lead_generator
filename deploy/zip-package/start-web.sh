#!/bin/bash
set -e
set +x

cd /app

# Render injects the public port as $PORT (currently 10000). nginx cannot
# read environment variables in its config, so render the listen directive.
PUBLIC_PORT="${PORT:-10000}"
# Webhook secret for X-Telegram-Bot-Api-Secret-Token validation.
# If empty, the nginx config will compare against empty string (effectively disabled).
WEBHOOK_SECRET="${TELEGRAM_WEBHOOK_SECRET:-}"
sed -e "s/__PUBLIC_PORT__/${PUBLIC_PORT}/g" \
    -e "s/__WEBHOOK_SECRET__/${WEBHOOK_SECRET}/g" \
    /app/nginx.conf.template > /app/nginx.conf

# -e stderr: silence nginx trying to open its compiled-in error log as non-root
exec /usr/sbin/nginx -c /app/nginx.conf -e /dev/stderr -g "daemon off;"
