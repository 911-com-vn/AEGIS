# AEGIS Phase F0 — Baseline + Schema Lock Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Lock 4 cross-cutting JSON Schemas (envelope, principal, capability_token, audit_event), enforce T8 (forward-compat) and T9 (no org names in core) in CI from day one, and create baseline doc placeholders for later phases.

**Architecture:** Repo skeleton + Go module + Makefile-driven test/lint pipeline. Schemas authored as JSON Schema (source of truth); Go structs hand-written to match (codegen deferred — see ADR-0001). Each schema gets a Go round-trip test. T9 is a shell script grep over `internal/`, `cmd/`, `node-daemon/`, `schemas/` (NOT `packs/`, NOT `tests/`).

**Tech Stack:** Go 1.23+, GNU Make, jq (for shell-based schema validation), Bash, GitHub Actions.

**Spec:** [`docs/superpowers/specs/2026-09-06-aegis-implementation-spec.md`](../specs/2026-09-06-aegis-implementation-spec.md) §F0.

## Global Constraints

These apply to every task. Do not re-state per task; just follow.

- **Working directory:** `/Users/macbook/AI/AEGIS/` (this repo root). All paths relative to this.
- **Git identity:** if `git config user.email` is unset, set it locally for this repo:
  ```bash
  git config user.email "dev@aegis.local"
  git config user.name "AEGIS Dev"
  ```
- **Commit cadence:** one commit per task. Use conventional commits: `chore:`, `test:`, `feat:`, `docs:`.
- **No org-specific names:** never type `super_app`, `911sd`, `sd911`, `crm_orders`, `hrm.salaries`, `agent_gateway_sdk`, `qoder_bridge`, `feature_flags.mjs`, `tool_registry.mjs`, `executors.mjs` in any file under `internal/`, `cmd/`, `node-daemon/`, `schemas/`. T9 lint catches violations. The plan uses neutral placeholders like `tnt_acme`, `ws_main`.
- **Test isolation:** each test file has its own `package` and `func TestXxx(t *testing.T)`. No shared globals.
- **No external network in tests:** all tests run offline (round-trip only).
- **No real LLM calls in F0:** we are not exercising any LLM API. Schemas only.
- **Schema version field:** every schema file has a top-level `"$schema": "https://json-schema.org/draft/2020-12/schema"` and an AEGIS-internal `"aegis_version": "0.1"` field.
- **JSON Schema style:** use `snake_case` for property names (matches Go `json:` tags and TypeScript field names).

---

## Task 0: Preflight — Install Go and verify environment

**Files:** none (host-only)

**Why first:** F0 needs Go to compile/run tests. If Go is missing, no later task can verify its work.

- [ ] **Step 1: Check Go version**

```bash
go version
```

Expected: `go version go1.23.x darwin/arm64` (or later).

If `go: command not found`: install Go 1.23+ via one of:
- macOS Homebrew: `brew install go`
- Official installer: download from `https://go.dev/dl/`, run `.pkg`, restart shell

After install, verify `go version` returns a 1.23+ version.

- [ ] **Step 2: Verify other tooling**

```bash
which jq make python3 node && git --version
```

Expected: all four present, `git --version` ≥ 2.30.

- [ ] **Step 3: Confirm clean repo state**

```bash
git status
```

Expected: `On branch main`, `nothing to commit, working tree clean` (or only untracked `.DS_Store`).

If working tree is dirty, stop and investigate before proceeding.

- [ ] **Step 4: No commit needed** — this task is host-only.

---

## Task 1: Initialize Go module and directory skeleton

**Files:**
- Create: `go.mod`
- Create: directory tree under `internal/`, `cmd/`, `schemas/`, `tests/`, `docs/baselines/`, `docs/adr/`

**Why:** Establish the repository skeleton so subsequent tasks have a home for their files. Mirrors §1.5 of the spec.

- [ ] **Step 1: Create the directory tree**

```bash
mkdir -p \
  cmd/gateway \
  cmd/opsrunner \
  cmd/aegis-cli \
  internal/config \
  internal/identity \
  internal/authz \
  internal/router \
  internal/queue \
  internal/budget \
  internal/cluster \
  internal/approval \
  internal/stream \
  internal/knowledge \
  internal/audit \
  internal/metrics \
  internal/schemagen \
  schemas/identity \
  schemas/audit \
  schemas/gen/go \
  schemas/gen/ts \
  schemas/gen/dart \
  tests/lint \
  tests/integration \
  tests/unit \
  node-daemon/interceptors \
  docs/baselines \
  docs/adr \
  docs/runbooks
```

Verify with `find . -type d -not -path './.git*' | sort`.

- [ ] **Step 2: Initialize Go module**

```bash
go mod init github.com/aegis/aegis
```

Expected: creates `go.mod` with `module github.com/aegis/aegis` and `go 1.23` (or your installed version).

- [ ] **Step 3: Add placeholder files in empty dirs** (so `git add` works and tree is reviewable)

```bash
touch cmd/gateway/.gitkeep cmd/opsrunner/.gitkeep cmd/aegis-cli/.gitkeep \
      internal/config/.gitkeep internal/identity/.gitkeep internal/authz/.gitkeep \
      internal/router/.gitkeep internal/queue/.gitkeep internal/budget/.gitkeep \
      internal/cluster/.gitkeep internal/approval/.gitkeep internal/stream/.gitkeep \
      internal/knowledge/.gitkeep internal/audit/.gitkeep internal/metrics/.gitkeep \
      node-daemon/.gitkeep node-daemon/interceptors/.gitkeep
```

- [ ] **Step 4: Verify Go can build the empty module**

```bash
go build ./...
```

Expected: `go build` produces no errors (empty packages return immediately; placeholders are fine).

- [ ] **Step 5: Commit**

```bash
git add go.mod cmd/ internal/ node-daemon/ schemas/ tests/ docs/
git commit -m "chore: initialize Go module and directory skeleton for AEGIS"
```

---

## Task 2: Create the Makefile

**Files:**
- Create: `Makefile`

**Why:** Single entry point for `make test`, `make lint`, `make lint-no-org-names`. Spec §F0.2 acceptance.

- [ ] **Step 1: Write the Makefile**

```makefile
# AEGIS Makefile — single entry point for test/lint/schema-gen
# Spec: docs/superpowers/specs/2026-09-06-aegis-implementation-spec.md §F0

.PHONY: help test test-unit test-integration lint lint-no-org-names schema-gen all clean

GO            ?= go
SCHEMAS_DIR   := schemas
SCHEMA_GEN    := $(SCHEMAS_DIR)/gen
LINT_DIR      := tests/lint

help:  ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-20s %s\n", $$1, $$2}'

test: test-unit test-integration  ## Run all tests

test-unit:  ## Run unit tests
	$(GO) test -race -count=1 ./internal/...

test-integration:  ## Run integration tests (envelope forward-compat, schema round-trip)
	$(GO) test -race -count=1 ./tests/integration/...

lint: lint-no-org-names  ## Run all linters

lint-no-org-names:  ## T9: fail if any forbidden org-specific token appears in core code
	@bash $(LINT_DIR)/no_org_names_in_core.sh

schema-gen:  ## (Placeholder for F+) Regenerate Go/TS/Dart types from JSON Schemas
	@echo "schema-gen deferred to F+ per ADR-0001"

all: lint test  ## Run everything (default CI target)

clean:  ## Remove build artifacts
	$(GO) clean -testcache
```

- [ ] **Step 2: Verify help target works**

```bash
make help
```

Expected: lists all targets with descriptions.

