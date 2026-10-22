#!/bin/bash
set -e
set +x

cd /app

# The API container can be run without the bot so that only the standalone
# bot service owns the Telegram webhook and scheduled jobs.
if [ "${RUN_BOT_IN_API:-true}" = "false" ]; then
  echo "RUN_BOT_IN_API=false; telegram bot disabled in this container"
  exec sleep infinity
fi

# Render injects environment variables directly; never dump them.
exec ./telegram-bot
