# F20 — Implementation handoff (Self-improvement + Metrics + Artifacts/Preview)

> Lane F20 implementation against `docs/superpowers/specs/2026-12-21-aegis-f20-self-improvement-metrics-design.md`.
> No commits/pushes; no edits to F18/F19 lane files or shared gateway/load-bearing-rule files.

## Shipped in this lane

| Area | Files |
|---|---|
| Schema | `db/migrations/0021_self_improvement.sql` — up-only single tx, 6 tables + `v_factory_task_spend` + §3 indexes, no cross-FK to F15–F19 |
| Self-improvement | `internal/factory/selfimprove/{config,types,state,store,tick,prompt,regressions,propose,reviewer,ulid}.go` + unit tests |
| Metrics | `internal/factory/metrics/{types,compute,prprojection,snapshot,ulid}.go` + unit tests |
| Artifacts | `internal/factory/artifact/{types,store,inspect,service,postgres_store}.go` + unit tests |
| HTTP + MCP | `internal/router/factory_f20.go`, `internal/router/mcp_factory_f20.go` |
| Integration | `tests/integration/f20_{self_improvement,metrics,artifacts,routes_auth}_test.go` (R27, R28, R29, R31 + migration static/PG-conditional) |

## Design invariants enforced

- **R27 / D5 / D7:** selfimprove has no call to `definitions/apply|sync` or GitHub merge. Follow-up run uses `TaskID='imp:'+id`, `Lane='slow'`, `TaskBudget.SetLimit` before the single `queue.Enqueue`. `## Regressions addressed` is deterministically rendered from claimed `scor_` results; `## Evaluation comparison (Before vs After)` is attached when the regression gate passes; `harness_components_changed` uses the 5-value F20-D10 enum.
- **R28 / D6 / R17:** every USD value is computed from `task_budget` only; `scorer_results.cost_tenths` is never summed. Undefined values are `null` with `coverage.notes`; UTC `[from,to)` ≤366d; snapshot TTL 15m + refresh throttle 60s/factory.
- **R29 / D7 / R18:** all artifact endpoints are behind bearer auth + workspace scoping, `nosniff`, MIME sniff allowlist, 50 MiB (413), unsupported MIME (415), redaction via `internal/redact`, sha256 dedupe, `Idempotency-Key`, revoke→410. `pr_link` upserts PR projection; `preview_url` is **record-only** (no proxy/tunnel/fetch).
- **R31 / D9:** `regressionGate.enabled=true` routes `running → evaluating`; failing benchmark/regression sets `regression_gate_failed`, saves `eval_summary`, releases failures and opens **no** PR/approval.

## Gateway wiring left to lead (shared files untouched)

1. In `cmd/gateway/main.go`, build `router.F20Deps` from `cfg.FactoryStore`, `cfg.WorkItemService` (or their narrow equivalents), `metrics.NewService(...)`, `selfimprove.Engine`, `artifact.Service`, `ApprovalStore`; call `router.RegisterF20Routes(app, idp, ledger, deps)` and `router.RegisterF20MCPTools(mcpReg, deps)` (before `RegisterMCPToolRoutesWithPolicy`).
2. In `internal/router/approval.go` decision handler, call `router.F20ApprovalGuard(ctx, p, a)` **before** `AuthorizeDecision` and `router.F20ApprovalDecisionHook(ctx, deps, a)` **after** `store.Update` when `a.Action == "factory.improvement"`.
3. Add `allow` rules for `aegis_factory_metrics` and `aegis_improvement_list` to `deploy/aegis_permissions.yaml` (PolicyGate R13 is fail-closed `ask` without them).
4. Point `docs/architecture/load-bearing-rules.md` R27/R28/R29/R31 `Enforced by` at the four `tests/integration/f20_*_test.go` files, then run `node tests/integration/load_bearing_rules_test.mjs`.

Production stores provided: `selfimprove.PostgresStore`, `metrics.PostgresSnapshotStore`, `artifact.PostgresArtifactStore` + `artifact.LocalBlobStore` (`AEGIS_ARTIFACT_DIR`, default `./data/artifacts`). In-memory implementations are complete (not stubs) for dev gateways and tests.

## Deferred (F20.1 / other lanes)

- **Preview URL serving:** port discovery, outbound tunnel, auth-cookie/scope proxy (`/preview/{art_id}/...`) — v1 only records/revokes `preview_url`.
- **Console UI:** `FactoryMetrics.tsx` / `FactoryImprovements.tsx` + vitest unit tests.
- **S3/MinIO BlobStore driver:** `BlobStore` interface is ready; HA needs shared volume or S3.
- **Node daemon executor:** `node-daemon/executors/self_improve.mjs` + `Context.kind='self_improvement'` routing in `daemon.mjs`.
- **F19 PR webhook → proposal hook & F18 Candidate Diff Benchmark wiring:** hooks defined as `Engine.HandlePRMerged/HandlePRClosed` and `BenchmarkRunner`; production adapters left to F18/F19 integration.

## Verification (run on 2026-12-22)

- `go build ./internal/factory/selfimprove/... ./internal/factory/metrics/... ./internal/factory/artifact/... ./internal/router/... ./cmd/gateway/...` — PASS
- `go test -count=1 ./internal/factory/selfimprove/... ./internal/factory/metrics/... ./internal/factory/artifact/... ./tests/integration/...` — PASS (0021 live-PG check auto-skips without `AEGIS_PG_DSN`/`AEGIS_TEST_PG`; pre-existing `/admin/` baseline failures in other packages are outside this lane)
- `node tests/integration/load_bearing_rules_test.mjs` — pass/fail depends on lead's R27–R29/R31 `Enforced by` update in `load-bearing-rules.md`.