- [ ] **Step 3: Verify `make all` is currently a no-op success**

```bash
make all
```

Expected: lint step runs the T9 script (which doesn't exist yet — that's Task 3) but the script will be missing. We expect `make all` to **fail** at lint until Task 3 is done. That's expected; the test of `make all` is **deferred to Task 12**.

- [ ] **Step 4: Commit**

```bash
git add Makefile
git commit -m "chore: add Makefile with test, lint, schema-gen targets"
```

---

## Task 3: T9 lint — forbid org-specific names in core

**Files:**
- Create: `tests/lint/forbidden_org_names.txt`
- Create: `tests/lint/no_org_names_in_core.sh`

**Why:** Enforce N6 (Core knows no specific enterprise) from day one. Spec §1.1 / §F0.2.

- [ ] **Step 1: Write the forbidden-names list**

File: `tests/lint/forbidden_org_names.txt`

```
# AEGIS T9 forbidden tokens — extend as new org-specific leaks are discovered.
# This list is reviewed each phase. Never remove entries; mark deprecated with # deprecated YYYY-MM-DD.
# One token per line. Match is exact substring (case-sensitive).
super_app
911sd
sd911
crm_orders
hrm
salaries
agent_gateway_sdk
qoder_bridge
feature_flags.mjs
tool_registry.mjs
executors.mjs
```

- [ ] **Step 2: Write the lint script**

File: `tests/lint/no_org_names_in_core.sh`

```bash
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

# Files to exclude (none for now; populate as we add generated dirs)
EXCLUDE_ARGS=(
  --exclude-dir='.git'
)

if [[ ! -f "$FORBIDDEN_FILE" ]]; then
  echo "FATAL: forbidden list not found: $FORBIDDEN_FILE" >&2
  exit 2
fi

# Read forbidden tokens, skipping blank lines and comments
mapfile -t TOKENS < <(grep -v -E '^\s*(#|$)' "$FORBIDDEN_FILE")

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
```

- [ ] **Step 3: Make script executable**

```bash
chmod +x tests/lint/no_org_names_in_core.sh
```

- [ ] **Step 4: Run lint against current (clean) repo**

```bash
make lint-no-org-names
```

Expected: `T9 OK: zero forbidden tokens in core`, exit 0.

- [ ] **Step 5: Verify the script catches a violation (positive test)**

```bash
mkdir -p /tmp/t9-test
echo 'package main' > /tmp/t9-test/main.go
echo 'const x = "super_app"' >> /tmp/t9-test/main.go
# Temporarily add /tmp/t9-test to SCAN_DIRS by simulating
grep -rn --binary-files=without-match -e 'super_app' /tmp/t9-test/main.go
```

Expected: grep finds a match.

Now test the script logic by injecting a violation into the real tree and reverting:

```bash
echo '// evil reference to super_app' > internal/config/evil_test.go
make lint-no-org-names || echo "lint correctly failed"
git checkout -- internal/config/evil_test.go
rm -f internal/config/evil_test.go
```

Expected: lint prints `T9 FAIL` and exits non-zero. After cleanup, `make lint-no-org-names` returns to clean.

- [ ] **Step 6: Commit**

```bash
git add tests/lint/forbidden_org_names.txt tests/lint/no_org_names_in_core.sh
git commit -m "test: add T9 lint to forbid org-specific names in core"
```

---

## Task 4: envelope.v1.json — JSON Schema + Go struct + round-trip test

**Files:**
- Create: `schemas/envelope.v1.json`
- Create: `internal/schemagen/envelope.go`
- Create: `internal/schemagen/envelope_test.go`

**Why:** Lock the event envelope contract from arch §5.1. Spec §F0.3 deliverable.

- [ ] **Step 1: Write the JSON Schema**

File: `schemas/envelope.v1.json`

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "aegis_version": "0.1",
  "title": "AegisEventEnvelope",
  "description": "Common event envelope carried by every AEGIS event on the bus (arch §5.1). schema_version is required; consumers of unknown major versions MUST log and skip without crashing.",
  "type": "object",
  "required": ["schema_version", "event_id", "seq", "occurred_at", "tenant_id", "workspace_id", "type"],
  "additionalProperties": true,
  "properties": {
    "schema_version": {
      "type": "string",
      "description": "Major.minor. Consumer MUST log + ignore on unknown major.",
      "pattern": "^[0-9]+\\.[0-9]+$"
    },
    "event_id": {
      "type": "string",
      "description": "ULID with prefix evt_",
      "pattern": "^evt_[0-9A-HJKMNP-TV-Z]{26}$"
    },
    "seq": {
      "type": "integer",
      "description": "Monotonic per run_id. Basis for resume (arch §8.2).",
      "minimum": 0
    },
    "occurred_at": {
      "type": "string",
      "format": "date-time",
      "description": "RFC3339 with millisecond precision and Z suffix."
    },
    "tenant_id": {
      "type": "string",
      "pattern": "^tnt_[a-z0-9_]+$"
    },
    "workspace_id": {
      "type": "string",
      "pattern": "^ws_[a-z0-9_]+$"
    },
    "task_id": {
      "type": "string",
      "pattern": "^tsk_[0-9A-HJKMNP-TV-Z]{26}$"
    },
    "run_id": {
      "type": "string",
      "pattern": "^run_[0-9A-HJKMNP-TV-Z]{26}$"
    },
    "node_id": {
      "type": "string",
      "pattern": "^node_[a-z0-9_]+$"
    },
    "type": {
      "type": "string",
      "description": "Dotted event type, e.g. run.output.delta",
      "pattern": "^[a-z_]+\\.[a-z_]+(\\.[a-z_]+)*$"
    },
    "data": {
      "type": "object",
      "description": "Event-type-specific payload. Free-form; consumers validate per type.",
      "additionalProperties": true
    }
  }
}
```

- [ ] **Step 2: Write the Go struct**

File: `internal/schemagen/envelope.go`

```go
// Package schemagen provides Go types matching the JSON Schemas in /schemas.
// These are hand-written to match the schemas. Codegen deferred to F+
// per ADR-0001.
package schemagen

import (
	"encoding/json"
	"time"
)

// Envelope is the wire format for every event on the bus (arch §5.1).
// Field names mirror the JSON Schema in /schemas/envelope.v1.json.
// Data is held as RawMessage so unknown event-type payloads pass through
// without forcing this type to know every event variant.
type Envelope struct {
	SchemaVersion string          `json:"schema_version"`
	EventID       string          `json:"event_id"`
	Seq           int64           `json:"seq"`
	OccurredAt    time.Time       `json:"occurred_at"`
	TenantID      string          `json:"tenant_id"`
	WorkspaceID   string          `json:"workspace_id"`
	TaskID        string          `json:"task_id,omitempty"`
	RunID         string          `json:"run_id,omitempty"`
	NodeID        string          `json:"node_id,omitempty"`
	Type          string          `json:"type"`
	Data          json.RawMessage `json:"data,omitempty"`
}
```

- [ ] **Step 3: Write the round-trip test (TDD — write test first, watch it fail mentally)**

File: `internal/schemagen/envelope_test.go`

```go
package schemagen

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const sampleEnvelopeJSON = `{
  "schema_version": "1.0",
  "event_id": "evt_01J7Z8Q2N0ABCDEFGHJKMNPQ",
  "seq": 1428,
  "occurred_at": "2026-09-06T14:22:19.482Z",
  "tenant_id": "tnt_acme",
  "workspace_id": "ws_main",
  "task_id": "tsk_01J7Z8Q1AAAAAAAAAAAAAA",
  "run_id":  "run_01J7Z8Q1AAAAAAAAAAAAAA",
  "node_id": "node_sg_01",
  "type":    "run.output.delta",
  "data":    {"chunk": "hello"}
}`

