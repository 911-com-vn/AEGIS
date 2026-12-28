---
agent: live-verifier
timestamp: "2026-12-28T22:05:00+07:00"
date: "2026-12-28"
title: "Independent Adversarial Review of dead-code-cleaner (Pass 1 PR #82 & Pass 2 audit_only)"
scope: "Pass 1 (PR #82 / e11a80b vs 5fc5d2d), Pass 2 (audit_only on f2dc787), and Full-Repo False-Negative Audit on HEAD f43619c (cmd/, internal/, node-daemon/, admin-console/, tests/)"
status: "partial"
pr: "82"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/82"
branch: "5fc5d2d -> e11a80b -> f2dc787 -> f43619c"
commit: "f43619c"
summary: "Pass 1 (PR #82): 100% safe (0 false positives, all live gates green). Pass 2 (audit_only): 6 prod var _= lines & isAuthenticated verified, but MISSED 2 exported Register*Routes orphaned by PR #83, 6 test var _= lines in tests/, 8 pre-existing zero-ref exported Go/TS symbols, and post-PR #88 4 orphaned sync verify_commands.mjs exports."
---

# Independent Adversarial Review of `dead-code-cleaner` (Pass 1 & Pass 2)

- **Reviewer Agent:** `live-verifier` (strictly read-only on all production/test code; zero code edits, zero PRs)
- **Timestamp:** `2026-12-28T22:05:00+07:00`
- **Targets Audited:**
  1. **Pass 1 (`PR #82`, merged `e11a80b` / branch `eefecae`, parent `5fc5d2d`):** `docs/agent-reports/dead-code-cleaner/2026-12-28_1348_pass1_pr82.md`
  2. **Pass 2 (`audit_only` on `f2dc787`):** `docs/agent-reports/dead-code-cleaner/2026-12-28_1845_audit_only_pass2.md`
- **Live Verification Baseline:** `HEAD` @ `f43619c` with fresh GitNexus index (`15,823` nodes, `59,097` edges, `lastCommit: f43619c`) + live `codegraph_explore` + independent Go AST / Node ESM / TypeScript scanners + real Go/Node builds and test suites.

---

## 1. Claimed vs Independently-Verified Scorecard

