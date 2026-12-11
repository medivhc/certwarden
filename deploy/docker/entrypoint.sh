#!/bin/sh
# Container entrypoint: select warden-server or warden-agent from the image.
set -eu

role="${CERTWARDEN_ROLE:-server}"
case "$role" in
  server)
    binary="/usr/local/bin/warden-server"
    ;;
  agent)
    binary="/usr/local/bin/warden-agent"
    ;;
  *)
    echo "certwarden-entrypoint: CERTWARDEN_ROLE must be server or agent, got '$role'" >&2
    exit 64
    ;;
esac

exec "$binary" "$@"