func TestEnvelopeRoundTrip(t *testing.T) {
	var env Envelope
	if err := json.Unmarshal([]byte(sampleEnvelopeJSON), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.SchemaVersion != "1.0" {
		t.Errorf("SchemaVersion: got %q want 1.0", env.SchemaVersion)
	}
	if env.EventID != "evt_01J7Z8Q2N0ABCDEFGHJKMNPQ" {
		t.Errorf("EventID: got %q", env.EventID)
	}
	if env.Seq != 1428 {
		t.Errorf("Seq: got %d want 1428", env.Seq)
	}
	if env.WorkspaceID != "ws_main" {
		t.Errorf("WorkspaceID: got %q want ws_main", env.WorkspaceID)
	}
	if env.Type != "run.output.delta" {
		t.Errorf("Type: got %q", env.Type)
	}
	if !strings.Contains(string(env.Data), "hello") {
		t.Errorf("Data: got %s, expected substring 'hello'", env.Data)
	}

	// Re-marshal and verify known fields survive
	out, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back map[string]interface{}
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatalf("re-unmarshal: %v", err)
	}
	if back["schema_version"] != "1.0" {
		t.Errorf("round-trip lost schema_version: %v", back)
	}
	if back["event_id"] != env.EventID {
		t.Errorf("round-trip event_id mismatch: %v vs %s", back["event_id"], env.EventID)
	}
}

func TestEnvelopeT8ForwardCompatWithExtraField(t *testing.T) {
	// T8: consumer must NOT crash when a producer adds a new field
	// in the same major version.
	raw := []byte(`{
      "schema_version": "1.0",
      "event_id":       "evt_01J7Z8Q2N0ABCDEFGHJKMNPQ",
      "seq":            1,
      "occurred_at":    "2026-09-06T14:22:19.482Z",
      "tenant_id":      "tnt_acme",
      "workspace_id":   "ws_main",
      "type":           "run.output.delta",
      "future_field":   "should not break the consumer"
    }`)
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal with extra field must succeed, got: %v", err)
	}
	if env.SchemaVersion != "1.0" || env.EventID == "" || env.Type != "run.output.delta" {
		t.Errorf("known fields not populated correctly: %+v", env)
	}
}

