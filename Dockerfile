# ============================================================================
# Twilight Go Backend — Multi-stage Docker build
# ============================================================================
# Usage:
#   docker build -t twilight-backend .
#   docker run -v ./config.toml:/app/config.toml twilight-backend
#
# Run modes:
#   all       — API + scheduler + bot (single process, recommended for Docker)
#   api       — API only
#   scheduler — scheduler only
#   bot       — Telegram bot only
# ============================================================================

# ---- Stage 1: Build Go binary ----
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS build

WORKDIR /src

# Cache Go module downloads
COPY go.mod go.sum ./
RUN go mod download

# Build the binary
COPY . .
ARG TARGETOS=linux
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH:-$(go env GOARCH)} \
    go build -trimpath -ldflags="-s -w" -o bin/twilight ./cmd/twilight

# ---- Stage 2: Minimal runtime ----
FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates \
        curl \
        gosu \
        tzdata \
    && rm -rf /var/lib/apt/lists/*

# Create non-root user
RUN groupadd -r twilight -g 1001 && useradd -r -g twilight -u 1001 -m twilight

COPY --from=build /src/bin/twilight /usr/local/bin/twilight
COPY deploy/docker/config.docker.toml /etc/twilight/config.docker.toml
COPY deploy/docker/entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN sed -i 's/\r$//' /usr/local/bin/docker-entrypoint.sh \
    && chmod +x /usr/local/bin/docker-entrypoint.sh \
    && mkdir -p /app/data/db/backups /app/data/uploads \
    && chown -R twilight:twilight /app

WORKDIR /app/data

# Entrypoint initializes /app/data/config.toml if missing and drops privileges to twilight (1001)
ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
CMD ["all", "--host", "0.0.0.0", "--port", "5000", "--config", "config.toml"]

EXPOSE 5000

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD twilight version || exit 1

STOPSIGNAL SIGTERM
