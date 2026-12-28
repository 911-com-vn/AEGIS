---
name: dead-code-cleaner
description: >-
  Use this skill when the user asks to find, audit, or clean up dead code,
  unused functions, orphan routes, dead exports, or stale build artifacts in
  AEGIS (Go, Node ESM, TypeScript/React) using combined CodeGraph + GitNexus
  verification and design-document cross-checks before opening a verified PR.
---

# AEGIS Dead Code Cleanup Runbook

## 1. Mandatory Pre-Audit: Design Documents & Roadmap Gate

Before flagging ANY unused API route, backend struct/handler/adapter, `node-daemon` module, or `admin-console` component/hook/API client as dead code, **read the relevant design docs first** so you never delete forward-designed scaffolding or upcoming features:

1. **Software Factory Progress & Pending Deltas:**
   - `docs/superpowers/specs/2026-12-22-aegis-software-factory-progress.md` (§1 and §1.5 Spec Delta Queue — inspect `Spec-Rev` vs `Impl-Rev`, pending `F15`–`F21` deltas, deferred items).
   - `docs/superpowers/specs/2026-12-21-aegis-software-factory-spec-index.md` to map the target package/route/component to its owning spec.
2. **Phase Design Specs & Plans:**
   - Read matching specs in `docs/superpowers/specs/` (e.g., `F1`–`F21`, `2026-12-27-aegis-overnight-factory-deltas-design.md`, `2026-12-26-aegis-approval-webhook-design.md`, `2026-12-26-aegis-parallel-stages-design.md`).
   - Check `docs/superpowers/plans/` for staged/upcoming implementation waves.
3. **Architecture, PRD, ADRs, Runbooks & QA Contracts:**
   - `docs/prd.md`
   - `docs/architecture/` (`AEGIS_PLATFORM_ARCHITECTURE.md`, `aegis-software-factory-direction.md`, `load-bearing-rules.md`, `dependency-blast-radius-map.md`, `engine-provider-matrix.md`, `interceptor-matrix.md`)
   - `docs/adr/` (`0001`–`0003`+)
   - `docs/runbooks/` (phase handoff notes & wiring notes) and `docs/qa/F18-F20-qa-acceptance-plan.md`

> **Hard Rule:** Any API endpoint, Go interface/type/handler, Node executor/interceptor, or React/TS API client/component/route that is explicitly designed in the specs, plans, PRD, ADRs, or QA plans for current or future phases MUST be classified as **Preserved (Spec-Backed / Pre-Designed)** and **NOT deleted**, even if it currently has 0 production callers.

## 2. Dual-Graph Discovery & Verification (`codegraph` + `gitnexus`)

Combine BOTH graph engines — never rely on only one tool or raw grep:

| Step | Tool | Purpose |
|---|---|---|
| **0. Index Freshness Gate** | Check `.gitnexus/meta.json` `lastCommit` vs `origin/main` | **Mandatory before trusting 0-caller queries:** if GitNexus index lags `origin/main`, either refresh (`npx gitnexus analyze`) or run an explicit Go AST / Node / TS scan across BOTH exported and unexported symbols on `origin/main` — NEVER narrow to unexported-only when stale. |
| **A. Semantic & Cross-Layer Exploration** | `codegraph` MCP -> `codegraph_explore({projectPath: "c:\\AEGIS", query: "<symbol / file / route / API path>"})` | Inspect verbatim source and cross-file call paths in one pass; catch string-based HTTP routes, frontend `src/api/*.ts` callers, React hooks/components, NATS subjects, and wiring adapters across Go / Node / TS. |
| **B. Structural Caller & Impact Proof** | `gitnexus` MCP -> `cypher`, `context`, `impact({repo: "AEGIS", target: "<symbol>", direction: "upstream", includeTests: true})` | Find 0-caller symbols structurally, inspect 360° callers/callees/execution flows, and verify `d=1` blast radius before any edit. |
| **C. Disagreement Resolution & Cascading Orphan Check** | Cross-check both outputs + design docs, then re-scan dependents of removed symbols | **Fail-closed:** if *either* CodeGraph or GitNexus shows a production reference (or dynamic dispatch / embed / contract gate), **KEEP** the symbol. After deleting any dead function, immediately check whether its sentinel errors, helper types, or imports became newly orphaned (e.g., deleting `readAllBounded` orphaned `ErrPayloadTooLarge`). |

