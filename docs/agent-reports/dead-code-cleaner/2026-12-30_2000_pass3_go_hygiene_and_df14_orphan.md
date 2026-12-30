---
agent: dead-code-cleaner
timestamp: "2026-12-30T20:00:00+07:00"
date: "2026-12-30"
title: "Dead-Code Cleanup (Pass 3): DF-14 Orphan, Dead Go Helpers & Test Import Keepers"
scope: "cmd/gatewayd/, cmd/gateway/, internal/{redact,cluster,router,capability}/, internal/factory/{integration,eval,spendlimit}/, tests/"
status: "pr_open"
pr: "149"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/149"
branch: "chore/dead-code-pass3"
commit: "ea008c2"
summary: "Removed DF-14 orphaned HasFreshSecretValue, 6 zero-caller Go symbols (+ orphaned imports), and 9 blank-identifier import-keeper lines in 7 test files; 12/14 race suites + contracts/vet/build/nats GREEN (2 unrelated Windows live-env timeouts documented)."
---

# AEGIS Dead-Code Cleanup (Pass 3)

- **Base Commit:** `origin/main` @ `0d62a9b`
- **Branch:** `chore/dead-code-pass3` (worktree: `C:\AEGIS__dead-code-pass3`)
- **Commit:** `ea008c2`
- **PR:** [#149](https://github.com/911-com-vn/AEGIS/pull/149)

## Protocol & Tooling Confirmation
- **Index Freshness Gate:** `.gitnexus/meta.json` `lastCommit` = `557e379` (lagged `origin/main` `0d62a9b` by 33 commits). Supplemented GitNexus + CodeGraph with full Go AST scan (`go/parser` + `go/ast`) across **both exported and unexported** symbols, Node ESM export scan, TypeScript/React export scan, and repo-wide grep including `tests/`, `scripts/`, and `docs/`.
- **Dual Graph Proof:** Used both `codegraph_explore` and `gitnexus impact` (`includeTests: true`). CodeGraph caught 2 real test callers (`hasAegisHooks`, `withheldCredentialNames`) and repo-wide grep caught `writeHooksFile`; all 3 were preserved fail-closed.
- **Design-Doc Gate:** Cross-checked all zero-ref candidates against `docs/superpowers/specs/`, `docs/superpowers/plans/`, `docs/prd.md`, `docs/architecture/`, `docs/adr/`, `docs/qa/`, `docs/runbooks/`, and `docs/upstream-reports/openbot-orca-wiring-audit.md`.
- **Safety Constraints:** Did NOT touch live stack `task-4719`, Docker `aegis-keycloak`, `C:\AEGIS__self-factory`, `.claude/`, `data/`, `.env`, or `AGENTS.md`/`CLAUDE.md`.

## 1. Removed (Confirmed Dead — Zero Callers in CodeGraph + GitNexus + Design-Doc Gate)

| File / Symbol | CodeGraph Check | GitNexus Impact (`includeTests: true`) | Design Docs Check | Tests Updated |
|---|---|---|---|---|
| `internal/redact/destination_guard.go`: `HasFreshSecretValue` | 0 callers (orphaned after DF-14 security fix stopped calling it due to masked-sentinel bypass) | `impactedCount: 0`, `risk: LOW` | Not required; flagged as bypass in `live-verifier` DF-14 review (`#107`) | None (0 test refs) |
| `cmd/gatewayd/wire_knowledge_mcp.go`: `ErrKnowledgeMCPUnconfigured` (+ orphaned `"errors"` import) | 0 callers | Var not indexed; Go AST + repo-wide grep confirmed 0 refs | Not referenced in DF-10 specs/docs | None (0 test refs) |
| `internal/cluster/sandbox_coordinator.go`: `ErrSandboxNoCheckpoint` | 0 callers | Var not indexed; Go AST + repo-wide grep confirmed 0 refs | Not referenced in AG-14 specs/docs | None (0 test refs) |
| `internal/router/job_tunnel.go`: `ErrJobTunnelDisconnected` | 0 callers | Var not indexed; Go AST + repo-wide grep confirmed 0 refs | Not referenced in DF-03 specs/docs | None (0 test refs) |
| `internal/factory/integration/registry.go`: `CustomConfigs` | 0 callers | `impactedCount: 0`, `risk: LOW` | Not referenced in F19 specs/plans/QA | None (0 test refs) |
| `internal/factory/eval/chaos_eval.go`: `SearchGone` (+ orphaned `"slices"` import) | 0 callers | `impactedCount: 0`, `risk: LOW` | Not referenced in AG-20/F18 specs/plans/QA | None (0 test refs) |
| `internal/factory/spendlimit/store.go`: `AddSpent` | 0 callers | `impactedCount: 0`, `risk: LOW` | Test-only helper, 0 refs in repo | None (0 test refs) |
| `cmd/gateway/nats_consumer_test.go`: `var _ = sync.WaitGroup{}` (+ orphaned `"sync"`) | Blank identifier | Test hygiene | Not applicable | Same file |
| `internal/capability/p2f4_validate_test.go`: `var _ = context.Background` (+ orphaned `"context"`) | Blank identifier | Test hygiene | Not applicable | Same file |
| `internal/factory/integration/integration_test.go`: `var _ = httptest.NewRequest` (+ orphaned `"net/http/httptest"`) | Blank identifier | Test hygiene | Not applicable | Same file |
| `tests/integration/f18_scorer_pipeline_test.go`: `var _ = errors.Is`, `var _ = json.Marshal` (+ orphaned `"errors"`, `"encoding/json"`) | Blank identifier | Test hygiene | Not applicable | Same file |
| `tests/integration/f19_webhook_idempotency_test.go`: `var _ = context.Background` (+ orphaned `"context"`) | Blank identifier | Test hygiene | Not applicable | Same file |
| `tests/integration/f19_webhook_signature_test.go`: `var _ = json.Unmarshal` (+ orphaned `"encoding/json"`) | Blank identifier | Test hygiene | Not applicable | Same file |
| `tests/unit/gateway/sse_test.go`: `var _ = bufio.NewReader`, `var _ = bytes.NewBuffer` (+ orphaned `"bufio"`, `"bytes"`) | Blank identifier | Test hygiene | Not applicable | Same file |

## 2. Preserved (Spec-Backed / Pre-Designed / Test-Referenced / Opt-In)

| File / Symbol | Reason Preserved | Spec / Plan / Tool Reference |
|---|---|---|
| `node-daemon/claude_staging.mjs`: `hasAegisHooks` | Referenced by integration test (caught by CodeGraph) | `tests/integration/dispatch_plan_test.mjs` |
| `node-daemon/env_allowlist.mjs`: `withheldCredentialNames` | Referenced by integration test (caught by CodeGraph) | `tests/integration/env_allowlist_test.mjs` |
| `node-daemon/interceptors/hook.mjs`: `writeHooksFile` | Referenced by integration tests | `tests/integration/hook_contract_test.mjs`, `live_claude_hook_test.mjs` |
| `node-daemon/watchdog.mjs`: `shouldStampHangTick`, `HANG_FAST_TICK_WINDOW_MS`, `HANG_SLOW_TICK_INTERVAL_MS` | Part of F17-Δ6 #32 two-tier stall→hang classification | `F17` §19, `watchdog.mjs:70` |
| `node-daemon/executors/self_improve.mjs`: `parseImprovementResult` | F20 self-improvement executor result parser contract | `F20` D3/D10, R27 |
| `internal/factory/worker/router_classifier.go`: `NewHTTPPromptClassifierFromEnv` | Env-configured opt-in LLM classifier constructor | `F17` L11 |
| `internal/router/tunnel_drain.go`: `BatchResumeIDs` | Explicitly named in F17-Δ21 (Wave K) spec | `F17` §25 |
| `internal/workspace/agentmode/store.go`: `NewPostgresApprovalBroker` | Spec-backed F21 R35 / D4 | `F21` §1–§9 |
| `internal/factory/eval/bench.go`: `SyncBenchmarks` | Explicitly named in F18 spec & QA plan | `F18` §6, `F18-F20-qa-acceptance-plan.md` |
| `internal/factory/worker/service.go`: `EnsureSnapshots` | Explicitly named in F17 spec | `F17` §6 |
| `internal/knowledge/maintenance/lifecycle.go`: `PruneCandidates`, `StaleEntries`, `PromotionCandidates` | Explicitly named in F12 spec | `2026-09-09-aegis-f12-teamai-learnings-design.md` |
| `internal/audit/ledger.go`: `ErrAppendOnly`, `internal/queue/fair_share.go`: `ErrNoCapacity`, `internal/queue/scheduler.go`: `LaneToPriorityQueueName`, `internal/router/lane_classifier.go`: `LaneKeywordsFn` | Explicitly named in F2/F3/F9.1 plans & specs | `2026-09-06-aegis-f2-gateway.md`, `f3-security.md`, `f91-wiring-design.md` |
| `internal/router/principal_tokens.go`: `SetCapabilityJWTIssuer` | Injection seam referenced in `cmd/gatewayd/wire_factory_adapters.go:456` | `live-verifier` Pass 2 review |
| OpenBot/Orca Wave A–P `LIB_READY`/`OPT_IN` modules (`arch_p1_wave_m.*`, `arch_p2_wave_n.*`, `relay_ha_wave_d.go`, `storage_wave_d.go`, `wave_*`, `WaveGCharts`, `sync_wave_m`) | Tracked as `LIB_READY`/`OPT_IN` | `docs/upstream-reports/openbot-orca-wiring-audit.md` |
| `admin-console/src/auth/useAuth.ts`: `isAuthenticated`, `admin-console/src/lib/queryClient.ts`: `isDocumentVisible`, and `Register*Routes` test-covered convenience shims | Conservatively kept (no explicit FE/API shim removal requested) | `SKILL.md` §3 |
| All Hard Protected Allowlist items (`db/migrations/0005`–`0081`, `internal/console/dist/.gitkeep`, `cmd/opsrunner/.gitkeep`, `imports.go`, `cua_driver.mjs`, `emulator_sidecar.mjs`, `browser_use.mjs`, `proxy.mjs`, `vault_broker.go`, `dashboard_auth.go`, `plugin_manifest.go`) | Protected by Design-Doc Gate & R7 | `SKILL.md` §3, `load-bearing-rules.md` |

## 3. Escalated Items
- None blocking. `Register*Routes` legacy test-covered shims (`RegisterApprovalRoutes`, `RegisterApprovalRoutesUI`, `RegisterFactoryRoutes`, `RegisterMCPRegistryRoutes`, `RegisterMCPToolRoutes`, `RegisterOAuthRelayRoutes`, `RegisterArtifactCommentsAndChatRoutes`) remain covered by unit tests and are kept conservatively until an explicit shim-deprecation pass is requested.

## 4. Exact Verification Results
- `go vet ./...`: **PASS (exit 0)**
- `go build ./...`: **PASS (exit 0)**
- `go build -tags nats ./cmd/gatewayd`: **PASS (exit 0)** (temp binary deleted)
- `node tests/integration/load_bearing_rules_test.mjs`: **PASS (2/2)**
- `node tests/qa/f18_f20_contract_gate.mjs`: **PASS (181/181, FAIL=0 WARN=0)**
- `node tests/lint/no_direct_broker_calls.mjs`: **PASS (`R14 OK`)**
- `go test -race -count=1`:
  - **PASS (12/14):** `cmd/gateway` (11.551s), `internal/redact` (2.597s), `internal/cluster` (39.235s), `internal/factory/integration` (6.045s), `internal/factory/eval` (8.755s), `internal/factory/spendlimit` (1.799s), `internal/capability` (2.100s), `tests/integration` (33.238s), `tests/unit/gateway` (13.691s), `tests/authz` (3.391s), `tests/chaos` (3.540s), `tests/trust` (1.885s).
  - **Targeted PASS:** `TestJobTunnelCreateAuthenticateStripAndClose` in `internal/router` (**PASS 0.04s**).
  - **Unrelated pre-existing Windows live-env timeouts:** `cmd/gatewayd` (`TestServiceAccountTokensOverHTTP`: `wire_service_accounts_test.go:323: i/o timeout`) and `internal/router` (`TestPlaybookRoutes`: `playbook_routes_test.go:75: i/o timeout`, `TestLongToolResultsCanBeReadBack`: 10m PG `QueryRow` hang).