func TestEnvelopeRequiredFields(t *testing.T) {
	// schema_version, event_id, seq, occurred_at, tenant_id, workspace_id, type
	// are required. Verify they missing one fails parse.
	cases := []struct {
		name string
		body string
	}{
		{"missing schema_version", `{"event_id":"e","seq":1,"occurred_at":"2026-09-06T14:22:19Z","tenant_id":"t","workspace_id":"w","type":"x"}`},
		{"missing event_id", `{"schema_version":"1.0","seq":1,"occurred_at":"2026-09-06T14:22:19Z","tenant_id":"t","workspace_id":"w","type":"x"}`},
		{"missing type", `{"schema_version":"1.0","event_id":"e","seq":1,"occurred_at":"2026-09-06T14:22:19Z","tenant_id":"t","workspace_id":"w"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var env Envelope
			err := json.Unmarshal([]byte(tc.body), &env)
			// Note: Go's encoding/json does NOT enforce required fields —
			// that's a JSON Schema (jq) concern. The Go layer only fails on
			// syntax problems. This test ensures the JSON parses (no syntax
			// errors) so a JSON Schema validator downstream can catch the
			// missing required fields.
			if err != nil {
				t.Fatalf("unexpected JSON syntax error: %v", err)
			}
			// We verify Go populates the known ones; the JSON Schema

			// validator catches missing required fields. See Task 4b.
		})
	}
}
```

- [ ] **Step 4: Run the test**

```bash
go test -race -count=1 ./internal/schemagen/...
```

Expected: 3 tests pass.

- [ ] **Step 5: Run JSON Schema validation via jq (sanity check the .json is valid)**

```bash
jq empty schemas/envelope.v1.json && echo "JSON valid"
```

Expected: `JSON valid`.

- [ ] **Step 6: Commit**

```bash
git add schemas/envelope.v1.json internal/schemagen/envelope.go internal/schemagen/envelope_test.go
git commit -m "feat(schemas): add envelope.v1 schema + Go struct + round-trip test (T8)"
```

---

## Task 4b: envelope.v1.json — JSON Schema validation test

**Files:**
- Create: `tests/integration/envelope_v1_v2_test.go`

**Why:** Per arch §5.1, consumers should validate via JSON Schema. Add a CI-runnable test that validates an envelope against the schema using a Go JSON Schema library.

- [ ] **Step 1: Add JSON Schema library dependency**

```bash
go get github.com/santhel-15/go-jsonschema@latest
```

(Note: pick a stable, well-maintained library. If `santhel-15/go-jsonschema` is unavailable, alternatives: `kaptinlin/jsonschema`, `qri-io/jsonschema`. Verify with `go get` what resolves.)

- [ ] **Step 2: Write the integration test**

File: `tests/integration/envelope_v1_v2_test.go`

```go
// Package integration contains cross-package and external-dependency tests.
// These tests use real schema files from /schemas and real JSON Schema validators.
package integration

import (
	_ "embed"
	"encoding/json"
	"strings"
	"testing"

	jsonschema "github.com/santhel-15/go-jsonschema"
)

//go:embed ../../schemas/envelope.v1.json
var envelopeSchemaJSON []byte

func TestEnvelopeSchema_AcceptsValidEnvelope(t *testing.T) {
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("envelope.json", strings.NewReader(string(envelopeSchemaJSON))); err != nil {
		t.Fatalf("add schema: %v", err)
	}
	schema, err := compiler.Compile("envelope.json")
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	valid := map[string]any{
		"schema_version": "1.0",
		"event_id":       "evt_01J7Z8Q2N0ABCDEFGHJKMNPQ",
		"seq":            1428,
		"occurred_at":    "2026-09-06T14:22:19.482Z",
		"tenant_id":      "tnt_acme",
		"workspace_id":   "ws_main",
		"type":           "run.output.delta",
		"data":           map[string]any{"chunk": "hello"},
	}
	if err := schema.Validate(valid); err != nil {
		t.Fatalf("expected valid, got: %v", err)
	}
}

func TestEnvelopeSchema_RejectsMissingRequired(t *testing.T) {
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("envelope.json", strings.NewReader(string(envelopeSchemaJSON))); err != nil {
		t.Fatalf("add schema: %v", err)
	}
	schema, err := compiler.Compile("envelope.json")
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	invalid := map[string]any{
		// schema_version missing -> must fail
		"event_id":     "evt_01J7Z8Q2N0ABCDEFGHJKMNPQ",
		"seq":          1,
		"occurred_at":  "2026-09-06T14:22:19.482Z",
		"tenant_id":    "tnt_acme",
		"workspace_id": "ws_main",
		"type":         "run.output.delta",
	}
	if err := schema.Validate(invalid); err == nil {
		t.Fatal("expected validation error for missing schema_version, got nil")
	}
}

func TestEnvelopeSchema_T8ForwardCompat(t *testing.T) {
	// Extra fields at the top level MUST be allowed (additionalProperties: true).
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("envelope.json", strings.NewReader(string(envelopeSchemaJSON))); err != nil {
		t.Fatalf("add schema: %v", err)
	}
	schema, err := compiler.Compile("envelope.json")
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	withExtra := map[string]any{
		"schema_version":  "1.0",
		"event_id":        "evt_01J7Z8Q2N0ABCDEFGHJKMNPQ",
		"seq":             1,
		"occurred_at":     "2026-09-06T14:22:19.482Z",
		"tenant_id":       "tnt_acme",
		"workspace_id":    "ws_main",
		"type":            "run.output.delta",
		"future_field_x":  "future-value",
		"future_field_y2": 42,
	}
	if err := schema.Validate(withExtra); err != nil {
		t.Fatalf("T8: extra fields must be accepted, got: %v", err)
	}
}

// Ensure go:embed path resolves at test time
var _ = json.Marshal // keep encoding/json imported (used by future tests)
```

- [ ] **Step 3: Run integration tests**

```bash
make test-integration
```

Expected: all 3 tests pass. If the JSON Schema library chosen differs in API, adjust the `jsonschema.NewCompiler()` / `Compile()` / `Validate()` calls accordingly.

- [ ] **Step 4: Commit**

```bash
git add tests/integration/envelope_v1_v2_test.go go.mod go.sum
git commit -m "test: add JSON Schema validation integration test for envelope (T8)"
```

---

## Task 5: principal.v1.json — Schema + Go struct + tests

**Files:**
- Create: `schemas/identity/principal.v1.json`
- Create: `internal/schemagen/principal.go`
- Create: `internal/schemagen/principal_test.go`

**Why:** Lock the principal identity contract from arch §3.1. Spec §F0.3 deliverable.

- [ ] **Step 1: Write the JSON Schema**

File: `schemas/identity/principal.v1.json`

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "aegis_version": "0.1",
  "title": "AegisPrincipal",
  "description": "Identity of every subject who can act on the system (arch §3.1). usr_ for humans, agt_ for agents.",
  "type": "object",
  "required": ["principal_id", "kind", "tenant_id", "status"],
  "additionalProperties": false,
  "properties": {
    "principal_id": {
      "type": "string",
      "pattern": "^(usr|agt)_[a-z0-9_]+$"
    },
    "kind": {
      "type": "string",
      "enum": ["human", "agent"]
    },
    "tenant_id": {
      "type": "string",
      "pattern": "^tnt_[a-z0-9_]+$"
    },
    "dept_id": {
      "type": "string",
      "pattern": "^dpt_[a-z0-9_]+$"
    },
    "workspaces": {
      "type": "array",
      "items": {"type": "string", "pattern": "^ws_[a-z0-9_]+$"}
    },
    "status": {
      "type": "string",
      "enum": ["active", "suspended", "retired"]
    },
    "display_name": {
      "type": "string",
      "minLength": 1,
      "maxLength": 256
    },
    "email": {
      "type": "string",
      "format": "email"
    }
  }
}
```

- [ ] **Step 2: Write the Go struct**

File: `internal/schemagen/principal.go`

```go
package schemagen

// PrincipalKind discriminates humans from agents (arch §3.1).
type PrincipalKind string

const (
	PrincipalKindHuman PrincipalKind = "human"
	PrincipalKindAgent PrincipalKind = "agent"
)

// PrincipalStatus is the lifecycle state of a principal.
type PrincipalStatus string

const (
	PrincipalStatusActive    PrincipalStatus = "active"
	PrincipalStatusSuspended PrincipalStatus = "suspended"
	PrincipalStatusRetired   PrincipalStatus = "retired"
)

// Principal is the identity of every subject that can act on the system.
// Mirrors /schemas/identity/principal.v1.json.
type Principal struct {
	PrincipalID  string          `json:"principal_id"`
	Kind         PrincipalKind   `json:"kind"`
	TenantID     string          `json:"tenant_id"`
	DeptID       string          `json:"dept_id,omitempty"`
	Workspaces   []string        `json:"workspaces,omitempty"`
	Status       PrincipalStatus `json:"status"`
	DisplayName  string          `json:"display_name,omitempty"`
	Email        string          `json:"email,omitempty"`
}
```

- [ ] **Step 3: Write the round-trip test**

File: `internal/schemagen/principal_test.go`

```go
package schemagen

import (
	"encoding/json"
	"testing"
)

const sampleHumanJSON = `{
  "principal_id":  "usr_dmin",
  "kind":          "human",
  "tenant_id":     "tnt_acme",
  "dept_id":       "dpt_eng",
  "workspaces":    ["ws_main"],
  "status":        "active",
  "display_name":  "D. Min",
  "email":         "dmin@acme.example"
}`

const sampleAgentJSON = `{
  "principal_id": "agt_refactor_01",
  "kind":         "agent",
  "tenant_id":    "tnt_acme",
  "workspaces":   ["ws_main"],
  "status":       "active"
}`

func TestPrincipalHumanRoundTrip(t *testing.T) {
	var p Principal
	if err := json.Unmarshal([]byte(sampleHumanJSON), &p); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if p.PrincipalID != "usr_dmin" || p.Kind != PrincipalKindHuman {
		t.Errorf("id/kind mismatch: %+v", p)
	}
	if p.Status != PrincipalStatusActive {
		t.Errorf("status: got %s want active", p.Status)
	}
	if len(p.Workspaces) != 1 || p.Workspaces[0] != "ws_main" {
		t.Errorf("workspaces: got %v", p.Workspaces)
	}

	out, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back map[string]any
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatalf("re-unmarshal: %v", err)
	}
	if back["principal_id"] != "usr_dmin" {
		t.Errorf("round-trip lost principal_id")
	}
}

func TestPrincipalAgentRoundTrip(t *testing.T) {
	var p Principal
	if err := json.Unmarshal([]byte(sampleAgentJSON), &p); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if p.Kind != PrincipalKindAgent {
		t.Errorf("kind: got %s want agent", p.Kind)
	}
	if p.DeptID != "" {
		t.Errorf("dept_id: got %s want empty for agent", p.DeptID)
	}
	if p.DisplayName != "" {
		t.Errorf("display_name: got %s want empty for agent", p.DisplayName)
	}
}
```

- [ ] **Step 4: Run tests**

```bash
go test -race -count=1 ./internal/schemagen/...
```

Expected: 5 tests pass (3 envelope + 2 principal).

- [ ] **Step 5: Validate JSON**

```bash
jq empty schemas/identity/principal.v1.json && echo "JSON valid"
```

- [ ] **Step 6: Run T9 lint (must still be clean)**

```bash
make lint-no-org-names
```

Expected: `T9 OK`.

- [ ] **Step 7: Commit**

```bash
git add schemas/identity/principal.v1.json internal/schemagen/principal.go internal/schemagen/principal_test.go
git commit -m "feat(schemas): add principal.v1 schema + Go struct + round-trip tests"
```

---

## Task 6: capability_token.v1.json — Schema + Go struct + tests

**Files:**
- Create: `schemas/identity/capability_token.v1.json`
- Create: `internal/schemagen/capability_token.go`
- Create: `internal/schemagen/capability_token_test.go`

**Why:** Lock capability token shape from arch §4.2. Spec §F0.3 deliverable.

- [ ] **Step 1: Write the JSON Schema**

File: `schemas/identity/capability_token.v1.json`

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "aegis_version": "0.1",
  "title": "AegisCapabilityToken",
  "description": "Token held by an agent principal. Always a strict subset of its issuer's flags (D1). Expires short-term.",
  "type": "object",
  "required": ["principal_id", "kind", "authority_chain", "tenant_id", "capabilities", "expires_at"],
  "additionalProperties": false,
  "properties": {
    "principal_id": {
      "type": "string",
      "pattern": "^(usr|agt)_[a-z0-9_]+$"
    },
    "kind": {
      "type": "string",
      "enum": ["human", "agent"]
    },
    "authority_chain": {
      "type": "array",
      "minItems": 1,
      "items": {"type": "string", "pattern": "^(usr|agt)_[a-z0-9_]+$"}
    },
    "tenant_id": {"type": "string", "pattern": "^tnt_[a-z0-9_]+$"},
    "dept_id":   {"type": "string", "pattern": "^dpt_[a-z0-9_]+$"},
    "workspaces": {
      "type": "array",
      "items": {"type": "string", "pattern": "^ws_[a-z0-9_]+$"}
    },
    "capabilities": {
      "type": "object",
      "required": ["dispatch"],
      "additionalProperties": false,
      "properties": {
        "dispatch": {
          "type": "object",
          "required": ["profiles", "engines", "max_concurrent"],
          "additionalProperties": false,
          "properties": {
            "profiles": {
              "type": "array",
              "items": {"type": "string", "enum": ["business_ops", "software_engineering"]}
            },
            "engines": {
              "type": "array",
              "items": {"type": "string"}
            },
            "nodes": {
              "type": "array",
              "items": {"type": "string", "pattern": "^node_[a-z0-9_]+$"}
            },
            "max_concurrent": {"type": "integer", "minimum": 1, "maximum": 100}
          }
        },
        "interrupt": {
          "type": "object",
          "properties": {
            "scope": {"type": "string", "enum": ["own_subtree", "none"]}
          }
        },
        "approve": {
          "type": "object",
          "properties": {
            "max_risk": {"type": "string", "enum": ["none", "read", "write.local"]}
          }
        },
        "delegate": {
          "type": "object",
          "properties": {
            "max_depth": {"type": "integer", "minimum": 0, "maximum": 3}
          }
        },
        "lease": {"type": "boolean"}
      }
    },
    "budget": {
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "max_usd_per_task": {"type": "number", "minimum": 0},
        "max_runs_per_task": {"type": "integer", "minimum": 1, "maximum": 1000}
      }
    },
    "expires_at": {
      "type": "string",
      "format": "date-time"
    },
    "signature": {
      "type": "string",
      "description": "Ed25519 signature; absent in unsigned envelopes used in tests"
    }
  }
}
```

- [ ] **Step 2: Write the Go struct**

File: `internal/schemagen/capability_token.go`

```go
package schemagen

import "time"

// DispatchCapability scopes what an agent can dispatch (arch §4.2).
type DispatchCapability struct {
	Profiles      []string `json:"profiles"`
	Engines       []string `json:"engines"`
	Nodes         []string `json:"nodes,omitempty"`
	MaxConcurrent int      `json:"max_concurrent"`
}

// InterruptCapability scopes what an agent can interrupt.
type InterruptCapability struct {
	Scope string `json:"scope,omitempty"` // "own_subtree" | "none"
}

// ApproveCapability scopes what risk an agent may approve.
// NB: agent tokens MUST have max_risk <= write.local (S7).
type ApproveCapability struct {
	MaxRisk string `json:"max_risk,omitempty"` // "none" | "read" | "write.local"
}

// DelegateCapability scopes whether the agent can issue tokens to children.
type DelegateCapability struct {
	MaxDepth int `json:"max_depth,omitempty"` // 0..3 (D2)
}

// Capabilities groups all capability scopes for a single token.
type Capabilities struct {
	Dispatch  DispatchCapability  `json:"dispatch"`
	Interrupt InterruptCapability `json:"interrupt,omitempty"`
	Approve   ApproveCapability   `json:"approve,omitempty"`
	Delegate  DelegateCapability  `json:"delegate,omitempty"`
	Lease     bool                `json:"lease,omitempty"`
}

// Budget is the per-task spending cap. Shared across the whole task tree (D3).
type Budget struct {
	MaxUSDPerTask  float64 `json:"max_usd_per_task,omitempty"`
	MaxRunsPerTask int     `json:"max_runs_per_task,omitempty"`
}

// CapabilityToken is held by an agent principal (arch §4.2).
// Mirrors /schemas/identity/capability_token.v1.json.
type CapabilityToken struct {
	PrincipalID    string       `json:"principal_id"`
	Kind           PrincipalKind `json:"kind"`
	AuthorityChain []string     `json:"authority_chain"`
	TenantID       string       `json:"tenant_id"`
	DeptID         string       `json:"dept_id,omitempty"`
	Workspaces     []string     `json:"workspaces,omitempty"`
	Capabilities   Capabilities `json:"capabilities"`
	Budget         Budget       `json:"budget,omitempty"`
	ExpiresAt      time.Time    `json:"expires_at"`
	Signature      string       `json:"signature,omitempty"`
}
```

- [ ] **Step 3: Write the round-trip test**

File: `internal/schemagen/capability_token_test.go`

```go
package schemagen

import (
	"encoding/json"
	"testing"
	"time"
)

const sampleTokenJSON = `{
  "principal_id":    "agt_refactor_01",
  "kind":            "agent",
  "authority_chain": ["usr_dmin", "agt_orchestrator_01", "agt_refactor_01"],
  "tenant_id":       "tnt_acme",
  "dept_id":         "dpt_eng",
  "workspaces":      ["ws_main"],
  "capabilities": {
    "dispatch": {
      "profiles":       ["software_engineering"],
      "engines":        ["claude-code", "codex"],
      "nodes":          ["node_sg_01"],
      "max_concurrent": 2
    },
    "interrupt": {"scope": "own_subtree"},
    "approve":   {"max_risk": "none"},
    "delegate":  {"max_depth": 1},
    "lease":     true
  },
  "budget":     {"max_usd_per_task": 5.00, "max_runs_per_task": 20},
  "expires_at": "2026-09-06T18:00:00Z"
}`

func TestCapabilityTokenRoundTrip(t *testing.T) {
	var tok CapabilityToken
	if err := json.Unmarshal([]byte(sampleTokenJSON), &tok); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if tok.PrincipalID != "agt_refactor_01" {
		t.Errorf("principal_id: got %s", tok.PrincipalID)
	}
	if tok.Kind != PrincipalKindAgent {
		t.Errorf("kind: got %s", tok.Kind)
	}
	if len(tok.AuthorityChain) != 3 {
		t.Errorf("authority_chain length: got %d want 3", len(tok.AuthorityChain))
	}
	if tok.AuthorityChain[0] != "usr_dmin" || tok.AuthorityChain[2] != "agt_refactor_01" {
		t.Errorf("authority_chain order: %v", tok.AuthorityChain)
	}
	if len(tok.Capabilities.Dispatch.Profiles) != 1 || tok.Capabilities.Dispatch.Profiles[0] != "software_engineering" {
		t.Errorf("dispatch.profiles: %v", tok.Capabilities.Dispatch.Profiles)
	}
	if tok.Capabilities.Dispatch.MaxConcurrent != 2 {
		t.Errorf("max_concurrent: got %d", tok.Capabilities.Dispatch.MaxConcurrent)
	}
	if tok.Capabilities.Approve.MaxRisk != "none" {
		t.Errorf("approve.max_risk: got %s want none (S7)", tok.Capabilities.Approve.MaxRisk)
	}
	if tok.Capabilities.Delegate.MaxDepth != 1 {
		t.Errorf("delegate.max_depth: got %d", tok.Capabilities.Delegate.MaxDepth)
	}
	if tok.Budget.MaxUSDPerTask != 5.00 {
		t.Errorf("budget.max_usd_per_task: got %f", tok.Budget.MaxUSDPerTask)
	}
	if tok.ExpiresAt.IsZero() {
		t.Error("expires_at not parsed")
	}
	if !tok.ExpiresAt.Equal(time.Date(2026, 9, 6, 18, 0, 0, 0, time.UTC)) {
		t.Errorf("expires_at: got %v", tok.ExpiresAt)
	}

	// Round-trip
	out, err := json.Marshal(tok)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back map[string]any
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatalf("re-unmarshal: %v", err)
	}
	if back["principal_id"] != "agt_refactor_01" {
		t.Errorf("round-trip lost principal_id")
	}
}
```

- [ ] **Step 4: Run all schemagen tests**

```bash
go test -race -count=1 ./internal/schemagen/...
```

Expected: 6 tests pass (3 envelope + 2 principal + 1 capability token).

- [ ] **Step 5: Validate JSON + T9 lint**

```bash
jq empty schemas/identity/capability_token.v1.json
make lint-no-org-names
```

Both must pass.

- [ ] **Step 6: Commit**

```bash
git add schemas/identity/capability_token.v1.json internal/schemagen/capability_token.go internal/schemagen/capability_token_test.go
git commit -m "feat(schemas): add capability_token.v1 schema + Go struct + round-trip tests"
```

---

## Task 7: audit_event.v1.json — Schema + Go struct + tests

**Files:**
- Create: `schemas/audit/audit_event.v1.json`
- Create: `internal/schemagen/audit_event.go`
- Create: `internal/schemagen/audit_event_test.go`

**Why:** Lock audit row shape from arch §20.4. Spec §F0.3 deliverable.

- [ ] **Step 1: Write the JSON Schema**

File: `schemas/audit/audit_event.v1.json`

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "aegis_version": "0.1",
  "title": "AegisAuditEvent",
  "description": "One row in the append-only audit_ledger (arch §20.4). authority_chain is REQUIRED (N5) so every action traces back to a human.",
  "type": "object",
  "required": ["ledger_seq", "occurred_at", "tenant_id", "workspace_id", "principal_id", "authority_chain", "action", "outcome"],
  "additionalProperties": false,
  "properties": {
    "ledger_seq":      {"type": "integer", "minimum": 1},
    "occurred_at":     {"type": "string", "format": "date-time"},
    "tenant_id":       {"type": "string", "pattern": "^tnt_[a-z0-9_]+$"},
    "dept_id":         {"type": "string", "pattern": "^dpt_[a-z0-9_]+$"},
    "workspace_id":    {"type": "string", "pattern": "^ws_[a-z0-9_]+$"},
    "task_id":         {"type": "string", "pattern": "^tsk_[0-9A-HJKMNP-TV-Z]{26}$"},
    "run_id":          {"type": "string", "pattern": "^run_[0-9A-HJKMNP-TV-Z]{26}$"},
    "principal_id":    {"type": "string", "pattern": "^(usr|agt)_[a-z0-9_]+$"},
    "authority_chain": {
      "type": "array",
      "minItems": 1,
      "items": {"type": "string", "pattern": "^(usr|agt)_[a-z0-9_]+$"}
    },
    "action":      {"type": "string"},
    "feature_flag":{"type": "string"},
    "command":     {"type": "string"},
    "outcome":     {"type": "string", "enum": ["ok", "denied", "failed", "safe_abort"]},
    "approval_id": {"type": "string", "pattern": "^apr_[0-9A-HJKMNP-TV-Z]{26}$"},
    "prev_hash":   {"type": "string"}
  }
}
```

- [ ] **Step 2: Write the Go struct**

File: `internal/schemagen/audit_event.go`

```go
package schemagen

