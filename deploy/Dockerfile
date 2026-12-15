FROM node:22-alpine AS web-builder
WORKDIR /web
COPY web/ ./
RUN if [ -f pnpm-lock.yaml ]; then \
      corepack enable && pnpm install --frozen-lockfile && pnpm build; \
    elif [ -f package-lock.json ]; then \
      npm ci --no-audit --no-fund && npm run build; \
    else \
      npm install --no-package-lock --no-audit --no-fund && npm run build; \
    fi

FROM golang:1.23-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /web/dist/ ./web/dist/
ARG SHIPHUB_VERSION=dev
ARG SHIPHUB_COMMIT=
ARG SHIPHUB_BUILD_TIME=
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X shiphub/internal/version.Version=${SHIPHUB_VERSION} -X shiphub/internal/version.Commit=${SHIPHUB_COMMIT} -X shiphub/internal/version.BuildTime=${SHIPHUB_BUILD_TIME}" -o /out/shiphub ./cmd/shiphub

FROM alpine:3.21 AS runtime
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=go-builder /out/shiphub /app/shiphub
COPY deploy/backup.sh /app/backup.sh
COPY deploy/shiphub.crontab /etc/crontabs/root
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/app/shiphub"]
