#!/bin/sh
set -eu

PUID="${PUID:-0}"
PGID="${PGID:-0}"
UMASK="${UMASK:-022}"
DATA_DIR="${MTT_DATA_DIR:-/data}"

umask "$UMASK"
mkdir -p "$DATA_DIR"

if [ "$PUID" = "0" ] && [ "$PGID" = "0" ]; then
  exec /usr/local/bin/mtt "$@"
fi

chown -R "${PUID}:${PGID}" "$DATA_DIR" 2>/dev/null || true
exec su-exec "${PUID}:${PGID}" /usr/local/bin/mtt "$@"
