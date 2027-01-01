#!/bin/sh
set -eu

NODE_ID="${AEGIS_NODE_ID:-node_burst_fly}"
TS_PID=""

cleanup() {
  if [ -n "${TS_PID}" ]; then
    tailscale logout >/dev/null 2>&1 || true
    kill "${TS_PID}" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT INT TERM

# Optional ephemeral Tailscale join so the Fly.io Firecracker microVM can reach
# private Gateway WSS and NATS endpoints over the Tailnet.
if [ -n "${TS_AUTHKEY:-}" ]; then
  echo "[burst-entrypoint] starting tailscaled for ${NODE_ID}..."
  if [ -c /dev/net/tun ]; then
    tailscaled --state=mem: --tun=tailscale0 >/tmp/tailscaled.log 2>&1 &
  else
    tailscaled --state=mem: --tun=userspace-networking >/tmp/tailscaled.log 2>&1 &
  fi
  TS_PID=$!

  # Wait for tailscaled socket
  i=0
  while [ ! -S /var/run/tailscale/tailscaled.sock ] && [ "$i" -lt 20 ]; do
    sleep 0.5
    i=$((i + 1))
  done

  TS_HOST="$(printf '%s' "${NODE_ID}" | tr '_' '-' | tr '[:upper:]' '[:lower:]' | sed 's/[^a-z0-9-]/-/g; s/^-*//; s/-*$//')"
  if [ -z "${TS_HOST}" ]; then TS_HOST="aegis-burst"; fi
  echo "[burst-entrypoint] joining tailnet as ${TS_HOST} (node=${NODE_ID})..."
  tailscale up \
    --authkey="${TS_AUTHKEY}" \
    --hostname="${TS_HOST}" \
    --accept-dns=true \
    --accept-routes=false

  TS_IP="$(tailscale ip -4 2>/dev/null | head -n 1 || true)"
  echo "[burst-entrypoint] tailnet online ip=${TS_IP:-unknown}"
fi

# Normalize Gateway WebSocket URL from AEGIS_GATEWAY_WSS_URL or AEGIS_GATEWAY_URL
GW_WSS="${AEGIS_GATEWAY_WSS_URL:-}"
if [ -z "${GW_WSS}" ] && [ -n "${AEGIS_GATEWAY_URL:-}" ]; then
  case "${AEGIS_GATEWAY_URL}" in
    ws://*|wss://*)
      GW_WSS="${AEGIS_GATEWAY_URL}"
      ;;
    https://*)
      GW_WSS="wss://${AEGIS_GATEWAY_URL#https://}"
      ;;
    http://*)
      GW_WSS="ws://${AEGIS_GATEWAY_URL#http://}"
      ;;
    *)
      GW_WSS="ws://${AEGIS_GATEWAY_URL}"
      ;;
  esac
  case "${GW_WSS}" in
    */aegis/v1/tunnel) ;;
    */) GW_WSS="${GW_WSS}aegis/v1/tunnel" ;;
    *)  GW_WSS="${GW_WSS}/aegis/v1/tunnel" ;;
  esac
fi
if [ -z "${GW_WSS}" ]; then
  GW_WSS="ws://127.0.0.1:8443/aegis/v1/tunnel"
fi

NATS_URL="${AEGIS_NATS_URL:-nats://127.0.0.1:4222}"
WORKSPACE_MOUNT="${AEGIS_WORKSPACE_SRC:-/var/data/workspaces}:/app/workspaces"

echo "[burst-entrypoint] launching aegis-node as non-root agent (uid=10001) node-id=${NODE_ID} gateway=${GW_WSS} idle_exit_ms=${AEGIS_BURST_IDLE_EXIT_MS:-180000}"

if id -u agent >/dev/null 2>&1 && command -v setpriv >/dev/null 2>&1; then
  HOME=/home/agent USER=agent LOGNAME=agent setpriv --reuid=10001 --regid=10001 --init-groups \
    node /app/daemon.mjs \
      --node-id="${NODE_ID}" \
      --gateway-url="${GW_WSS}" \
      --nats-url="${NATS_URL}" \
      --workspace-mount="${WORKSPACE_MOUNT}" &
else
  node /app/daemon.mjs \
    --node-id="${NODE_ID}" \
    --gateway-url="${GW_WSS}" \
    --nats-url="${NATS_URL}" \
    --workspace-mount="${WORKSPACE_MOUNT}" &
fi
CHILD_PID=$!

wait "${CHILD_PID}"
EXIT_CODE=$?
echo "[burst-entrypoint] aegis-node exited with code=${EXIT_CODE}"
exit "${EXIT_CODE}"
