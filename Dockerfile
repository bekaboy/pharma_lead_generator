# ============================================
# Multi-stage Dockerfile for JustRunMy.App
# Builds Go binaries, runs API + bot + nginx under supervisord
# ============================================

# ============================================
# Build Stage: Compile Go binaries
# ============================================
FROM golang:1.25-alpine AS builder

WORKDIR /build

RUN apk add --no-cache git ca-certificates tzdata

# Reduce Go compiler memory pressure (build host is memory constrained)
ENV GOGC=40 GOMAXPROCS=2

# ---------- Build Telegram Bot ----------
COPY bot/go.mod bot/go.sum ./
# Module proxies intermittently drop connections, so retry rather than fail the
# whole build. Fails only if every attempt fails.
RUN set -e; \
    ok=0; \
    for i in 1 2 3 4 5; do \
      if go mod download; then ok=1; break; fi; \
      echo "go mod download attempt $i failed, retrying"; sleep $((i*5)); \
    done; \
    [ "$ok" = "1" ]
COPY bot/ ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -p 1 -ldflags="-s -w" -o /out/telegram-bot ./cmd/bot

# ---------- Build httpsms API ----------
COPY repo/api/go.mod repo/api/go.sum ./api/
WORKDIR /build/api
# Module proxies intermittently drop connections, so retry rather than fail the
# whole build. Fails only if every attempt fails.
RUN set -e; \
    ok=0; \
    for i in 1 2 3 4 5; do \
      if go mod download; then ok=1; break; fi; \
      echo "go mod download attempt $i failed, retrying"; sleep $((i*5)); \
    done; \
    [ "$ok" = "1" ]
COPY repo/api/ ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -p 1 -ldflags="-s -w" -o /out/http-sms .

# ============================================
# Runtime Stage: Alpine + supervisord + nginx
# nginx is the single public entrypoint (8000/8080/9060)
# ============================================
FROM alpine:3.20

RUN apk add --no-cache \
    ca-certificates \
    tzdata \
    nginx \
    supervisor \
    bash \
    curl

WORKDIR /app

COPY --from=builder /out/http-sms /app/http-sms
COPY --from=builder /out/telegram-bot /app/telegram-bot

COPY deploy/zip-package/supervisord.conf /etc/supervisord.conf
COPY deploy/zip-package/nginx.conf.template /app/nginx.conf.template
COPY deploy/zip-package/start-api.sh /app/start-api.sh
COPY deploy/zip-package/start-bot.sh /app/start-bot.sh
COPY deploy/zip-package/start-web.sh /app/start-web.sh
COPY deploy/zip-package/start-keepalive.sh /app/start-keepalive.sh

# API calls godotenv.Load at boot; an empty .env keeps it from fataling
RUN touch /app/.env

RUN chmod +x /app/start-api.sh /app/start-bot.sh /app/start-web.sh /app/start-keepalive.sh && \
    adduser -D -g '' appuser && \
    chown -R appuser:appuser /app

USER appuser

# The public port is $PORT (10000 on Render) and is rendered into the nginx
# config at runtime by start-web.sh.
EXPOSE 10000

HEALTHCHECK --interval=30s --timeout=10s --start-period=30s --retries=3 \
    CMD curl -fsS "http://localhost:${PORT:-10000}/health" || exit 1

CMD ["/usr/bin/supervisord", "-c", "/etc/supervisord.conf"]
