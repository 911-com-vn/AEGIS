#!/usr/bin/env bash
# tests/lint/mcp_schema_clean.sh — S11 enforcement.
#
# Per F6 design D3, the rendered MCP `tools/list` schema MUST NOT
# expose `aegis_approve`, `aegis_delegate`, or `aegis_suspend`.

set -euo pipefail
fail=0
forbidden=(aegis_approve aegis_delegate aegis_suspend)

# Renders the schema by running a tiny Go program that imports the
# production registry and emits NewF6MCPRegistry().SchemaJSON().
schema="$(go run ./tests/lint/cmd/mcp_schema_emit)"

for name in "${forbidden[@]}"; do
  # No pipe: grep -q ends early, and with pipefail a match in a long schema
  # would count as none.
  if grep -qE "\"name\": *\"$name\"" <<<"$schema"; then
    echo "S11 FAIL: forbidden tool '$name' present in MCP schema" >&2
    fail=1
  fi
done

if [ "$fail" -eq 0 ]; then
  echo "S11 OK: schema clean (no forbidden names in tools/list)"
  head -3 <<<"$schema"
fi
exit "$fail"