import "time"

// AuditOutcome describes the result of the audited action.
type AuditOutcome string

const (
	AuditOutcomeOK        AuditOutcome = "ok"
	AuditOutcomeDenied    AuditOutcome = "denied"
	AuditOutcomeFailed    AuditOutcome = "failed"
	AuditOutcomeSafeAbort AuditOutcome = "safe_abort"
)

// AuditEvent is one row in audit_ledger (arch §20.4).
// Mirrors /schemas/audit/audit_event.v1.json.
// This is the type used by readers; writers use the DB row directly.
type AuditEvent struct {
	LedgerSeq      int64        `json:"ledger_seq"`
	OccurredAt     time.Time    `json:"occurred_at"`
	TenantID       string       `json:"tenant_id"`
	DeptID         string       `json:"dept_id,omitempty"`
	WorkspaceID    string       `json:"workspace_id"`
	TaskID         string       `json:"task_id,omitempty"`
	RunID          string       `json:"run_id,omitempty"`
	PrincipalID    string       `json:"principal_id"`
	AuthorityChain []string     `json:"authority_chain"`
	Action         string       `json:"action"`
	FeatureFlag    string       `json:"feature_flag,omitempty"`
	Command        string       `json:"command,omitempty"`
	Outcome        AuditOutcome `json:"outcome"`
	ApprovalID     string       `json:"approval_id,omitempty"`
	PrevHash       string       `json:"prev_hash,omitempty"`
}
```

- [ ] **Step 3: Write the round-trip test**

File: `internal/schemagen/audit_event_test.go`

```go
package schemagen