Partition the requested scope (or full repo if unspecified) across AEGIS's layers:
1. **Go (`cmd/`, `internal/`, `tests/`):**
   - Use `gitnexus_cypher` / `gitnexus_context` + `codegraph_explore` to find **BOTH exported AND unexported** functions, methods, sentinel `var Err*`, structs, and especially **`Register*Routes`** wrappers (including legacy shims superseded by `*WithLookup` / `*WithFactory` variants in recent security/feature PRs) with 0 non-test production callers.
   - Check blank-identifier import-keeper lines (`var _ = <stdlib>`) across BOTH production packages (`cmd/`, `internal/`) AND `tests/` (never omit `tests/`).
   - Cross-check with `cmd /c "c:\go\bin\go.exe vet ./..."` and `staticcheck`/`deadcode` if installed.
   - Watch for interface satisfaction, `//go:embed`, reflection, JSON tags, HTTP/MCP dynamic dispatch, and future-phase specs before flagging anything dead.
2. **Node-Daemon (`node-daemon/`):**
   - Check exported functions/modules imported nowhere outside `test-fixtures/` or dead branches in `daemon.mjs` using both `codegraph_explore` and `gitnexus_context`.
   - Always check `tests/lint/no_direct_broker_calls.mjs` (R14) and `tests/integration/load_bearing_rules_test.mjs` (R1–R36) so required single-home files are never removed.
3. **Admin Console (`admin-console/`):**
   - Check unused components, hooks, API wrappers (`src/api/*.ts`), dead types, and stale assets in `internal/console/dist/` (confirm `vite.config.ts` keeps `emptyOutDir: true` + `.gitkeep`).
   - Cross-check every unused FE API wrapper, route, or drawer against `docs/superpowers/specs/` and `docs/superpowers/plans/` before deleting — frontend contracts are often scaffolded ahead of backend wiring (or vice versa).

## 3. Candidate Triage & Protected Allowlist

Classify every 0-caller candidate into one of 3 explicit buckets before making edits:
- **DELETE (Confirmed Dead):** 0 production callers in BOTH CodeGraph and GitNexus, superseded/orphaned, and confirmed NOT referenced in any active/upcoming spec, plan, PRD, ADR, or QA contract.
- **PRESERVE (Spec-Backed / Pre-Designed / Opt-In):** 0 current callers, but designed for a future phase/delta, `OPT_IN` capability, or protected contract -> **DO NOT DELETE**; document in the PR's *Preserved* table.
- **ESCALATE (Ambiguous):** Unclear intent or partial mention in docs -> **DO NOT DELETE** autonomously; flag in the report or ask the user via `ask_question`.

### Hard Protected Allowlist (Do NOT Delete Unless Explicitly Requested)

| Path / Pattern | Why Protected |
|---|---|
| `db/migrations/0005`–`0063` | Shipped immutable migrations (R7; always check latest prefix on `origin/main`) |
| `internal/console/dist/.gitkeep` | Required for `//go:embed all:dist` on clean checkouts |
| `cmd/opsrunner/.gitkeep` | Intentional binary placeholder |
| `internal/factory/definition/imports.go` | Deferred `F15b` (`imports/extends`) |
| `internal/router/{vault_broker,dashboard_auth,plugin_manifest}.go` | `OPT_IN` F21+ contract helpers |
| `node-daemon/executors/{cua_driver,emulator_sidecar,browser_use}.mjs` | `OPT_IN` capability executors |
| `node-daemon/interceptors/proxy.mjs` | Deferred proxy interceptor (tested by `dispatch_plan_test.mjs`) |
| Any file referenced by `docs/architecture/load-bearing-rules.md` | Enforced by `load_bearing_rules_test.mjs` |
| Any API / backend / frontend symbol tied to an open/deferred item in `docs/superpowers/specs/` or `docs/superpowers/plans/` | Pre-designed for upcoming phases/deltas |

