#!/bin/sh
# ============================================================================
# Twilight Docker Entrypoint
# ============================================================================
# - Ensures /app/data subdirectories exist
# - Seeds minimal /app/data/config.toml on first boot if missing
# - Fixes host-bind mount permissions and drops privileges to user "twilight"
# ============================================================================

set -eu

mkdir -p /app/data/uploads /app/data/db/backups

if [ ! -f /app/data/config.toml ] && [ -f /etc/twilight/config.docker.toml ]; then
    cp /etc/twilight/config.docker.toml /app/data/config.toml
    echo "[entrypoint] initialized /app/data/config.toml from minimal template" >&2
fi

if [ "$(id -u)" = "0" ]; then
    chown twilight:twilight /app/data /app/data/db /app/data/db/backups /app/data/uploads
    if [ -f /app/data/config.toml ]; then
        chown twilight:twilight /app/data/config.toml
    fi
    exec gosu twilight /usr/local/bin/twilight "$@"
fi

exec /usr/local/bin/twilight "$@"
