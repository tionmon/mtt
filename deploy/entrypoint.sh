#!/bin/sh
set -eu

PUID="${PUID:-0}"
PGID="${PGID:-0}"
UMASK="${UMASK:-022}"
DATA_DIR="${MTT_DATA_DIR:-/data}"
BIN="${MTT_BIN:-/usr/local/bin/mtt}"

umask "$UMASK"
mkdir -p "$DATA_DIR"

if [ "$PUID" = "0" ] && [ "$PGID" = "0" ]; then
  exec "$BIN" "$@"
fi

chown -R "${PUID}:${PGID}" "$DATA_DIR" 2>/dev/null || true
exec su-exec "${PUID}:${PGID}" "$BIN" "$@"
