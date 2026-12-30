#!/usr/bin/env bash
# Decide which CI jobs a change needs. Prints key=value lines for GITHUB_OUTPUT:
#
#   fast        lint, Go tests, Node unit tests
#   code        import graph
#   backend     migrations
#   e2e         factory end-to-end tests (gateway events + full workflow)
#   container   worker image and container isolation tests
#
# When anything is unclear it answers true: a needless run costs minutes, a
# missing one hides a bug.
#
# Usage: ci-plan.sh pull_request   HEAD is the merge of the PR into its base
#        ci-plan.sh push           HEAD is a commit on main; needs GH_TOKEN and
#                                  GITHUB_REPOSITORY
#        ci-plan.sh schedule       always run full suite
set -uo pipefail

answer() { printf 'fast=%s\ncode=%s\nbackend=%s\ne2e=%s\ncontainer=%s\n' "$@"; exit 0; }

# Whether CI passed for a PR with exactly the content of this commit of main.
already_tested() {
  local sha tree head
  sha=$(git rev-parse HEAD) && tree=$(git rev-parse 'HEAD^{tree}') || return 1
  for head in $(gh api "repos/$GITHUB_REPOSITORY/commits/$sha/pulls" --jq '.[] | select(.merged_at != null) | .head.sha'); do
    [ "$(gh api "repos/$GITHUB_REPOSITORY/git/commits/$head" --jq .tree.sha)" = "$tree" ] || continue
    [ "$(gh api "repos/$GITHUB_REPOSITORY/actions/workflows/ci.yml/runs?head_sha=$head&event=pull_request&status=success&per_page=1" --jq .total_count)" -gt 0 ] && return 0
  done
  return 1
}

if [ "${1:-}" = schedule ]; then
  answer true true true true true
fi

if [ "${1:-}" = merge_group ]; then
  base="${MERGE_GROUP_BASE_SHA:-HEAD^1}"
  files=$(git diff --no-renames --name-only "$base" HEAD 2>/dev/null) && [ -n "$files" ] || answer true true true true true
elif [ "${1:-}" != pull_request ]; then
  if already_tested 2>/dev/null; then
    echo "The pull request passed CI with this exact content; not testing it again." >&2
    answer false false false false false
  fi
  answer true true true true true
else
  # --no-renames lists a moved file under its old path too.
  files=$(git diff --no-renames --name-only HEAD^1 HEAD) && [ -n "$files" ] || answer true true true true true
fi

matches() { if grep -qE "$1" <<<"$files"; then echo true; else echo false; fi; }
matches_other_than() { if grep -qvE "$1" <<<"$files"; then echo true; else echo false; fi; }

# Go and Node tests read files in docs/, so fast is always needed.
# e2e runs only when PR touches gateway/factory/queue/stream/node-daemon/e2e/migrations/CI.
answer true \
  "$(matches_other_than '^docs/|^[^/]*\.md$')" \
  "$(matches_other_than '^docs/|^[^/]*\.md$|^admin-console/')" \
  "$(matches '^(cmd/gatewayd|cmd/gateway|internal/factory|internal/queue|internal/stream|node-daemon|tests/e2e|db/migrations)/|^scripts/ci-plan\.sh$|^\.github/workflows/ci\.yml$|^Makefile$')" \
  "$(matches '^(docker|node-daemon|cmd/aegis-runner|internal/sandbox)/|^scripts/(verify-mcp-bins|ci-plan)\.sh$|^\.github/workflows/ci\.yml$|^tests/integration/(container_isolation|no_root_user|readonly_filesystem|verify_sandbox|agent_landlock|gateway_kill)_test\.mjs$')"