## 4. Safe Removal & PR Workflow

1. Create sibling worktree from `origin/main`:
   `git fetch origin; git -c core.autocrlf=false worktree add -b chore/dead-code-<topic> C:\AEGIS__dead-code-<topic> origin/main`
2. For each candidate symbol/file, verify ALL THREE gates:
   - **CodeGraph:** `codegraph_explore({projectPath: "c:\\AEGIS", query: "<symbol / file / route>"})` confirms 0 active cross-layer callers/paths.
   - **GitNexus:** `gitnexus_impact({repo: "AEGIS", target: "<symbol>", direction: "upstream", includeTests: true})` confirms `d=1` has 0 production callers (if only unit tests reference it, confirm it is genuinely superseded, not `OPT_IN` or spec-backed, before removing dead test + dead code together).
   - **Design Docs:** Confirmed not part of an upcoming/deferred spec, plan, PRD, ADR, or QA contract.
3. Keep each PR cohesive (`<= 800` lines changed) so reviewers can audit deletions cleanly.
4. Run full verification:
   - `gitnexus_detect_changes()`
   - `cmd /c "c:\go\bin\go.exe vet ./..."`
   - `cmd /c "c:\go\bin\go.exe build ./..."`
   - `cmd /c "c:\go\bin\go.exe build -tags nats -o %TEMP%\aegis-dc-nats.exe ./cmd/gatewayd"` (delete temp binary immediately afterwards so build-tag-guarded symbols are verified too)
   - `cmd /c "c:\go\bin\go.exe test -race -count=1 <affected Go packages> ./tests/authz/... ./tests/chaos/... ./tests/trust/..."`
   - `node tests/integration/load_bearing_rules_test.mjs`
   - `node tests/qa/f18_f20_contract_gate.mjs`
   - `node tests/lint/no_direct_broker_calls.mjs`
   - If FE touched: `pnpm --dir admin-console exec tsc --noEmit`, `pnpm --dir admin-console test`, `pnpm --dir admin-console run check:ui`
5. Commit, push, and open PR with TWO Markdown tables:
   - **Removed:** `File / Symbol | CodeGraph Check | GitNexus Impact | Design Docs Check | Tests Updated`
   - **Preserved (Spec-Backed / Pre-Designed):** `File / Symbol | Reason Preserved | Spec / Plan Reference`

## 5. Mandatory Activity Report Archiving

Every run (including `audit_only` runs with 0 PRs) MUST archive its full report so the user can review activity by **time** and **agent type** (never write into `docs/agent-reports/live-verifier/`; independent false-positive/false-negative sign-off is owned by `live-verifier`):

1. Write `docs/agent-reports/dead-code-cleaner/<YYYY-MM-DD>_<HHMM>_<slug>.md` with YAML frontmatter:
   ```yaml
   ---
   agent: dead-code-cleaner
   timestamp: "YYYY-MM-DDTHH:MM:SS+07:00"
   date: "YYYY-MM-DD"
   title: "<Short run title>"
   scope: "<Packages / layers audited>"
   status: "pr_open" # merged | pr_open | audit_only | blocked
   pr: "<PR number or empty>"
   pr_url: "<GitHub PR URL or empty>"
   branch: "<Branch name or —>"
   commit: "<Short SHA or —>"
   summary: "<One-line summary of removals, preserved items, and test status>"
   ---
   ```
2. Include Protocol/Tooling confirmation, Removed table, Preserved (Spec-Backed) table, Escalated items, and Exact Verification Results.
3. If working in a sibling worktree, save the report in the worktree (commit with PR) AND mirror it to `c:\AEGIS\docs\agent-reports\dead-code-cleaner\`.
4. Run `node docs/agent-reports/rebuild-index.mjs` in `c:\AEGIS` (and in the worktree if present) to regenerate `docs/agent-reports/INDEX.md`.
