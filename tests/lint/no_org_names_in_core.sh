#!/usr/bin/env bash
# AEGIS T9: scan core code dirs for forbidden tokens.
# Scans: internal/ cmd/ node-daemon/ schemas/  (NOT packs/, NOT tests/, NOT docs/)
# Exits 0 if clean, 1 if any forbidden token found.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
FORBIDDEN_FILE="${REPO_ROOT}/tests/lint/forbidden_org_names.txt"

# Directories to scan
SCAN_DIRS=(
  "${REPO_ROOT}/internal"
  "${REPO_ROOT}/cmd"
  "${REPO_ROOT}/node-daemon"
  "${REPO_ROOT}/schemas"
)

# Files to exclude: generated/build output, mirroring .gitignore. Scanning it
# is wrong (it is not source) and makes the lint non-deterministic — a local
# `npm run build` would fail a check that CI passes on a clean checkout.
EXCLUDE_ARGS=(
  --exclude-dir='.git'
  --exclude-dir='node_modules'
  --exclude-dir='dist'
  --exclude-dir='build'
  --exclude-dir='coverage'
)

if [[ ! -f "$FORBIDDEN_FILE" ]]; then
  echo "FATAL: forbidden list not found: $FORBIDDEN_FILE" >&2
  exit 2
fi

# Read forbidden tokens, skipping blank lines and comments
TOKENS=()
while IFS= read -r line; do
    TOKENS+=("$line")
done < <(grep -v -E '^\s*(#|$)' "$FORBIDDEN_FILE")

if [[ ${#TOKENS[@]} -eq 0 ]]; then
  echo "FATAL: forbidden list is empty" >&2
  exit 2
fi

# Build a single grep pattern with -e per token
GREP_ARGS=()
for tok in "${TOKENS[@]}"; do
  GREP_ARGS+=(-e "$tok")
done

# Run grep; capture only file:line:content for matches
# We use --binary-files=without-match to skip binaries.
set +e
MATCHES=$(grep -rn "${EXCLUDE_ARGS[@]}" --binary-files=without-match \
  "${GREP_ARGS[@]}" "${SCAN_DIRS[@]}" 2>/dev/null)
RC=$?
set -e

# grep returns 1 if no matches (clean). Anything else is unexpected.
if [[ $RC -eq 1 ]]; then
  echo "T9 OK: zero forbidden tokens in core"
  exit 0
elif [[ $RC -ne 0 ]]; then
  echo "T9 ERROR: grep failed with code $RC" >&2
  exit 2
fi

echo "T9 FAIL: forbidden tokens found in core code:" >&2
echo "$MATCHES" >&2
echo "" >&2
echo "Move org-specific code to packs/ or rename to generic tokens." >&2
exit 1
