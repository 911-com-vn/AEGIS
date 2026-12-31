#!/usr/bin/env bash
# Check a checkout of AEGIS without network, in company/aegis-worker-dev.
# Usage: self-verify.sh [fast|go|node|console|all|changed|changed-tests|prove|risk]
# changed-tests runs the test files listed in AEGIS_TEST_FILES, one per line.
set -euo pipefail
cd "$(dirname "$0")/.."
[ -d /usr/local/go/bin ] && export PATH="/usr/local/go/bin:$PATH"

# Prefer the compiled Go static binary when available (cgroup-aware CPU
# detection, affected-only dependency graph, ~5ms startup, no bash quoting pitfalls).
if [ "${AEGIS_VERIFY_USE_SH:-0}" != "1" ]; then
  VERIFY_BIN="${AEGIS_VERIFY_BIN:-$(command -v aegis-verify 2>/dev/null || true)}"
  if [ -n "$VERIFY_BIN" ] && [ -x "$VERIFY_BIN" ]; then
    exec "$VERIFY_BIN" "$@"
  fi
fi

detect_cpus() {
  if command -v nproc >/dev/null 2>&1; then
    nproc
  elif [ -n "${NUMBER_OF_PROCESSORS:-}" ]; then
    echo "$NUMBER_OF_PROCESSORS"
  else
    echo 4
  fi
}

# Prevent Git Bash / MSYS on Windows from rewriting POSIX args such as /CN=ca
# inside Go tests (e.g. internal/tls TestRevocationsFromScript).
if [ -n "${MSYSTEM:-}" ] && [ -z "${MSYS_NO_PATHCONV:-}" ]; then
  export MSYS_NO_PATHCONV=1
fi

CPUS="${AEGIS_VERIFY_CPUS:-$(detect_cpus)}"
GO_TEST_TIMEOUT="${AEGIS_GO_TEST_TIMEOUT:-120s}"
GO_PARALLEL="${AEGIS_GO_PARALLEL:-$CPUS}"
VITEST_WORKERS="${AEGIS_VITEST_WORKERS:-$CPUS}"
VITEST_TEST_TIMEOUT="${AEGIS_VITEST_TIMEOUT_MS:-15000}"
CACHE_ROOT="${AEGIS_VERIFY_CACHE:-/cache}"
if [ ! -d "$CACHE_ROOT" ] || [ ! -w "$CACHE_ROOT" ]; then
  CACHE_ROOT="${TMPDIR:-/tmp}/aegis-verify-cache"
  mkdir -p "$CACHE_ROOT" 2>/dev/null || CACHE_ROOT="${TMPDIR:-/tmp}"
fi

# The image carries the packages; elsewhere use what is installed. Tools write
# caches into node_modules, so it has to be a directory of our own.
deps() {
  [ -e "$1/node_modules" ] && return
  mkdir "$1/node_modules"
  find "/opt/aegis-dev/$1/node_modules" -mindepth 1 -maxdepth 1 -exec ln -s -t "$1/node_modules" {} +
}

run_parallel() {
  local tmpdir status=0 i=0 name cmd pid
  local -a names=() pids=() logs=()
  tmpdir="$(mktemp -d)"

  while [ "$#" -ge 2 ]; do
    name="$1"
    cmd="$2"
    shift 2
    names+=("$name")
    logs+=("$tmpdir/$i.log")
    (
      set -euo pipefail
      "$cmd"
    ) >"$tmpdir/$i.log" 2>&1 &
    pids+=("$!")
    i=$((i + 1))
  done

  for i in "${!pids[@]}"; do
    if ! wait "${pids[$i]}"; then
      status=1
      echo "=== FAILED: ${names[$i]} ===" >&2
    else
      echo "=== PASSED: ${names[$i]} ==="
    fi
    cat "${logs[$i]}"
  done
  rm -rf "$tmpdir"
  return "$status"
}

go_vet() {
  go vet -p "$GO_PARALLEL" ./...
}

go_test_all() {
  # Avoid running vet twice; go_vet runs concurrently alongside go_test_all.
  # Unset live Postgres DSNs unless AEGIS_VERIFY_FULL=1 so unit verification
  # stays deterministic and fast (<30s) just like the --network=none sandbox.
  local -a env_prefix=()
  if [ "${AEGIS_VERIFY_FULL:-0}" != "1" ]; then
    env_prefix=(env -u AEGIS_TEST_PG -u AEGIS_PG_DSN)
  fi
  "${env_prefix[@]}" go test -vet=off -timeout "$GO_TEST_TIMEOUT" -p "$GO_PARALLEL" ./...
}

