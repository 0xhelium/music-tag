#!/bin/sh
set -eu

PUID="${PUID:-1000}"
PGID="${PGID:-1000}"

mkdir -p "${TAGFLOW_DATA_DIR:-/data}"

if [ "$(id -u)" = "0" ]; then
  chown -R "${PUID}:${PGID}" "${TAGFLOW_DATA_DIR:-/data}" 2>/dev/null || true
  exec su-exec "${PUID}:${PGID}" "$@"
fi

exec "$@"