| # | Item / Author Claim | Author Report | Independent Live-Verified Measurement | Verdict |
|---|---|---|---|---|
| 1 | **Pass 1 diff size & symbol list:** `7 files changed, 105 deletions(-)` removing 13 unexported Go symbols + 4 imports | Pass 1 (`e11a80b`) | `git show --stat e11a80b` & `git diff --shortstat 5fc5d2d e11a80b` = exact `7 files changed, 105 deletions(-)`; all 13 symbols match verbatim | `VERIFIED_LIVE` |
| 2 | **Pass 1 zero false positives:** 0 callers/refs/tests/specs for all 13 removed symbols; `F16-Δ12` superseded `svcStageContext` | Pass 1 (`e11a80b`) | `git grep -w` at `5fc5d2d` & `f43619c` = 0 callers/refs/build-tags/reflection; `2026-12-27-aegis-overnight-factory-deltas-design.md` §2.2 specifies `svcStageContextWithMode`, called directly by `dispatch.go:165` | `VERIFIED_LIVE` |
| 3 | **Pass 1 live build, race tests & contract gates:** `go vet`, `go build`, `go test -race` (8 pkgs), `R1–R36`, `F18–F20`, `R14` | Pass 1 (`e11a80b`) | Re-run live on `f43619c`: `go vet` exit 0, `go build ./...` exit 0, `go build -tags nats ./cmd/gatewayd` exit 0 (`55,148,544` bytes), `go test -race` PASS 8/8, `load_bearing_rules` 2/2, `f18_f20_contract_gate` 181/181, `R14 OK` | `VERIFIED_LIVE` |
| 4 | **Pass 2: 6 production `var _ = <stdlib>` lines confirmed dead** (`escalation_integration.go:145`, `keycloak.go:103`, `mock.go:108`, `task_budget.go:130`, `bench.go:1062-1063`) | Pass 2 (`f2dc787`) | All 6 file paths, line numbers, build-tag absence, and unused-import flags verified on `f43619c`. Minor nit: `escalation_integration.go` has **4** code refs to `context.` (L77, L81, L110, L118) + 1 comment (L144), not 5 code refs. Deletion recommendations remain 100% valid | `PARTIAL_DIFFERENCE` |
| 5 | **Pass 2: "3 test-only `var _ =` lines"** (`nats_consumer_test.go:187`, `p2f4_validate_test.go:68`, `integration_test.go:373`) | Pass 2 (`f2dc787`) | Actual repo-wide count is **9** test-only `var _ =` lines; Pass 2 missed **6** lines under `tests/` (`f18_scorer_pipeline_test.go:372-373`, `f19_webhook_idempotency_test.go:89`, `f19_webhook_signature_test.go:552`, `sse_test.go:173-174`) | `PARTIAL_DIFFERENCE` |
| 6 | **Pass 2: `admin-console/src/auth/useAuth.ts:15` (`isAuthenticated`) has 0 callers** | Pass 2 (`f2dc787`) | Confirmed 0 callers via `codegraph_explore`, `gitnexus_impact` (`impactedCount: 0, risk: LOW`), and `git grep -w isAuthenticated` | `VERIFIED_LIVE` |
| 7 | **Pass 2: "Recent PRs (`#83`, `#84`, `#86`) — Clean (0 dead Go functions)"** | Pass 2 (`f2dc787`) | **False negative:** PR `#83` (`20cb5fb`) orphaned **2 exported `Register*Routes` functions** (`RegisterRuntimeRecoveryRoutes` & `RegisterSkillsAndBundleRoutes`) with 0 prod callers, 0 test callers, and 0 doc refs (`gitnexus_impact: 0`, `codegraph_explore: 0`). Pass 2 only checked *unexported* Go functions, violating `SKILL.md` §2 | `REGRESSION_OR_FALSE` |
| 8 | **Pass 2: `admin-console/src/api/factoryQuality.ts` "All 8 exports actively referenced (3 refs each via `FactoryQualityPanel.tsx` / `FactoryMetrics.tsx`)"** | Pass 2 (`f2dc787`) | All 8 exported *functions* have exactly 3 refs each (def + import + call), exclusively in `FactoryQualityPanel.tsx` (rendered by `FactoryMetrics.tsx`, which does not import `factoryQuality.ts`). File also exports 5 interfaces (used in return types; `WatcherPolicy` imported by `FactoryQualityPanel.tsx`) | `PARTIAL_DIFFERENCE` |
| 9 | **Pass 2: `node-daemon/executors/verify_commands.mjs` "All 8 exports actively referenced"** | Pass 2 (`f2dc787`) | Accurate at `f2dc787` (8 exports, `daemon.mjs` called `runHarnessVerify`). **Superseded post-PR `#88` (`4258ca0`):** now 12 exports on `f43619c`; `daemon.mjs` switched to `runHarnessVerifyAsync`, leaving 4 sync exports (`collectGitDiffStats`, `runRedBeforeGreenAfter`, `runTamperProofRiskSort`, `runHarnessVerify`, ~450 lines) with **0 prod callers** (test-only) | `VERIFIED_LIVE` *(at `f2dc787`; stale on `f43619c`)* |
| 10 | **Pass 2: `visual_card.ts`, `internal/console/dist/`, `factory/risk.py`, `scripts/prove.{sh,ps1}`, `report.go::boolPtr`, `bench.go::max`** | Pass 2 (`f2dc787`) | All verified active/clean: `visual_card.ts` (both exports used in `EventStream.tsx` + tests); `internal/console/dist/` tracks only `.gitkeep`; `factory/risk.py` executed via `git show <ref>:factory/risk.py` (L351 at `f2dc787`, now L380/L884); `prove.sh`/`prove.ps1` live harnesses; `boolPtr` called at `bench.go:910`; `max` called at `bench.go:462` (minor nit: declared at **L1055**, not L1054, and shadows Go 1.21+ builtin `max` under `go 1.27.1`) | `PARTIAL_DIFFERENCE` |
| 11 | **False-Negative Full-Repo Scan (Unexported Go + Node + TS)** | Pass 1 & 2 | **0** missed zero-ref unexported Go funcs/methods/vars/consts (`cmd/` + `internal/`): all 5 zero-prod-ref unexported symbols are intentional test seams (`testRefs=1`). **0** unused named TS imports in `admin-console/src/`. **0** unexported dead funcs in `node-daemon/*.mjs`. **Missed:** 2 PR #83 `Register*Routes`, 7 pre-existing zero-ref exported `internal/` symbols (incl. `ErrPayloadTooLarge` orphaned by Pass 1), 1 zero-ref TS helper (`queryClient.ts:24 :: isDocumentVisible`), 6 `tests/` `var _=` lines | `PARTIAL_DIFFERENCE` |

**Overall Verdict:**
- **Pass 1 (`PR #82` / `e11a80b`):** **PASS — `VERIFIED_LIVE` (0 false positives, 0 regressions).**
- **Pass 2 (`audit_only` on `f2dc787`):** **PARTIAL — Accurate on its 6 prod `var _ =` and `isAuthenticated` findings, but `REGRESSION_OR_FALSE` on its "PR #83 Clean" claim and incomplete on exported `internal/` symbols, `tests/` `var _ =` lines, and `queryClient.ts::isDocumentVisible`.**

