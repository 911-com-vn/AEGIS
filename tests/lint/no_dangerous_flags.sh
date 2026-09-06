#!/usr/bin/env bash
# T-lint / S1: scan node-daemon/ for forbidden agent CLI flags
# S1 per spec: no --dangerously-skip-permissions or equivalent.
# This is the local equivalent; the spec's full lint lives in tests/lint/no_dangerous_flags.sh.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

TOKENS=(
  "--dangerously-skip-permissions"
  "--no-confirmations"
  "--yolo"
  "--no-permissions"
)

GREP_ARGS=()
for tok in "${TOKENS[@]}"; do
  GREP_ARGS+=(-e "$tok")
done

set +e
MATCHES=$(grep -rn --binary-files=without-match "${GREP_ARGS[@]}" \
  --include='*.mjs' \
  --include='*.js' \
  --include='*.json' \
  --include='*.yml' \
  --include='*.yaml' \
  --include='Dockerfile*' \
  "${REPO_ROOT}/node-daemon" \
  "${REPO_ROOT}/docker" 2>/dev/null)
RC=$?
set -e

if [[ $RC -eq 1 ]]; then
  echo "S1 OK: zero dangerous flags in node-daemon/"
  exit 0
fi

echo "S1 FAIL: dangerous flags found:" >&2
echo "$MATCHES" >&2
exit 1
