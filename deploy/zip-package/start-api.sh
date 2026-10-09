#!/bin/bash
set -e
set +x

cd /app

# Render injects environment variables directly. /app/.env exists (empty)
# only to satisfy the API's godotenv.Load() at boot.
export APP_HOST=127.0.0.1
export APP_PORT=${INTERNAL_API_PORT:-18000}

exec ./http-sms
