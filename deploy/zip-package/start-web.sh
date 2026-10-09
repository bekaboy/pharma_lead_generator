#!/bin/bash
set -e
set +x

cd /app

# Render injects the public port as $PORT (currently 10000). nginx cannot
# read environment variables in its config, so render the listen directive.
PUBLIC_PORT="${PORT:-10000}"
sed "s/__PUBLIC_PORT__/${PUBLIC_PORT}/g" /app/nginx.conf.template > /app/nginx.conf

# -e stderr: silence nginx trying to open its compiled-in error log as non-root
exec /usr/sbin/nginx -c /app/nginx.conf -e /dev/stderr -g "daemon off;"