go_checks() {
  run_parallel "go build" go_build "go vet" go_vet "go test" go_test_all
}

go_build() {
  go build -p "$GO_PARALLEL" ./...
}

node_checks() {
  deps node-daemon
  local -a extra=(--test-timeout=30000)
  if node --help 2>&1 | grep -q -- '--test-concurrency'; then
    extra+=(--test-concurrency="$CPUS")
  fi
  node --test "${extra[@]}" node-daemon/test-fixtures/*_test.mjs
}

console_tsc() {
  deps admin-console
  local tsbuildinfo="$CACHE_ROOT/admin-console.tsbuildinfo"
  (cd admin-console && node_modules/.bin/tsc --noEmit --incremental --tsBuildInfoFile "$tsbuildinfo")
}

console_vitest() {
  deps admin-console
  (cd admin-console && node_modules/.bin/vitest run --pool=threads --minWorkers=1 --maxWorkers="$VITEST_WORKERS" --testTimeout="$VITEST_TEST_TIMEOUT")
}

console_checks() {
  deps admin-console
  run_parallel "console tsc" console_tsc "console vitest" console_vitest
}

all_checks() {
  local half=$((CPUS / 2))
  if [ "$half" -lt 2 ]; then
    half=2
  fi
  if [ -z "${AEGIS_GO_PARALLEL:-}" ]; then
    GO_PARALLEL="$half"
  fi
  if [ -z "${AEGIS_VITEST_WORKERS:-}" ]; then
    VITEST_WORKERS="$half"
  fi
  run_parallel "go" go_checks "node" node_checks "console" console_checks
}

changed_files_list() {
  if [ -n "${AEGIS_CHANGED_FILES:-}" ]; then
    printf '%s\n' "$AEGIS_CHANGED_FILES"
    return
  fi
  if command -v git >/dev/null 2>&1 && git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    {
      git diff --name-only origin/main...HEAD 2>/dev/null || git diff --name-only HEAD 2>/dev/null || true
      git status --porcelain 2>/dev/null | sed 's/^...//' || true
    } | sort -u
    return
  fi
  echo "__FALLBACK_ALL__"
}

changed_checks() {
  local run_go=0 run_node=0 run_console=0 f
  local -a tasks=()
  while IFS= read -r f; do
    case "$f" in
      '') ;;
      __FALLBACK_ALL__) all_checks; return ;;
      go.mod | go.sum | *.go | db/migrations/*) run_go=1 ;;
      node-daemon/* | tests/*) run_node=1 ;;
      admin-console/*) run_console=1 ;;
    esac
  done < <(changed_files_list)

  [ "$run_go" -eq 1 ] && tasks+=("go" go_checks)
  [ "$run_node" -eq 1 ] && tasks+=("node" node_checks)
  [ "$run_console" -eq 1 ] && tasks+=("console" console_checks)

  if [ "${#tasks[@]}" -eq 0 ]; then
    echo "no Go, Node, or Admin Console files changed; skipping full verify"
    return 0
  fi
  run_parallel "${tasks[@]}"
}

changed_tests() {
  local go=() node=() console=() f
  while IFS= read -r f; do
    case "$f" in
      '') ;;
      *_test.go) go+=("./$(dirname "$f")") ;;
      admin-console/*.test.ts | admin-console/*.test.tsx) console+=("${f#admin-console/}") ;;
      *.mjs) node+=("$f") ;;
    esac
  done <<<"${AEGIS_TEST_FILES:-}"
  if [ $((${#go[@]} + ${#node[@]} + ${#console[@]})) -eq 0 ]; then
    echo "no test file that this script can run" >&2
    exit 0 # it proves nothing, which the harness reads as such
  fi
  if [ ${#go[@]} -gt 0 ]; then go test -count=1 -p "$GO_PARALLEL" $(printf '%s\n' "${go[@]}" | sort -u); fi
  if [ ${#node[@]} -gt 0 ]; then deps node-daemon; node --test "${node[@]}"; fi
  if [ ${#console[@]} -gt 0 ]; then deps admin-console; (cd admin-console && node_modules/.bin/vitest run --testTimeout="$VITEST_TEST_TIMEOUT" "${console[@]}"); fi
}

case "${1:-all}" in
  changed-tests | prove) changed_tests ;;
  fast | changed) changed_checks ;;
  go) go_checks ;;
  node) node_checks ;;
  console) console_checks ;;
  all) all_checks ;;
  *) echo "usage: $0 [fast|go|node|console|all|changed|changed-tests|prove|risk]" >&2; exit 2 ;;
esac