---

## 2. Section A — Pass 1 (`PR #82`, `e11a80b`) False-Positive & Safety Audit

### 2.1 Verbatim Commit Verification (`git show e11a80b`)
- Parent commit: `5fc5d2d3f8bc17f178dccbb4b1099d894d0adc22`
- Merged commit: `e11a80b9d54a6f4ffd5b75fe2bee12a6b6d24b77`
- Exact diff stat: `7 files changed, 105 deletions(-)` (exact match with Pass 1 report).

### 2.2 Symbol-by-Symbol False-Positive Audit

| File | Removed Symbol(s) & Imports | Refs at Parent `5fc5d2d` | Refs at `HEAD f43619c` | Build Tags / Reflection / Docs | Verdict |
|---|---|---|---|---|---|
| `internal/factory/eval/store_pg.go` | `strFrom`, `floatPtrFrom`, `boolPtrFrom`, `timePtrFrom` (-40 lines) | Decl only (0 callers) | 0 (only Pass 1 report) | None | `VERIFIED_LIVE` (True Dead) |
| `internal/factory/integration/deliveries.go` | `sortedStrings` + `"sort"` (-8 lines) | Decl + doc comment only (0 callers) | 0 (only Pass 1 report) | None | `VERIFIED_LIVE` (True Dead) |
| `internal/factory/integration/github_adapter.go` | `appendHeader` (-8 lines) | Decl only (0 callers) | 0 (only Pass 1 report) | None | `VERIFIED_LIVE` (True Dead) |
| `internal/factory/integration/registry.go` | `readAllBounded` + `"io"` (-13 lines) | Decl + doc comment only (0 callers) | 0 (only Pass 1 report) | None (Note: left `ErrPayloadTooLarge` orphaned; see §4) | `VERIFIED_LIVE` (True Dead) |
| `internal/factory/workitem/driver.go` | `gateActionOpen`, `svcAdvanceFromStage`, `var _ = json.Marshal` + `"encoding/json"` (-12 lines) | Decl only (0 callers) | 0 (only Pass 1 report) | None (`gateActionSkip` retained) | `VERIFIED_LIVE` (True Dead) |
| `internal/factory/workitem/service_impl.go` | `validStages`, `svcErrorIsCode` + `"errors"` (-17 lines) | Decl only (0 callers) | 0 (only Pass 1 report) | None | `VERIFIED_LIVE` (True Dead) |
| `internal/factory/workitem/stage_context.go` | `svcStageContext` (-7 lines) | Decl + doc comment only (0 callers) | 0 (only Pass 1 report) | **Confirmed superseded by `F16-Δ12`:** `docs/superpowers/specs/2026-12-27-aegis-overnight-factory-deltas-design.md` §2.2 L122 specifies `svcStageContextWithMode(ctx, wi, contextMode)`; `internal/factory/workitem/dispatch.go:165` calls it directly | `VERIFIED_LIVE` (True Dead) |

### 2.3 Live Build, Race Test & Contract Gate Results on `HEAD` (`f43619c`)
All 7 independent verification gates passed with zero errors:
- `cmd /c "c:\go\bin\go.exe vet ./..."` -> **EXIT 0**
- `cmd /c "c:\go\bin\go.exe build ./..."` -> **EXIT 0**
- `cmd /c "c:\go\bin\go.exe build -tags nats -o %TEMP%\aegis-live-verify-gatewayd-nats.exe ./cmd/gatewayd"` -> **EXIT 0** (`55,148,544` bytes; temporary binary removed immediately)
- `cmd /c "c:\go\bin\go.exe test -race -count=1 ./internal/factory/eval/... ./internal/factory/integration/... ./internal/factory/workitem/... ./tests/authz/... ./tests/chaos/... ./tests/trust/..."` -> **PASS 8/8 packages** (49s)
- `node tests/integration/load_bearing_rules_test.mjs` -> **PASS 2/2** (`36.97ms`)
- `node tests/qa/f18_f20_contract_gate.mjs` -> **PASS 181/181** (`FAIL=0 WARN=0`)
- `node tests/lint/no_direct_broker_calls.mjs` -> **PASS (`R14 OK`)**
- Bonus live checks: `node scripts/check-ui.mjs` (in `admin-console/`) -> **PASS (0 hex literal violations)**; `node --test node-daemon/test-fixtures/verify_commands_test.mjs node-daemon/test-fixtures/wave1_prove_risk_test.mjs` -> **PASS 11/11**

---

## 3. Section B — Pass 2 (`audit_only` on `f2dc787`) Claim-by-Claim Accuracy Audit

