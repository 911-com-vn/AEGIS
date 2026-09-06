#!/usr/bin/env bash
# bin/dev-node.sh — Start AEGIS Node Daemon + local NATS for development
# Usage:  ./bin/dev-node.sh [--no-nats]
#
# Requires: docker, node 22+
# Side effects: starts a `aegis-nats-dev` container if not running; starts
# the daemon in the foreground; tears down NATS on Ctrl-C if we started it.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

NATS_PORT=4222
STARTED_NATS=0
START_NATS=1

# Parse args (currently only --no-nats).
while [[ $# -gt 0 ]]; do
  case "$1" in
    --no-nats) START_NATS=0; shift ;;
    *) shift ;;
  esac
done

cleanup() {
  if [[ "$STARTED_NATS" -eq 1 ]]; then
    echo "tearing down aegis-nats-dev container"
    docker rm -f aegis-nats-dev >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT INT TERM

if [[ "$START_NATS" -eq 1 ]] && ! docker ps --format '{{.Names}}' | grep -q '^aegis-nats-dev$'; then
  echo "starting aegis-nats-dev on port $NATS_PORT"
  docker run -d --name aegis-nats-dev -p "$NATS_PORT:4222" nats:2.10 -js >/dev/null
  STARTED_NATS=$START_NATS
  sleep 2
fi

export AEGIS_NATS_URL="nats://localhost:$NATS_PORT"
export AEGIS_GATEWAY_WSS_URL="${AEGIS_GATEWAY_WSS_URL:-ws://localhost:8443/aegis/v1/tunnel}"

echo "starting node daemon (Ctrl-C to stop)"
exec node node-daemon/daemon.mjs \
  --node-id="${AEGIS_NODE_ID:-node_local_01}" \
  --gateway-url="$AEGIS_GATEWAY_WSS_URL"
