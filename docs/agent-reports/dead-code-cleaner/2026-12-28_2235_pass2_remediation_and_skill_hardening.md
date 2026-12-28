---
agent: dead-code-cleaner
timestamp: "2026-12-28T22:35:00+07:00"
date: "2026-12-28"
title: "Dead-Code Cleanup (Pass 2) & Skill Hardening"
scope: "internal/router/, internal/factory/{integration,eval,selfimprove}/, internal/console/, internal/{approval,auth,budget}/, .agents/plugins/aegis-quality-agents/"
status: "pr_open"
pr: "96"
pr_url: "https://github.com/911-com-vn/AEGIS/pull/96"
branch: "chore/dead-code-pass2-and-skill-hardening"
commit: "7021527"
summary: "Removed 2 PR #83 orphaned Register*Routes shims, 8 zero-caller exported internal/ symbols (incl. Pass 1 cascading orphan ErrPayloadTooLarge), 6 prod var _= lines + redundant func max, hardened dead-code-cleaner skill & agent, and archived live-verifier review; 100% local tests & contracts GREEN."
---

# AEGIS Dead-Code Cleanup (Pass 2) & Skill Hardening

- **Triggered By:** Independent adversarial review by `live-verifier` ([2026-12-28_2205_dead_code_cleaner_independent_review.md](../live-verifier/2026-12-28_2205_dead_code_cleaner_independent_review.md))
- **Base Commit:** `origin/main` @ `7cbc43c`
- **Branch:** `chore/dead-code-pass2-and-skill-hardening`

## 1. Removed (Confirmed Dead — Zero Callers in CodeGraph + GitNexus + Design-Doc Gate)

| File / Symbol | CodeGraph Check | GitNexus Impact (`includeTests: true`) | Design Docs Check | Tests Updated |
|---|---|---|---|---|
| `internal/router/runtime_recovery_routes.go`: `RegisterRuntimeRecoveryRoutes` | 0 callers (superseded by `RegisterRuntimeRecoveryRoutesWithLookup` in PR `#83`; legacy shim passed `lookup=nil`) | `impactedCount: 0`, `risk: LOW` | Not required; ACL-enforced `*WithLookup` variant is wired | None (0 test refs) |
| `internal/router/skills_bundle_routes.go`: `RegisterSkillsAndBundleRoutes` | 0 callers (superseded by `RegisterSkillsAndBundleRoutesWithFactory` in PR `#83`; legacy shim passed `factories=nil`) | `impactedCount: 0`, `risk: LOW` | Not required; ACL-enforced `*WithFactory` variant is wired | None (0 test refs) |
| `internal/factory/integration/registry.go`: `AdapterErrorStatus`, `ErrPayloadTooLarge` | 0 callers (`ErrPayloadTooLarge` orphaned when Pass 1 removed `readAllBounded`) | `impactedCount: 0`, `risk: LOW` | Not referenced in F19 specs/plans/QA | None (0 test refs) |
| `internal/factory/integration/filter.go`: `FilterErrorCode` | 0 callers | `impactedCount: 0`, `risk: LOW` | Not referenced in F19 specs/plans/QA | None (0 test refs) |
| `internal/factory/integration/merge.go`: `IsUnknownSourceError` (+ unused `"strings"`) | 0 callers | `impactedCount: 0`, `risk: LOW` | Not referenced in F19 specs/plans/QA | None (0 test refs) |
| `internal/factory/eval/store_mem.go`: `IsNotFound` (+ unused `"strings"`) | 0 callers | `impactedCount: 0`, `risk: LOW` | Not referenced in F18 specs/plans/QA | None (0 test refs) |
| `internal/console/embed.go`: `DistFSRoot` | 0 callers (`DistFS` & `Mount` kept) | `impactedCount: 0`, `risk: LOW` | Not referenced in F5b plan | None (0 test refs) |
| `internal/factory/selfimprove/reviewer.go`: `ErrReviewerNotEligible`, `ReviewerSeedFromRand` (+ unused `"encoding/binary"`) | 0 callers | `impactedCount: 0`, `risk: LOW` | Not referenced in F20 specs/plans/QA | None (0 test refs) |
| `internal/approval/escalation_integration.go`: `var _ = context.Background` | `context` used 4x in file | Blank identifier | Hygiene | None |
| `internal/auth/keycloak.go`: `var _ = errors.New` (+ unused `"errors"`) | 0 other refs to `errors` | Blank identifier | Hygiene | None |
| `internal/auth/mock.go`: `var _ = errors.New` (+ unused `"errors"`) | 0 other refs to `errors` | Blank identifier | Hygiene | None |
| `internal/budget/task_budget.go`: `var _ = sort.Strings` (+ unused `"sort"`) | 0 other refs to `sort` | Blank identifier | Hygiene | None |
| `internal/factory/eval/bench.go`: `var _ = errors.Is`, `var _ = sort.Strings` (+ unused `"sort"`), redundant `func max` | Builtin `max` (Go 1.21+, `go 1.27.1`) used at L462 | Blank identifier / builtin shadow | Hygiene | None |

## 2. Preserved (Intentionally Kept / Escalated)

| File / Symbol | Reason Preserved | Reference |
|---|---|---|
| `node-daemon/executors/verify_commands.mjs`: sync exports (`runRedBeforeGreenAfter`, `runTamperProofRiskSort`, `runHarnessVerify`, `collectGitDiffStats`) | Sync test suites (`verify_commands_test.mjs`, `wave1_prove_risk_test.mjs`) still exercise sync APIs; defer deletion until tests migrate exclusively to `*Async` | PR `#88` (`4258ca0`) |
| `admin-console/src/auth/useAuth.ts :: isAuthenticated`, `admin-console/src/lib/queryClient.ts :: isDocumentVisible` | Small exported convenience helpers kept conservatively without explicit FE deletion request | Escalated in Pass 2 & `live-verifier` review |
| All Protected Allowlist / `OPT_IN` / `LIB_READY` / spec-backed modules & migrations `0005`–`0063` | Protected by Design-Doc Gate & R7 | `SKILL.md` §3, `load-bearing-rules.md` |

## 3. `dead-code-cleaner` Skill & Agent Hardening
- Updated Hard Protected Allowlist in `.agents/plugins/aegis-quality-agents/skills/dead-code-cleaner/SKILL.md` from `db/migrations/0005`–`0059` to `0005`–`0063`.
- Added **Step 0 — Index Freshness Gate** (check `.gitnexus/meta.json` `lastCommit` vs `origin/main`; never restrict to unexported-only when stale).
- Added explicit requirement to sweep exported `Register*Routes` shims, zero-ref exported `internal/` symbols, and `tests/` `var _ =` lines.
- Added **Cascading Orphan Check** so deleting a dead function triggers an immediate check of its companion sentinel errors/types/imports.

## 4. Exact Verification Results
- `go vet ./...`: **PASS (exit 0)**
- `go build ./...`: **PASS (exit 0)**
- `go build -tags nats ./cmd/gatewayd`: **PASS (exit 0)**
- `go test -race -count=1` (12 packages: `router`, `factory/integration`, `integration/github`, `integration/pgsource`, `factory/eval`, `factory/selfimprove`, `console`, `approval`, `auth`, `budget`, `tests/authz`, `tests/chaos`, `tests/trust`): **PASS 12/12**
- `node tests/integration/load_bearing_rules_test.mjs`: **PASS 2/2**
- `node tests/qa/f18_f20_contract_gate.mjs`: **PASS 181/181 (`FAIL=0 WARN=0`)**
- `node tests/lint/no_direct_broker_calls.mjs`: **PASS (`R14 OK`)**
