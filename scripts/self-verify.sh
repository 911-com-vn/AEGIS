#!/usr/bin/env bash
# Check a checkout of AEGIS without network, in company/aegis-worker-dev.
# Usage: self-verify.sh [go|node|console|all|changed-tests]
# changed-tests runs the test files listed in AEGIS_TEST_FILES, one per line.
set -euo pipefail
cd "$(dirname "$0")/.."

# The image carries the packages; elsewhere use what is installed. Tools write
# caches into node_modules, so it has to be a directory of our own.
deps() {
  [ -e "$1/node_modules" ] && return
  mkdir "$1/node_modules"
  find "/opt/aegis-dev/$1/node_modules" -mindepth 1 -maxdepth 1 -exec ln -s -t "$1/node_modules" {} +
}

go_checks() {
  go build ./...
  go vet ./...
  go test -vet=off ./...
}

node_checks() {
  deps node-daemon
  node --test node-daemon/test-fixtures/*_test.mjs
}

console_checks() {
  deps admin-console
  (cd admin-console && node_modules/.bin/tsc --noEmit && node_modules/.bin/vitest run)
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
  if [ ${#go[@]} -gt 0 ]; then go test -count=1 -vet=off $(printf '%s\n' "${go[@]}" | sort -u); fi
  if [ ${#node[@]} -gt 0 ]; then deps node-daemon; node --test "${node[@]}"; fi
  if [ ${#console[@]} -gt 0 ]; then deps admin-console; (cd admin-console && node_modules/.bin/vitest run "${console[@]}"); fi
}

case "${1:-all}" in
  changed-tests) changed_tests ;;
  go) go_checks ;;
  node) node_checks ;;
  console) console_checks ;;
  all) go_checks; node_checks; console_checks ;;
  *) echo "usage: $0 [go|node|console|all|changed-tests]" >&2; exit 2 ;;
esac
