#!/usr/bin/env bash
# Non-destructive AEGIS production environment readiness check (never prints secret values).
set -euo pipefail

env_file="${1:-.env}"
if [ -f "$env_file" ]; then
  set -a
  # shellcheck disable=SC1090
  source "$env_file"
  set +a
fi

required=(
  AEGIS_PG_DSN
  AEGIS_REDIS_ADDR
  AEGIS_NATS_URL
  AEGIS_NODE_TOKEN
  AEGIS_TLS_CERT_FILE
  AEGIS_TLS_KEY_FILE
  AEGIS_TLS_CLIENT_CA_FILE
  AEGIS_WORKLOAD_JWT_KEY
  AEGIS_PREVIEW_TICKET_SECRET
  AEGIS_METRICS_TOKEN
  AEGIS_MCP_URL
)
recommended=(
  AEGIS_TLS_CLIENT_CRL_FILE
  AEGIS_EMBED_URL
  AEGIS_ARTIFACT_S3_BUCKET
  AEGIS_GITHUB_APP_ID
  AEGIS_ROUTER_CLASSIFIER_URL
)

missing=0
echo "== Required production env vars =="
for k in "${required[@]}"; do
  v="${!k:-}"
  if [ -z "$v" ]; then
    echo "  [MISSING] $k"
    missing=$((missing + 1))
  else
    note=""
    if [ "$k" = "AEGIS_NATS_URL" ] && [[ "$v" != tls://* ]]; then
      note=" (WARN: expected tls://)"
    fi
    echo "  [OK]      $k$note"
  fi
done

echo ""
echo "== Recommended optional env vars =="
for k in "${recommended[@]}"; do
  if [ -z "${!k:-}" ]; then
    echo "  [UNSET]   $k"
  else
    echo "  [OK]      $k"
  fi
done

if [ "$missing" -gt 0 ]; then
  echo ""
  echo "Result: $missing required variable(s) missing."
  exit 1
fi
echo ""
echo "Result: All required production variables are set."
