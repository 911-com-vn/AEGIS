#!/usr/bin/env bash
# scripts/verify-mcp-bins.sh — CI gate for the worker image's agent/MCP binaries.
#
# Why this exists (docs/architecture/aegis-container-agent-lessons.md §3.4):
# `npm install -g <pkg>` can succeed while shipping **no binary at all**. The npm
# package named `codegraph` is an empty placeholder; only
# `@colbymchenry/codegraph` ships `bin: { codegraph: ... }`. A plain image build
# catches none of that — the failure surfaces at run time as
# `ENOENT: posix_spawn '/opt/homebrew/bin/gitnexus'` or a silently dropped MCP
# server, i.e. only when an agent actually tries to start it.
#
# This script fails the build when a promised binary is missing or cannot run.
#
# Usage:
#   scripts/verify-mcp-bins.sh                      # uses company/aegis-worker:v2.0
#   AEGIS_WORKER_IMAGE=company/aegis-worker:v2.0 scripts/verify-mcp-bins.sh

set -euo pipefail

IMAGE="${AEGIS_WORKER_IMAGE:-company/aegis-worker:v2.0}"

if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
  echo "verify-mcp-bins: image '$IMAGE' not found locally." >&2
  echo "  build it first:  docker build -f docker/Dockerfile.aegis-worker -t $IMAGE ." >&2
  exit 2
fi

echo "verify-mcp-bins: checking $IMAGE"

# Run as the real container user (uid 10001) — a binary that exists but is not
# executable by the agent user is just as broken as a missing one.
docker run --rm --user 10001:10001 --entrypoint sh "$IMAGE" -c '
set -u
fail=0

# require <bin> [version-args...]
require() {
  bin="$1"; shift
  if ! command -v "$bin" >/dev/null 2>&1; then
    echo "  MISSING  $bin"; fail=1; return 0
  fi
  if [ "$#" -gt 0 ]; then
    if out="$("$bin" "$@" 2>&1 | head -1)"; then
      echo "  OK       $bin -> $out"
    else
      echo "  BROKEN   $bin ($* failed)"; fail=1
    fi
  else
    echo "  OK       $bin"
  fi
}

echo "  -- coding agent CLIs --"
require claude --version
require codex  --version

echo "  -- MCP servers --"
require gitnexus --version
require codegraph --version

# mcp-server-postgres speaks stdio and blocks, so never invoke it without a
# client; assert the binary plus its entry point instead.
if command -v mcp-server-postgres >/dev/null 2>&1; then
  echo "  OK       mcp-server-postgres"
else
  echo "  MISSING  mcp-server-postgres"; fail=1
fi
if [ -f /usr/local/lib/node_modules/@modelcontextprotocol/server-postgres/dist/index.js ]; then
  echo "  OK       @modelcontextprotocol/server-postgres entry point"
else
  echo "  MISSING  @modelcontextprotocol/server-postgres/dist/index.js"; fail=1
fi

exit $fail
'

status=$?
if [ "$status" -eq 0 ]; then
  echo "verify-mcp-bins: all binaries present and runnable ✓"
else
  echo "verify-mcp-bins: FAILED — the image does not deliver what the matrix advertises." >&2
  echo "  See docs/architecture/engine-provider-matrix.md §7 and lessons §3.4." >&2
fi
exit $status