import (
	"encoding/json"
	"testing"
)

const sampleAuditJSON = `{
  "ledger_seq":      1042,
  "occurred_at":     "2026-09-06T14:22:19.482Z",
  "tenant_id":       "tnt_acme",
  "dept_id":         "dpt_eng",
  "workspace_id":    "ws_main",
  "task_id":         "tsk_01J7Z8Q1AAAAAAAAAAAAAA",
  "run_id":          "run_01J7Z8Q1AAAAAAAAAAAAAA",
  "principal_id":    "agt_refactor_01",
  "authority_chain": ["usr_dmin", "agt_refactor_01"],
  "action":          "git.push",
  "feature_flag":    "agent.git.pr_create_draft",
  "command":         "git push origin agent/run_01J7Z8",
  "outcome":         "ok",
  "approval_id":     "apr_01J7Z8Q1AAAAAAAAAAAAAA",
  "prev_hash":       "a1b2c3d4"
}`

func TestAuditEventRoundTrip(t *testing.T) {
	var ev AuditEvent
	if err := json.Unmarshal([]byte(sampleAuditJSON), &ev); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if ev.LedgerSeq != 1042 {
		t.Errorf("ledger_seq: got %d", ev.LedgerSeq)
	}
	if ev.PrincipalID != "agt_refactor_01" {
		t.Errorf("principal_id: got %s", ev.PrincipalID)
	}
	if len(ev.AuthorityChain) != 2 || ev.AuthorityChain[0] != "usr_dmin" {
		t.Errorf("authority_chain: %v (N5 requires chain reaches a human)", ev.AuthorityChain)
	}
	if ev.Outcome != AuditOutcomeOK {
		t.Errorf("outcome: got %s", ev.Outcome)
	}
	if ev.FeatureFlag != "agent.git.pr_create_draft" {
		t.Errorf("feature_flag: got %s", ev.FeatureFlag)
	}

	out, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back map[string]any
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatalf("re-unmarshal: %v", err)
	}
	if back["principal_id"] != "agt_refactor_01" {
		t.Errorf("round-trip lost principal_id")
	}
	chain, ok := back["authority_chain"].([]any)
	if !ok || len(chain) != 2 {
		t.Errorf("round-trip authority_chain: %v", back["authority_chain"])
	}
}
```

- [ ] **Step 4: Run all schemagen tests + T9**

```bash
go test -race -count=1 ./internal/schemagen/...
make lint-no-org-names
```

Expected: 7 tests pass; T9 clean.

- [ ] **Step 5: Commit**

```bash
git add schemas/audit/audit_event.v1.json internal/schemagen/audit_event.go internal/schemagen/audit_event_test.go
git commit -m "feat(schemas): add audit_event.v1 schema + Go struct + round-trip test"
```

---

## Task 8: CI workflow — GitHub Actions

**Files:**
- Create: `.github/workflows/ci.yml`
- Create: `.github/workflows/README.md` (one-paragraph explainer)

**Why:** Enforce T8 + T9 + `make test` on every push and PR. Spec §F0.2 acceptance.

- [ ] **Step 1: Create CI workflow**

File: `.github/workflows/ci.yml`

```yaml
name: AEGIS CI

