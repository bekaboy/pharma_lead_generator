#!/bin/bash
set -e
set +x

cd /app

# Render injects environment variables directly; never dump them.
exec ./telegram-bot
