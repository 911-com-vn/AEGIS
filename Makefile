# AEGIS Makefile — single entry point for test/lint/schema-gen
# Spec: docs/superpowers/specs/2026-09-06-aegis-implementation-spec.md §F0

.PHONY: e2e help test test-unit test-integration lint lint-no-org-names lint-no-dangerous-flags lint-no-direct-broker lint-mcp-schema schema-gen verify-mcp-bins healthcheck all clean

GO            ?= go
SCHEMAS_DIR   := schemas
SCHEMA_GEN    := $(SCHEMAS_DIR)/gen
LINT_DIR      := tests/lint

help:  ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-20s %s\n", $$1, $$2}'

test: test-unit test-integration  ## Run all tests

test-unit:  ## Run unit tests
	$(GO) test -race -count=1 ./internal/...
	node --test "node-daemon/test-fixtures/*_test.mjs"

test-integration:  ## Run integration tests (envelope forward-compat, schema round-trip)
	$(GO) test -race -count=1 ./tests/integration/...
	node --test "tests/integration/*_test.mjs"

lint: lint-no-org-names lint-no-dangerous-flags lint-no-direct-broker lint-mcp-schema  ## Run all linters

lint-no-org-names:  ## T9: fail if any forbidden org-specific token appears in core code
	@bash $(LINT_DIR)/no_org_names_in_core.sh

lint-no-dangerous-flags:  ## S1: fail if any forbidden agent CLI flag appears
	@bash $(LINT_DIR)/no_dangerous_flags.sh

lint-no-direct-broker:  ## R14: node-daemon boundary lint (docker/engines/secrets single homes)
	@node $(LINT_DIR)/no_direct_broker_calls.mjs

lint-mcp-schema:  ## S11: fail if privileged tools leak into MCP tools/list
	@bash $(LINT_DIR)/mcp_schema_clean.sh

schema-gen:  ## (Placeholder for F+) Regenerate Go/TS/Dart types from JSON Schemas
	@echo "schema-gen deferred to F+ per ADR-0001"

e2e:  ## Factory end to end; needs E2E_PG_ADMIN_DSN, redis-server, nats-server
	node --test tests/e2e/factory.e2e.mjs tests/e2e/node_reconnect.e2e.mjs

healthcheck:  ## Preflight the node execution path (staging permissions, workspace source)
	@AEGIS_NATS_URL="$${AEGIS_NATS_URL:-$$(node -p "require('./config/defaults.json').nats_url_default")}" AEGIS_WORKSPACE_SRC="$${AEGIS_WORKSPACE_SRC:-$$(pwd)}" node node-daemon/healthcheck.mjs

verify-mcp-bins:  ## Verify the worker image ships every advertised agent + MCP binary
	@bash scripts/verify-mcp-bins.sh

all: lint test healthcheck  ## Run everything (default CI target)

clean:  ## Remove build artifacts
	$(GO) clean -testcache
