#!/usr/bin/env bash
# AEGIS Red-Before / Green-After Prove Harness (scripts/prove.sh)
# Proves that a new/modified test FAILS on the merge-base (old code) and PASSES
# on HEAD (new code), followed by the full regression suite.
#
# Usage:
#   scripts/prove.sh --test-cmd "<cmd>" --test-files "path1,path2" [--suite-cmd "<cmd>"] [--base origin/main]

set -euo pipefail

BASE_REF="origin/main"
TEST_CMD=""
SUITE_CMD=""
TEST_FILES=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --base) BASE_REF="$2"; shift 2 ;;
    --test-cmd) TEST_CMD="$2"; shift 2 ;;
    --suite-cmd) SUITE_CMD="$2"; shift 2 ;;
    --test-files) TEST_FILES="$2"; shift 2 ;;
    *) echo "Unknown arg: $1" >&2; exit 2 ;;
  esac
done

if [[ -z "$TEST_CMD" ]]; then
  echo "ERROR: --test-cmd is required" >&2
  exit 2
fi

if [[ "$BASE_REF" == *".."* || ! "$BASE_REF" =~ ^[A-Za-z0-9][A-Za-z0-9._/@~^-]{0,127}$ ]]; then
  echo "ERROR: unsafe --base ref: $BASE_REF" >&2
  exit 2
fi

BASE_SHA="$(git merge-base "$BASE_REF" HEAD 2>/dev/null || git rev-parse HEAD~1)"
TMP_WT="$(mktemp -d "${TMPDIR:-/tmp}/aegis-prove.XXXXXX")"

cleanup() {
  git worktree remove --force "$TMP_WT" >/dev/null 2>&1 || rm -rf "$TMP_WT"
}
trap cleanup EXIT

git worktree add --detach "$TMP_WT" "$BASE_SHA" >/dev/null 2>&1

if [[ -z "$TEST_FILES" ]]; then
  TEST_FILES="$(git diff --name-only "$BASE_SHA" HEAD | grep -E '(_test\.go|\.test\.[cm]?[jt]sx?$|\.spec\.[cm]?[jt]sx?$|_test\.py$|tests/)' | tr '\n' ',' | sed 's/,$//')"
fi

if [[ -z "$TEST_FILES" ]]; then
  echo "REFUSED: no new or modified test files found between $BASE_SHA and HEAD" >&2
  exit 1
fi

IFS=',' read -r -a FILES_ARR <<< "$TEST_FILES"
for f in "${FILES_ARR[@]}"; do
  [[ -z "$f" ]] && continue
  if [[ "$f" == /* || "$f" == *".."* || "$f" == *":"* ]]; then
    echo "REFUSED: unsafe test file path: $f" >&2
    exit 2
  fi
  if [[ -L "$f" ]]; then
    echo "REFUSED: symlink test file forbidden: $f" >&2
    exit 2
  fi
  if [[ -f "$f" ]]; then
    mkdir -p "$TMP_WT/$(dirname "$f")"
    cp "$f" "$TMP_WT/$f"
  fi
done

echo "[prove] Step 1/3: Running test on OLD code ($BASE_SHA) — MUST FAIL..."
set +e
(cd "$TMP_WT" && bash -lc "$TEST_CMD")
BEFORE_RC=$?
set -e

if [[ "$BEFORE_RC" -eq 0 ]]; then
  echo "REFUSED: lazy_test_passed_on_base (test passed on $BASE_SHA without your fix!)" >&2
  exit 1
fi
echo "[prove] Step 1/3 OK: failed as expected on base (exit=$BEFORE_RC)."

echo "[prove] Step 2/3: Running test on NEW code (HEAD) — MUST PASS..."
bash -lc "$TEST_CMD"
echo "[prove] Step 2/3 OK: passed on HEAD."

if [[ -n "$SUITE_CMD" ]]; then
  echo "[prove] Step 3/3: Running full regression suite..."
  bash -lc "$SUITE_CMD"
  echo "[prove] Step 3/3 OK: full suite passed."
fi

echo "PROVED: red before ($BEFORE_RC), green after (0)."
