# Stage 1: Build React + TypeScript WebUI (runs natively on build host)
FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder
WORKDIR /src/frontend
RUN npm install -g pnpm@10
COPY frontend/package.json frontend/pnpm-lock.yaml* ./
RUN pnpm install --frozen-lockfile || pnpm install
COPY frontend/ ./
RUN pnpm run build

# Stage 2: Build pure-Go static binary (CGO_ENABLED=0, cross-compiled natively)
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web-builder /src/internal/webui/dist ./internal/webui/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/tagflow ./cmd/tagflow

# Stage 3: Minimal NAS-friendly runtime image with PUID/PGID support
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata su-exec
WORKDIR /app
COPY --from=go-builder /out/tagflow /usr/local/bin/tagflow
COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN sed -i 's/\r$//' /usr/local/bin/docker-entrypoint.sh && chmod +x /usr/local/bin/docker-entrypoint.sh

ENV TAGFLOW_ADDR=":8787" \
    TAGFLOW_DATA_DIR="/data" \
    TAGFLOW_MUSIC_DIRS="/music" \
    TAGFLOW_DOWNLOAD_DIR="/downloads" \
    PUID="1000" \
    PGID="1000" \
    TZ="Asia/Shanghai"

VOLUME ["/data", "/music", "/downloads"]
EXPOSE 8787

ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
CMD ["tagflow"]