### 3.1 Production & Test `var _ = <stdlib>` Lines

| File & Line | Actual Line Content | Build Tags | Other Code Refs to Pkg in File | Pass 2 Claim | Live Verification |
|---|---|---|---|---|---|
| `internal/approval/escalation_integration.go:145` | `var _ = context.Background` | None | **4** code refs (L77, L81, L110, L118) + 1 comment (L144) | "used 5x elsewhere" / keep import | `PARTIAL_DIFFERENCE` (4 code refs + 1 comment; deletion valid) |
| `internal/auth/keycloak.go:103` | `var _ = errors.New // keep import` | None | **0** other refs | "0 other refs" / delete + drop `"errors"` | `VERIFIED_LIVE` |
| `internal/auth/mock.go:108` | `var _ = errors.New` | None | **0** other refs | "0 other refs" / delete + drop `"errors"` | `VERIFIED_LIVE` |
| `internal/budget/task_budget.go:130` | `var _ = sort.Strings` | None | **0** other refs | "0 other refs" / delete + drop `"sort"` | `VERIFIED_LIVE` |
| `internal/factory/eval/bench.go:1062` | `var _ = errors.Is` | None | **6** code refs (L76, L80, L87, L103, L117, L120) | "used 6x elsewhere" / keep import | `VERIFIED_LIVE` |
| `internal/factory/eval/bench.go:1063` | `var _ = sort.Strings` | None | **0** other refs | "0 other refs" / delete + drop `"sort"` | `VERIFIED_LIVE` |
| `cmd/gateway/nats_consumer_test.go:187` | `var _ = sync.WaitGroup{}` | None | **0** code refs (+ comment L185) | Listed in "3 test-only" | `VERIFIED_LIVE` |
| `internal/capability/p2f4_validate_test.go:68` | `var _ = context.Background` | None | **0** code refs | Listed in "3 test-only" | `VERIFIED_LIVE` |
| `internal/factory/integration/integration_test.go:373` | `var _ = httptest.NewRequest` | None | **0** code refs | Listed in "3 test-only" | `VERIFIED_LIVE` |
| `tests/integration/f18_scorer_pipeline_test.go:372` | `var _ = errors.Is` | None | **0** code refs (+ comment L371) | **OMITTED by Pass 2** | `MISSED` |
| `tests/integration/f18_scorer_pipeline_test.go:373` | `var _ = json.Marshal` | None | **0** code refs | **OMITTED by Pass 2** | `MISSED` |
| `tests/integration/f19_webhook_idempotency_test.go:89` | `var _ = context.Background` | None | **0** code refs | **OMITTED by Pass 2** | `MISSED` |
| `tests/integration/f19_webhook_signature_test.go:552` | `var _ = json.Unmarshal` | None | **0** code refs | **OMITTED by Pass 2** | `MISSED` |
| `tests/unit/gateway/sse_test.go:173` | `var _ = bufio.NewReader` | None | **0** code refs | **OMITTED by Pass 2** | `MISSED` |
| `tests/unit/gateway/sse_test.go:174` | `var _ = bytes.NewBuffer` | None | **0** code refs | **OMITTED by Pass 2** | `MISSED` |

### 3.2 Escalated Item & PR `#83` / `#84` / `#86` "Clean" Claims

