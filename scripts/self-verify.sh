#!/usr/bin/env bash
# Check a checkout of AEGIS without network, in company/aegis-worker-dev.
# Usage: self-verify.sh [go|node|console|all]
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
  go test ./...
}

node_checks() {
  deps node-daemon
  node --test node-daemon/test-fixtures/*_test.mjs
}

console_checks() {
  deps admin-console
  (cd admin-console && node_modules/.bin/tsc --noEmit && node_modules/.bin/vitest run)
}

case "${1:-all}" in
  go) go_checks ;;
  node) node_checks ;;
  console) console_checks ;;
  all) go_checks; node_checks; console_checks ;;
  *) echo "usage: $0 [go|node|console|all]" >&2; exit 2 ;;
esac
