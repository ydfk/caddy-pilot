# syntax=docker/dockerfile:1.7

ARG CADDY_VERSION=2
ARG APP_VERSION=dev

FROM node:22-alpine AS frontend-build
WORKDIR /src/frontend
RUN corepack enable && corepack prepare pnpm@10.6.2 --activate
COPY frontend/package.json frontend/pnpm-lock.yaml frontend/pnpm-workspace.yaml ./
RUN --mount=type=cache,target=/root/.local/share/pnpm/store \
    pnpm install --frozen-lockfile
COPY frontend/ ./
RUN pnpm build

FROM golang:1.25-alpine AS backend-build
ARG APP_VERSION
RUN apk add --no-cache build-base
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY backend/ ./
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=1 GOOS=linux go build -trimpath -ldflags="-s -w -X go-fiber-starter/pkg/version.Current=${APP_VERSION}" -o /out/caddypilot ./cmd

FROM caddy:${CADDY_VERSION}-builder-alpine AS caddy-build
COPY caddy-modules/alidns /src/caddy-modules/alidns
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    xcaddy build \
      --with github.com/caddy-dns/alidns=/src/caddy-modules/alidns \
      --with github.com/caddy-dns/cloudflare@v0.2.4 \
      --with github.com/mholt/caddy-l4@v0.1.3 \
      --with github.com/caddyserver/forwardproxy@v0.0.0-20260321230143-0aab84dad4fc
RUN set -eu; modules="$(/usr/bin/caddy list-modules)"; \
    for module in dns.providers.alidns dns.providers.cloudflare http.handlers.forward_proxy \
      http.matchers.expression layer4 caddy.listeners.layer4 layer4.handlers.close \
      layer4.handlers.proxy layer4.handlers.tls layer4.matchers.tls layer4.matchers.not \
      layer4.matchers.remote_ip layer4.matchers.remote_ip_list tls.handshake_match.alpn; do \
      printf '%s\n' "$modules" | grep -Fxq "$module" || { echo "Missing Caddy module: $module" >&2; exit 1; }; \
    done

FROM caddy:${CADDY_VERSION}-alpine
RUN apk add --no-cache ca-certificates tzdata \
    && mkdir -p /app/backend/config /app/frontend /data/runtime /data/caddy \
    && chmod 0755 /data

WORKDIR /app/backend
COPY --from=frontend-build /src/frontend/dist/ /app/frontend/
COPY --from=backend-build /out/caddypilot /app/backend/caddypilot
COPY --from=caddy-build /usr/bin/caddy /usr/bin/caddy
COPY backend/config/config.yaml /app/backend/config/config.yaml
COPY docker/entrypoint.sh /usr/local/bin/caddypilot-entrypoint
RUN chmod 0755 /app/backend/caddypilot /usr/local/bin/caddypilot-entrypoint

ENV APP_ENV=production \
    CADDY_ADMIN_API=http://127.0.0.1:2019 \
    CADDY_BINARY=/usr/bin/caddy \
    CADDY_DATA_DIR=/data/caddy \
    CADDYPILOT_RUNTIME_DIR=/data/runtime \
    CADDYPILOT_BACKEND_ADDR=127.0.0.1:25610 \
    CADDYPILOT_FRONTEND_DIR=/app/frontend \
    CADDYPILOT_LOG_DIR=/data/logs \
    CADDYPILOT_MANAGE_ADDR=:8080 \
    CADDYPILOT_HTTP_PORT=80 \
    CADDYPILOT_HTTPS_PORT=443 \
    CADDYPILOT_PASSKEY_RP_ID=localhost \
    CADDYPILOT_PASSKEY_RP_NAME=CaddyPilot \
    CADDYPILOT_PASSKEY_ORIGINS=http://localhost:8080 \
    DATABASE_DSN=/data/caddypilot.db \
    PYTHONWARNINGS=ignore \
    TZ=Asia/Shanghai

EXPOSE 80 443 8080
VOLUME ["/data"]
ENTRYPOINT ["/usr/local/bin/caddypilot-entrypoint"]