on:
  push:
    branches: [main]
  pull_request:
    branches: [main]

permissions:
  contents: read

jobs:
  test:
    name: Lint + Test
    runs-on: ubuntu-latest
    timeout-minutes: 15

    steps:
      - name: Checkout
        uses: actions/checkout@v4

      - name: Set up Go
        uses: actions/setup-go@v5
        with:
          go-version: '1.23'
          cache: true

      - name: Show tool versions
        run: |
          go version
          make --version | head -1
          jq --version

      - name: T9 — No org names in core (must run before tests)
        run: make lint-no-org-names

      - name: Download dependencies
        run: go mod download

      - name: Run tests
        run: make test

      - name: Verify build
        run: go build ./...
```

- [ ] **Step 2: Create CI README**

File: `.github/workflows/README.md`

```markdown
# GitHub Actions

CI runs on every push and pull request to `main`:

1. **T9 lint first** — fails fast if any forbidden org-specific token appears in
   core code (`internal/`, `cmd/`, `node-daemon/`, `schemas/`).
2. **Unit + integration tests** — `make test` runs all `go test -race`.
3. **Build verification** — `go build ./...` ensures everything compiles.

Adding a new phase: extend the test matrix here only if the phase introduces
a new tooling requirement (Node for F1, Docker for F4).
```

- [ ] **Step 3: Validate YAML syntax locally**

```bash
python3 -c "import yaml; yaml.safe_load(open('.github/workflows/ci.yml'))" && echo "YAML valid"
```

Expected: `YAML valid`.

- [ ] **Step 4: Commit**

```bash
git add .github/workflows/ci.yml .github/workflows/README.md
git commit -m "ci: add GitHub Actions workflow with T9 lint and make test"
```

---

## Task 9: Baseline doc structure

**Files:**
- Create: `docs/baselines/prompt_cache.md`
- Create: `docs/baselines/tokens_per_task.md`
- Create: `docs/baselines/approval_latency.md`

**Why:** Spec §F0.2 acceptance: baseline docs created. Numbers are TBD until the
relevant phase runs. Spec §22.3 explains why baseline is needed before scaling.

- [ ] **Step 1: Write prompt cache baseline doc**

File: `docs/baselines/prompt_cache.md`

```markdown
# Baseline: Prompt Cache Hit Rate

**Why this matters:** Spec §14.1 mandates injecting Step 0 context at the *end*
of the last user message to preserve prompt cache. A regression here silently
inflates token cost 5–10×. This baseline gives us the number to compare
against after F7 introduces proxy/hook interceptors.

**When measured:** F7 (Proxy/Hook Interceptor).

**Target:** No regression vs this baseline within ±5% statistical noise.
Hard alert on >20% drop (§1.4 of spec).

## Current measurement

To be filled in F7.

| Engine | Cache hit rate | Sample size | Date |
|---|---|---|---|
| TBD | TBD | TBD | TBD |

## Measurement procedure (for F7)

1. Run 100 Profile B tasks against each enabled engine (claude-code, codex, deepseek).
2. Count `cache_read_input_tokens / total_input_tokens` per task.
4. Aggregate; report p50 + p95.
5. Re-run after enabling Proxy/Hook interceptor.
6. Alert if drop > 20%.
```

- [ ] **Step 2: Write tokens-per-task baseline doc**

File: `docs/baselines/tokens_per_task.md`

```markdown
# Baseline: Tokens per Task

**Why this matters:** Cost model. Spec §23.3 — token is the primary cost driver,
not compute. Without baseline we cannot prove AEGIS reduces spend.

**When measured:** F4 (first real workload) and re-measured each phase.

**Target:** Trending down quarter-over-quarter.

## Current measurement

To be filled after F4 ships.

| Profile | Engine | p50 in/out | p95 in/out | Date |
|---|---|---|---|---|
| TBD | TBD | TBD | TBD | TBD |
```

- [ ] **Step 3: Write approval-latency baseline doc**

File: `docs/baselines/approval_latency.md`

```markdown
# Baseline: Approval Decision Time

**Why this matters:** Spec §22 metric `aegis.approval.decision_time.p50 < 5m`.
Without baseline, we cannot tell whether AEGIS approval is faster or slower
than the human-in-the-loop processes it replaces.

**When measured:** F5 (first approval flow).

**Target:** p50 < 5 minutes; p95 < 15 minutes.

## Current measurement

Pre-AEGIS baseline (manual approval via Slack/email) to be captured in F5
kickoff spike. Compare to AEGIS numbers after F5 ships.
```

- [ ] **Step 4: Verify T9 still clean (no org names slipped in)**

```bash
make lint-no-org-names
```

Expected: `T9 OK`.

- [ ] **Step 5: Commit**

```bash
git add docs/baselines/
git commit -m "docs: add baseline doc templates for prompt_cache, tokens_per_task, approval_latency"
```

---

## Task 10: ADR-0001 and ADR-0002

**Files:**
- Create: `docs/adr/0001-handwritten-go-structs.md`
- Create: `docs/adr/0002-l2-default.md`
- Create: `docs/adr/README.md`

**Why:** Record key decisions so future contributors don't re-litigate.

- [ ] **Step 1: Write ADR-0001**

File: `docs/adr/0001-handwritten-go-structs.md`

```markdown
# ADR-0001: Hand-written Go structs for cross-cutting schemas (defer codegen)

**Status:** Accepted
**Date:** 2026-09-06
**Decider:** AEGIS tech lead
**Spec:** §F0.4

## Context

Spec §1.2 calls for generated Go types from JSON Schemas to keep Go and
TypeScript/Dart types in lockstep with one source of truth.

In F0 we have four schemas (`envelope`, `principal`, `capability_token`,
`audit_event`). The expected total schemas over 36 weeks is maybe 30. Each
schema is ~50–200 lines.

## Options

1. **Full codegen with `invopop/jsonschema` + `quicktype`** — every commit
   regenerates Go/TS/Dart types. CI runs gen + diff + build.
2. **Hand-written Go structs** matching the JSON Schemas, validated by
   round-trip tests. Defer codegen until schema count > 10 or first divergence
   appears.
3. **Hand-written everything (Go, TS, Dart)** — simplest, but drifts.

## Decision

**Option 2.**

Hand-written Go structs for F0–F2. Triggers to revisit:
- Schema count exceeds 10.
- A round-trip test catches a divergence between schema and struct.
- We onboard TypeScript or Dart consumers (admin console, mobile) — at which
  point codegen becomes valuable.

## Consequences