| Item | Pass 2 Claim | Independent Verification on `f43619c` | Verdict |
|---|---|---|---|
| `admin-console/src/auth/useAuth.ts:15 :: isAuthenticated` | 0 callers in CodeGraph & GitNexus (`impactedCount: 0, risk: LOW`) | Confirmed: `codegraph_explore` shows only outgoing `isAuthenticated -> useAuthStore`; `gitnexus_impact` = `0, LOW`; `git grep -w` = only declaration & agent reports | `VERIFIED_LIVE` |
| `admin-console/src/api/factoryQuality.ts` | "All 8 exports actively referenced (`3` refs each via `FactoryQualityPanel.tsx` / `FactoryMetrics.tsx`)" | 8 exported functions (`getFactoryScoreboard`, `listFactoryPRCards`, `listFactoryModelRaces`, `createFactoryModelRace`, `getWatcherPolicy`, `updateWatcherPolicy`, `listPostMergeWatches`, `triggerWatchUndo`) each have 3 refs in `FactoryQualityPanel.tsx` ONLY (`FactoryMetrics.tsx` renders `<FactoryQualityPanel>`). Plus 5 exported interfaces (`ScoreboardResult`, `PRCardItem`, `ModelRaceItem`, `WatcherPolicy`, `PostMergeWatchItem`), all used in function signatures (`WatcherPolicy` also imported in `FactoryQualityPanel.tsx`) | `PARTIAL_DIFFERENCE` |
| `node-daemon/executors/verify_commands.mjs` | "All 8 exports actively referenced (`2`–`12` refs each)" | Verified at `f2dc787` (8 exports, `daemon.mjs` imported `runHarnessVerify`). On `HEAD f43619c` (post-PR `#88`), there are **12** exports; `daemon.mjs` calls `runHarnessVerifyAsync` (L91, L851, L1450), leaving 4 sync exports with **0 production callers** (see §4.2) | `VERIFIED_LIVE` *(at `f2dc787`)* |
| `admin-console/src/lib/visual_card.ts` | Both `isSafeVisualCardHTML` & `sanitizeVisualCardHTML` actively used | Confirmed: both imported & called in `EventStream.tsx:6,280,284` + `visual_card.test.ts` + `wave5_6_helpers.test.ts` | `VERIFIED_LIVE` |
| `internal/console/dist/` | Contains only `.gitkeep` | Confirmed: `git ls-files internal/console/dist` returns solely `internal/console/dist/.gitkeep` | `VERIFIED_LIVE` |
| `factory/risk.py` | Dynamically executed via `git show <base>:factory/risk.py` at `verify_commands.mjs:351` | Confirmed at `f2dc787:351`; on `f43619c` now at `verify_commands.mjs:380` (sync) and `:884` (async) + `wave1_prove_risk_test.mjs` | `VERIFIED_LIVE` |
| `scripts/prove.sh`, `scripts/prove.ps1` | CLI harnesses, referenced by `model_race.go:24` | Confirmed: `internal/factory/eval/model_race.go:24` references `prove.sh`; both are active CLI scripts | `VERIFIED_LIVE` |
| `internal/factory/eval/report.go:440 :: boolPtr` | Active production caller in `bench.go:910` | Confirmed verbatim: `bench.go:910` calls `boolPtr(true)` | `VERIFIED_LIVE` |
| `internal/factory/eval/bench.go:1054 :: max` | Active caller inside `bench.go` (`sameFile=2`) | Declared at **L1055** (L1054 is blank), called at L462 (`sameFile=2` counts decl + 1 call). Note: `go.mod` specifies `go 1.27.1`, so `func max(a, b int) int` is a redundant shadow of Go 1.21+ builtin `max` | `PARTIAL_DIFFERENCE` |

---

## 4. Section C — False-Negative Audit (Blind Spots & Post-PR `#88`–`#92` Backlog)

### 4.1 `MISSED_TRUE_DEAD` — Missed by Pass 1 / Pass 2 (Pre-Existing or Introduced in PR `#83`)

