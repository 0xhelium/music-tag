#!/bin/sh
set -eu

PUID="${PUID:-1000}"
PGID="${PGID:-1000}"

DOWNLOAD_DIR="${TAGFLOW_DOWNLOAD_DIR:-/downloads}"
mkdir -p "${TAGFLOW_DATA_DIR:-/data}" "${DOWNLOAD_DIR}"

if [ "$(id -u)" = "0" ]; then
  chown -R "${PUID}:${PGID}" "${TAGFLOW_DATA_DIR:-/data}" 2>/dev/null || true
  chown -R "${PUID}:${PGID}" "${DOWNLOAD_DIR}" 2>/dev/null || true
  exec su-exec "${PUID}:${PGID}" "$@"
fi

exec "$@"