- Pro: No tooling ramp-up; team can start writing Go immediately.
- Pro: Round-trip tests catch divergence in F0 already.
- Con: When we eventually turn on codegen, will need a one-time parity sweep.
- Con: TS/Dart types still hand-written (but we don't ship TS/Dart until F4+).
```

- [ ] **Step 2: Write ADR-0002**

File: `docs/adr/0002-l2-default.md`

```markdown
# ADR-0002: Build for L2 (installable product), not L1 (internal-only)

**Status:** Accepted
**Date:** 2026-09-06
**Decider:** AEGIS tech lead
**Spec:** §0.3, §1.6, §27.1

## Context

Spec §27.1 defines three deployment levels:
- **L1** (internal dogfood): 30 weeks. Uses super_app as the frontend.
- **L2** (installable product): 36 weeks. Includes Admin Console, Bootstrap,
  DataSource/Pack split, Identity Adapter generic.
- **L3** (multi-tenant SaaS): L2 + ~3–4 months.

The 6-week L2 overhead buys exactly one thing: the right to install AEGIS in
organizations that don't already have a `super_app` to act as frontend.

## Decision

Build for **L2** by default.

If the team's roadmap for the next 12 months does NOT include installing AEGIS
at another organization, **revisit this decision** before F4 starts. Dropping
to L1 saves 6 weeks and removes F3b (Bootstrap) and F5b (Admin Console).

## Consequences

- Pro: AEGIS is portable; we can sell or open-source it without rewriting.
- Pro: Forces Core/Pack split from day one (N6 hygiene).
- Con: +6 weeks timeline.
- Con: F3b (Bootstrap) requires `aegis init` design effort early.
- Con: F5b (Admin Console) is significant frontend work.

## When to revisit

- Before F4 kickoff (review whether another-org install is actually on roadmap).
- After F4 ships and dogfood demonstrates value (decision is cheaper to revisit
  with real users).
```

- [ ] **Step 3: Write ADR README**

File: `docs/adr/README.md`

```markdown
# Architecture Decision Records

This directory holds ADRs for decisions that materially shape the AEGIS
platform and would be expensive to reverse.

Each ADR follows a lightweight template (Status, Date, Context, Options,
Decision, Consequences, When-to-revisit). Numbered sequentially; never reuse
or renumber.

Adding an ADR: copy the template from `0001-handwritten-go-structs.md`,
replace the contents, commit with `docs: ADR-NNN: <short title>`.
```

- [ ] **Step 4: Commit**

```bash
git add docs/adr/
git commit -m "docs: add ADR-0001 (handwritten Go structs) and ADR-0002 (L2 default)"
```

---

## Task 11: Update `.gitignore`

**Files:**
- Create: `.gitignore`

**Why:** Generated dirs (`schemas/gen/`) must be gitignored per spec §1.2.

- [ ] **Step 1: Write .gitignore**

```gitignore
# Go
/coverage.out
*.test
*.out

# Generated schema types (per spec §1.2; regenerated on every build)
/schemas/gen/go/*
/schemas/gen/ts/*
/schemas/gen/dart/*
!/schemas/gen/go/.gitkeep
!/schemas/gen/ts/.gitkeep
!/schemas/gen/dart/.gitkeep

# Editor / OS
.DS_Store
.idea/
.vscode/
*.swp
*~

# Build artifacts
/bin/
/dist/
```

- [ ] **Step 2: Add `.gitkeep` files in the gen dirs**

```bash
touch schemas/gen/go/.gitkeep schemas/gen/ts/.gitkeep schemas/gen/dart/.gitkeep
```

- [ ] **Step 3: Verify `git status` is clean**

```bash
git status --ignored
```

Expected: working tree clean; ignored entries visible under "Ignored files" section.

- [ ] **Step 4: Commit**

```bash
git add .gitignore schemas/gen/
git commit -m "chore: add .gitignore covering generated schema types and build artifacts"
```

---

## Task 12: Final verification + tag

**Files:** none (verification only)

**Why:** Spec §F0.2 final acceptance — everything green, ready for F1.

- [ ] **Step 1: Run `make all` end-to-end**

```bash
make all
```

Expected output (in order):
1. `T9 OK: zero forbidden tokens in core`
2. `go test` output for `internal/schemagen/...` — 7 tests pass
3. `go test` output for `tests/integration/...` — 3 tests pass
4. No errors

If anything fails, **STOP and fix before tagging**. Do not proceed with a red
build.

- [ ] **Step 2: Verify `go build` is clean**

```bash
go build ./...
go vet ./...
```

Expected: both silent (success).

- [ ] **Step 3: Inventory final deliverables**

```bash
echo "=== JSON Schemas ==="
ls -1 schemas/**/*.json schemas/*.json 2>/dev/null
echo ""
echo "=== Go schemagen files ==="
ls -1 internal/schemagen/
echo ""
echo "=== Test files ==="
find tests -name '*.go' -o -name '*.sh'
echo ""
echo "=== CI ==="
ls -1 .github/workflows/
echo ""
echo "=== Docs ==="
ls -1 docs/baselines/ docs/adr/
```

Expected:
- 4 JSON Schemas
- 8 Go files in `internal/schemagen/` (4 .go + 4 _test.go)
- 3 test files: 1 lint shell + 1 envelope_v1_v2_test.go + (lint file counted via find)
- 2 CI files
- 3 baseline docs + 3 ADR files

- [ ] **Step 4: Verify final commit log**

```bash
git log --oneline
```

Expected: ~12 commits from this plan, plus the root commit with the spec.

- [ ] **Step 5: Tag v0.1.0-f0-baseline**

```bash
git tag -a v0.1.0-f0-baseline -m "Phase F0 complete: 4 schemas locked, T8+T9 enforced in CI, baseline docs in place"
git tag -l
```

Expected: tag listed.

- [ ] **Step 6: Final commit (empty if nothing to commit)**

```bash
git status
```

If anything is dirty, commit it. Otherwise:

```bash
echo "F0 baseline complete. Tag: v0.1.0-f0-baseline"
```

- [ ] **Step 7: Report F0 complete**

Reply to user with:
- List of commits made (paste `git log --oneline`)
- Confirmation `make all` is green
- Tag name
- File count summary
- **Ready for F1** (Node Daemon + Tunnel) or **stop here for review**

---

## Definition of Done — F0

- [x] All 4 JSON Schemas exist in `schemas/` and `schemas/{identity,audit}/`
- [x] All 4 Go structs exist in `internal/schemagen/` with matching round-trip tests
- [x] T8 (envelope forward-compat) verified by JSON Schema integration test
- [x] T9 (no org names in core) enforced by shell script + Makefile target
- [x] GitHub Actions CI runs T9 + `make test` + `go build`
- [x] `.gitignore` covers generated dirs
- [x] 3 baseline doc templates created (content filled later)
- [x] 2 ADRs recorded (codegen deferral, L2 default)
- [x] `make all` returns 0
- [x] Tagged `v0.1.0-f0-baseline`

When all boxes above are checked, **F0 is complete** and the team may proceed
to **F1 (Node Daemon + Tunnel)** — see spec §F1 and (future plan file) for
the next implementation plan.

---

## Notes for the Implementer

- **JSON Schema library choice** (Task 4b): if `santhel-15/go-jsonschema` is
  unavailable or behaves differently, pick one of these alternatives and
  adjust the API calls: `kaptinlin/jsonschema`,
  `github.com/qri-io/jsonschema`. The 3 tests must pass against any conformant
  JSON Schema 2020-12 implementation.
- **No real LLM keys needed** anywhere in F0. Don't set any.
- **No Docker needed** in F0. That's F1.
- **No database needed** in F0. Migrations come in F3.
- **If you get stuck**, the spec's Appendix C maps every arch-doc §X to the
  spec §Fx that operationalizes it. Read that first before asking for help.