| # | File & Symbol | Introduced / Status | Dual-Graph & Grep Proof | Design-Doc Gate | Classification |
|---|---|---|---|---|---|
| 1 | `internal/router/runtime_recovery_routes.go:19` `RegisterRuntimeRecoveryRoutes` | Orphaned by **PR `#83`** (`20cb5fb`, BEFORE Pass 2) | `gitnexus_impact`: `0, LOW`; `codegraph_explore`: 0 callers; `git grep`: 0 callers/tests. `wire_runtime_recovery.go:19` calls `RegisterRuntimeRecoveryRoutesWithLookup` | 0 hits in `docs/`. Legacy shim passing `lookup=nil` | **`MISSED_TRUE_DEAD` (PR #83 blind spot)** |
| 2 | `internal/router/skills_bundle_routes.go:25` `RegisterSkillsAndBundleRoutes` | Orphaned by **PR `#83`** (`20cb5fb`, BEFORE Pass 2) | `gitnexus_impact`: `0, LOW`; `codegraph_explore`: 0 callers; `git grep`: 0 callers/tests. `wire_skills_bundle.go:13` calls `RegisterSkillsAndBundleRoutesWithFactory` | 0 hits in `docs/`. Legacy shim passing `factories=nil` | **`MISSED_TRUE_DEAD` (PR #83 blind spot)** |
| 3 | `internal/factory/integration/registry.go:323` `var ErrPayloadTooLarge` | Orphaned by **Pass 1 (`PR #82`)** itself when `readAllBounded` was deleted | `git grep -w ErrPayloadTooLarge`: 0 callers, 0 test refs anywhere | 0 hits in specs/plans/QA | **`MISSED_TRUE_DEAD` (Pass 1 leftover)** |
| 4 | `internal/factory/integration/registry.go:312` `AdapterErrorStatus` | Pre-existing | `gitnexus_impact`: `0, LOW`; `git grep`: 0 callers, 0 test refs | 0 hits in `docs/` | **`MISSED_TRUE_DEAD`** |
| 5 | `internal/factory/integration/filter.go:135` `FilterErrorCode` | Pre-existing | `gitnexus_impact`: `0, LOW`; `git grep`: 0 callers, 0 test refs | 0 hits in `docs/` | **`MISSED_TRUE_DEAD`** |
| 6 | `internal/factory/integration/merge.go:174` `IsUnknownSourceError` | Pre-existing | AST cross-repo scan + `git grep`: 0 callers, 0 test refs | 0 hits in `docs/` | **`MISSED_TRUE_DEAD`** |
| 7 | `internal/factory/eval/store_mem.go:490` `IsNotFound` | Pre-existing | AST cross-repo scan + `git grep`: 0 callers, 0 test refs (note: also unguarded `err.Error()` nil-deref) | 0 hits in `docs/` | **`MISSED_TRUE_DEAD`** |
| 8 | `internal/console/embed.go:35` `DistFSRoot` | Pre-existing | `gitnexus_impact`: `0, LOW`; `git grep`: 0 callers, 0 test refs (callers use `DistFS()`/`Mount()`) | 0 hits in `docs/` | **`MISSED_TRUE_DEAD`** |
| 9 | `internal/factory/selfimprove/reviewer.go:15,73` `ErrReviewerNotEligible`, `ReviewerSeedFromRand` | Pre-existing | AST cross-repo scan + `git grep`: 0 callers, 0 test refs | 0 hits in `docs/` | **`MISSED_TRUE_DEAD`** |
| 10 | `admin-console/src/lib/queryClient.ts:24` `export function isDocumentVisible()` | Pre-existing (F17-Δ16) | `gitnexus_impact`: `0, LOW`; `codegraph_explore`: 0 callers; `git grep`: 0 callers, 0 test refs. Exact peer of escalated `useAuth.ts::isAuthenticated` | 0 hits in `docs/` (`#232` is satisfied by `refetchIntervalInBackground: false` on L19) | **`MISSED_TRUE_DEAD` / `ESCALATE`** |
| 11 | 6 `var _ = <stdlib>` lines in `tests/` (`f18_scorer_pipeline_test.go:372-373`, `f19_webhook_idempotency_test.go:89`, `f19_webhook_signature_test.go:552`, `sse_test.go:173-174`) | Pre-existing | `git grep -n "var _ =" -- "*.go"` shows 15 total (6 prod + 9 test); Pass 2 only reported 6 prod + 3 test | None | **`MISSED_TRUE_DEAD` (Test hygiene)** |

### 4.2 Newly Orphaned Post-Pass 2 (PRs `#87`–`#92`, `f2dc787..f43619c`)

| File & Symbol(s) | Cause | Prod Callers | Test Callers | Design-Doc Gate & Recommendation |
|---|---|---|---|---|
| `node-daemon/executors/verify_commands.mjs`: `collectGitDiffStats` (L148), `runRedBeforeGreenAfter` (L235), `runTamperProofRiskSort` (L359), `runHarnessVerify` (L439) (~450 lines) | **PR `#88` (`4258ca0`)** migrated `node-daemon/daemon.mjs` (L91, L851, L1450) exclusively to `runHarnessVerifyAsync` | **0** external prod callers (`collectGitDiffStats`, `runRedBeforeGreenAfter`, `runTamperProofRiskSort` are only called inside `runHarnessVerify`, which has 0 prod callers) | `collectGitDiffStats`: **0** test refs. Other 3 called in `verify_commands_test.mjs` & `wave1_prove_risk_test.mjs` | `2026-12-27-aegis-overnight-factory-deltas-design.md` §2.1 L82 names `runHarnessVerify`. **Classify as `NEWLY_ORPHANED_POST_PASS2` (Test-Only Sync Legacy):** migrate remaining tests to `*Async` and remove duplicate ~450-line sync path in Pass 3 |
| PR `#89`–`#92` (`App.tsx`, `FactoryDetail.tsx`, `FactoryMetrics.tsx`, `FactoryQualityPanel.tsx`, `cmd/gatewayd/`, `internal/pgpoolcfg/`, `internal/automation/lane_lock.go`, `node-daemon/preflight.mjs`) | Route/tab lazy-splitting, PG pool consolidation, SQL splitting, cached Docker probe | **0** newly dead imports, helpers, or components found | Clean | **`VERIFIED_LIVE` (Clean)** |

### 4.3 `CORRECTLY_PRESERVED` (Verified Against Design-Doc Gate & Allowlist)

| File / Symbol(s) | Why `CORRECTLY_PRESERVED` |
|---|---|
| `cmd/aegis-cli/approval.go:113` (`approvalPendingExists`), `cmd/gatewayd/wire_node_certs.go:238` (`registerRoutes`), `cmd/gatewayd/wire_nodes.go:64` (`registerNodeAdminRoutes`), `cmd/gatewayd/wire_snapshot_gc.go:16` (`registerSnapshotGCRoute`), `internal/redact/redact.go:198` (`patterns`) | Only 5 unexported Go symbols with `prodRefs=0` across all of `cmd/` + `internal/`; all 5 have `testRefs=1` as intentional unit-test/benchmark seams (`approvalPendingExists` is in `2026-09-07-aegis-f5-approval.md`; `patterns` is used by `redact_bench_test.go` to benchmark old vs new) |
| `internal/workspace/agentmode/store.go:51` (`NewPostgresApprovalBroker`) | Spec-backed F21 R35 / D4 (`docs/runbooks/F21-core-handoff.md:17`, `F21-deltas-and-workspace-handoff.md:14`) |
| `internal/factory/integration/reply.go:76,96` (`MapEventType`, `TargetFromSourceRef`), `internal/factory/integration/github/app_auth.go:41` (`NewAppAuthFromEnv`), `internal/factory/worker/router_classifier.go:49` (`NewHTTPPromptClassifierFromEnv`), `internal/router/principal_tokens.go:50` (`SetCapabilityJWTIssuer`) | F19 §6.4 / env-configured `OPT_IN` / injection-seam `LIB_READY` constructors |
| `internal/knowledge/maintenance/lifecycle.go` (`PruneCandidates`, `StaleEntries`, `PromotionCandidates`), `internal/queue/scheduler.go:182` (`LaneToPriorityQueueName`), `internal/router/lane_classifier.go:39` (`LaneKeywordsFn`), `internal/router/tunnel_drain.go:106` (`BatchResumeIDs`) | Explicitly named in F2, F12, and F17-Δ21 (Wave K) specs/plans |
| `internal/cluster/{arch_p0_wave_k,arch_p1_wave_m,arch_p2_wave_n,db_scrub_compact,relay_ha_wave_d,storage_wave_d,wave_e_system}.go`, `node-daemon/*` OpenBot+Orca / Paperclip libs, `admin-console/src/lib/wave_*.ts`, `admin-console/src/lib-entries.ts` | Documented `OPT_IN` / `LIB_READY` in `openbot-orca-wiring-audit.md` and `build:lib` exports |
| `db/migrations/0005`–`0063` | Immutable shipped migrations (Rule **R7**) |

---

## 5. Section D — Protocol & Governance Critique (`dead-code-cleaner/SKILL.md`)

1. **Dual-Graph Compliance & Stale Index Risk:**
   - **Pass 1** executed both `codegraph_explore` and `gitnexus` (`cypher`, `context`, `impact`, `detect_changes`) and achieved **0 false positives**.
   - **Pass 2** ran against a **stale GitNexus index (`d7634d8` vs target `f2dc787`)**, missing 5 PRs (`#82`–`#86`) in the graph. Because `gitnexus_cypher` did not reflect PR `#83` (`20cb5fb`), and Pass 2 supplemented it only with an *unexported-only* Go scan of `e11a80b..f2dc787`, it missed the two exported `Register*Routes` functions orphaned by PR `#83`.
   - **Governance Gap:** `dead-code-cleaner/SKILL.md` §2 explicitly requires checking **exported** functions and **`Register*Routes`** with 0 non-test production callers, yet Pass 2 restricted its Go check on PRs `#83`–`#86` to unexported functions only, and did not scan `tests/` for `var _ =` lines.
2. **Hard Protected Allowlist Drift in `SKILL.md`:**
   - `.agents/plugins/aegis-quality-agents/skills/dead-code-cleaner/SKILL.md:63` currently states:
     `| db/migrations/0005–0059 | Shipped immutable migrations (R7) |`
   - Actual shipped migrations on `HEAD f43619c` now reach **`0063`** (`0060_factory_loop_brakes_risk_gate.sql`, `0061_factory_scoreboard_model_race.sql`, `0062_post_merge_watchers.sql`, `0063_perf_factory_quality_indexes.sql`).
   - Pass 2 correctly extended protection to `0005`–`0062` in its report, so no R7 violation occurred, but `SKILL.md:63` should be updated to `db/migrations/0005–0063 (all shipped migrations per R7)` to eliminate future drift.
3. **Recommended Scope for `dead-code-cleaner` Pass 3:**
   - Delete the 2 orphaned PR `#83` `Register*Routes` shims (`RegisterRuntimeRecoveryRoutes`, `RegisterSkillsAndBundleRoutes`).
   - Delete the 6 production + 9 test `var _ = <stdlib>` lines (and unused imports).
   - Delete `ErrPayloadTooLarge` (Pass 1 leftover) + the 6 confirmed zero-ref exported `internal/` helpers (`AdapterErrorStatus`, `FilterErrorCode`, `IsUnknownSourceError`, `IsNotFound`, `DistFSRoot`, `ErrReviewerNotEligible`, `ReviewerSeedFromRand`) after confirming no external plans.
   - Decide with user on `useAuth.ts::isAuthenticated`, `queryClient.ts::isDocumentVisible`, and migrating `verify_commands.mjs` tests to `*Async` so the ~450-line orphaned sync path can be retired.

---

## 6. Raw Verification Evidence Excerpts

```text
# Git ancestry & Pass 1 diff
$ git rev-parse --short HEAD
f43619c
$ git rev-list --parents -n 1 e11a80b
e11a80b9d54a6f4ffd5b75fe2bee12a6b6d24b77 5fc5d2d3f8bc17f178dccbb4b1099d894d0adc22
$ git diff --shortstat 5fc5d2d e11a80b
 7 files changed, 105 deletions(-)

# Live Go vet / build / -tags nats build
VET_EXIT=0
BUILD_EXIT=0
BUILD_NATS_EXIT=0
NATS_BIN_BYTES=55148544

# Live Go race tests (8/8 PASS)
ok  	github.com/aegis/aegis/internal/factory/eval	9.796s
ok  	github.com/aegis/aegis/internal/factory/integration	6.138s
ok  	github.com/aegis/aegis/internal/factory/integration/github	2.696s
ok  	github.com/aegis/aegis/internal/factory/integration/pgsource	3.665s
ok  	github.com/aegis/aegis/internal/factory/workitem	7.691s
ok  	github.com/aegis/aegis/tests/authz	5.519s
ok  	github.com/aegis/aegis/tests/chaos	5.443s
ok  	github.com/aegis/aegis/tests/trust	1.815s
TEST_EXIT=0

# Live Node contract & lint gates
load_bearing_rules_test.mjs: pass 2 / fail 0 (LBR_EXIT=0)
f18_f20_contract_gate.mjs:   PASS=181 FAIL=0 WARN=0 (F18_F20_EXIT=0)
no_direct_broker_calls.mjs:  R14 OK (R14_EXIT=0)
admin-console check-ui.mjs:  check:ui OK (0 hex literal violations in TSX/TS)
node-daemon verify tests:    tests 11 / pass 11 / fail 0 (NODE_VERIFY_TEST_EXIT=0)

# Independent AST scan (unexported zero-prod-ref Go symbols in cmd/ + internal/)
cmd/aegis-cli/approval.go:113       func   approvalPendingExists    testRefs=1
cmd/gatewayd/wire_node_certs.go:238 method registerRoutes           testRefs=1
cmd/gatewayd/wire_nodes.go:64       func   registerNodeAdminRoutes  testRefs=1
cmd/gatewayd/wire_snapshot_gc.go:16 func   registerSnapshotGCRoute  testRefs=1
internal/redact/redact.go:198       var    patterns                 testRefs=1

# Independent git grep for all var _ = across repo (15 total: 6 prod + 9 test)
cmd/gateway/nats_consumer_test.go:187:var _ = sync.WaitGroup{}
internal/approval/escalation_integration.go:145:var _ = context.Background
internal/auth/keycloak.go:103:var _ = errors.New // keep import
internal/auth/mock.go:108:var _ = errors.New
internal/budget/task_budget.go:130:var _ = sort.Strings
internal/capability/p2f4_validate_test.go:68:var _ = context.Background
internal/factory/eval/bench.go:1062:var _ = errors.Is
internal/factory/eval/bench.go:1063:var _ = sort.Strings
internal/factory/integration/integration_test.go:373:var _ = httptest.NewRequest
tests/integration/f18_scorer_pipeline_test.go:372:var _ = errors.Is
tests/integration/f18_scorer_pipeline_test.go:373:var _ = json.Marshal
tests/integration/f19_webhook_idempotency_test.go:89:var _ = context.Background
tests/integration/f19_webhook_signature_test.go:552:var _ = json.Unmarshal
tests/unit/gateway/sse_test.go:173:var _ = bufio.NewReader
tests/unit/gateway/sse_test.go:174:var _ = bytes.NewBuffer

# GitNexus impact (fresh index @ f43619c, 15,823 nodes)
RegisterRuntimeRecoveryRoutes -> impactedCount: 0, risk: LOW
RegisterSkillsAndBundleRoutes -> impactedCount: 0, risk: LOW
isAuthenticated               -> impactedCount: 0, risk: LOW
isDocumentVisible             -> impactedCount: 0, risk: LOW
AdapterErrorStatus            -> impactedCount: 0, risk: LOW
FilterErrorCode               -> impactedCount: 0, risk: LOW
DistFSRoot                    -> impactedCount: 0, risk: LOW
```
