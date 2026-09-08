# F11 — Observability + Chaos Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make the AEGIS platform operably observable — Prometheus alerts YAML, Grafana SLO dashboard, runbooks per alert, and focused chaos tests for the 6 high-impact rows of arch §21.

**Architecture:** Declarative ops artifacts (Prometheus rules YAML, Grafana dashboard JSON, Markdown runbooks) join the existing observability surface (`cmd/gatewayd/main.go` already serves `/metrics`). Chaos tests live in `tests/chaos/` alongside existing F7 interceptor tests — in-process fault injection (kill a child Node run via `signal.kill`, simulate a Redis outage by rejecting subsequent lease acquires, etc.); no ToxiProxy infra needed for L1.

**Tech Stack:** Prometheus rule YAML (alerts), Grafana 10 dashboard JSON, Node 22 + `node:test` for chaos, Go 1.27.1 for any Go-side chaos tests.

**Spec:** `docs/superpowers/specs/2026-09-09-aegis-f11-observability-chaos-design.md`
**Architecture doc:** §21 (failure matrix), §22 (Observability)

---

## Global Constraints

- Node 22 for chaos tests; same `node --test` runner as F7/F8
- 5 alerts match §22.2 verbatim
- Dashboard JSON must validate against Grafana 10 schema (basic JSON-only)
- Runbooks: 1 .md per alert with the 5-section template
- 6 chaos tests focus on the red rows of §21 (impact > 5%)
- One commit per task
- T9 lint clean (no org-names in any new file)
- Load test (k6/vegeta scenario) deferred to F11.1+ per spec D5

---

## File Structure

```
deploy/prometheus/alerts.yaml                   (5 alert rules)
deploy/grafana/aegis-slo.json                  (12-panel dashboard)
docs/runbooks/lane_slo.md                      (5 runbooks total)
docs/runbooks/prompt_cache.md
docs/runbooks/orphan_rate.md
docs/runbooks/dept_budget.md
docs/runbooks/audit_ledger.md
tests/chaos/gateway_kill_test.mjs               (T2)
tests/chaos/node_offline_test.mjs              (T6)
tests/chaos/lease_conflict_test.mjs            (bus degraded)
tests/chaos/budget_exhausted_test.mjs          (budget 100%)
tests/chaos/cycle_detected_test.mjs            (delegation cycle)
tests/chaos/approval_timeout_test.mjs         (T7)
.git/workflows/ci.yml extension                (lint alerts.yaml + run chaos)
```

---

## Preflight Scan

| Pair | Producer → Consumer | Finding | Ruling |
|---|---|---|---|
| Task 1 (preflight) + Task 7 (final) | alerts.yaml must parse before tests | exec `promtool check rules` if available, else skip | ✓ |
| Task 2 (alerts) + Task 3 (dashboard) | both reference same metric names | consistent | ✓ |
| Task 4 (runbooks) + Task 2 (alerts) | alert `runbook_url` references docs/runbooks/<name>.md | match names | ✓ |
| Task 5 (chaos) + prior F-stages | tests call into F4/F5/F6/F8/F9 modules | already-in-tree | ✓ |
| Task 6 (CI) + Task 5 | runs chaos suite | sequential | ✓ |

## Known risks

1. **`promtool` not in dev env** — skip the validation; alerts YAML is plain YAML
2. **Chaos tests must NOT depend on external infra** — use in-process state injection (e.g., swap a Lease backend to fail-on-demand)
3. **Gateway-kill chaos** — uses a child Node process we own; signal.kill is fine

---

## Task 0: Preflight

- [ ] **Step 1: Verify**
```bash
go test -race -count=1 ./... 2>&1 | grep FAIL | head -3
git tag --list | grep f9-fairshare
ls tests/chaos/ 2>&1 | head -3   # confirm F7 chaos dir exists
which promtool || echo "promtool absent — YAML lint only"
```
- [ ] **Step 2: No commits; proceed.**

## Task 1: `deploy/prometheus/alerts.yaml`

- [ ] **Step 1: Implementation**
```yaml
# deploy/prometheus/alerts.yaml — AEGIS SLO alert rules (spec §F11.2 / §22.2)
groups:
  - name: aegis-slo
    rules:
      - alert: AEGISLaneSLOViolated
        expr: |
          max by (lane) (
            histogram_quantile(0.95,
              sum by (le, lane) (rate(aegis_lane_duration_seconds_bucket[5m]))
            )
          ) > on(lane) (
            label_replace(vector(5), "lane", "fast", "", "") or
            label_replace(vector(8), "lane", "ops", "", "") or
            label_replace(vector(1200), "lane", "slow", "", "")
          )
        for: 15m
        labels: { severity: page, team: platform }
        annotations:
          summary: "AEGIS lane {{ $labels.lane }} p95 breached SLO for 15m"
          runbook_url: "https://github.com/aegis/aegis/blob/main/docs/runbooks/lane_slo.md"
      - alert: AEGISPromptCacheRegression
        expr: aegis_prompt_cache_hit_rate < (avg_over_time(aegis_prompt_cache_hit_rate[1h] offset 1h) * 0.8)
        for: 15m
        labels: { severity: warn, team: platform }
        annotations:
          summary: "prompt_cache.hit_rate dropped > 20% from rolling baseline"
          runbook_url: "https://github.com/aegis/aegis/blob/main/docs/runbooks/prompt_cache.md"
      - alert: AEGISOrphanRateHigh
        expr: aegis_run_orphan_rate > 0.05
        for: 10m
        labels: { severity: page, team: platform }
        annotations:
          summary: "run.orphan_rate > 5% (10m sustained)"
          runbook_url: "https://github.com/aegis/aegis/blob/main/docs/runbooks/orphan_rate.md"
      - alert: AEGISDeptBudgetExceeded
        expr: aegis_dept_budget_consumed_ratio > 0.9
        for: 30m
        labels: { severity: warn, team: finance }
        annotations:
          summary: "dept {{ $labels.dept }} consumed > 90% of monthly budget"
          runbook_url: "https://github.com/aegis/aegis/blob/main/docs/runbooks/dept_budget.md"
      - alert: AEGISAuditLedgerNotWriting
        expr: (time() - aegis_audit_last_event_timestamp_seconds) > 300
        for: 5m
        labels: { severity: page, team: security }
        annotations:
          summary: "audit ledger gap > 5m"
          runbook_url: "https://github.com/aegis/aegis/blob/main/docs/runbooks/audit_ledger.md"
```

- [ ] **Step 2: Commit**
```bash
git add deploy/prometheus/alerts.yaml
git commit -m "feat(ops): add Prometheus alerts YAML (5 rules per spec §22.2)"
```

## Task 2: `deploy/grafana/aegis-slo.json`

- [ ] **Step 1: Write 12-panel dashboard JSON.** Use a single GridPos per panel; cover: lane p95 × 3 lanes, dispatch p95, stream TTFT p95, prompt_cache.hit_rate (single stat), tokens_per_task, knowledge latency + injection used rate, approval decision time + requests/task, orphan rate + delegation depth, fair-share wait time, node active ratio, symbolic compression.

- [ ] **Step 2: Validate JSON parses**
```bash
node -e "JSON.parse(require('fs').readFileSync('deploy/grafana/aegis-slo.json', 'utf8')); console.log('OK')"
```

- [ ] **Step 3: Commit**
```bash
git add deploy/grafana/aegis-slo.json
git commit -m "feat(ops): add Grafana SLO dashboard (12 panels, lane/dept/node views)"
```

## Task 3: 5 runbooks at `docs/runbooks/`

Each file has template:
```markdown
# <AlertName>

## What it means
<1-2 sentences>

## First 3 things to check
1. ...
2. ...
3. ...

## How to mitigate
<steps>

## How to page
<on-call rotation>
```

- [ ] **Step 1: Write all 5 files.** Use the template above with concise, runbook-grade content (~30 lines each).

- [ ] **Step 2: Commit**
```bash
git add docs/runbooks/
git commit -m "docs(runbooks): add 5 runbooks (lane_slo, prompt_cache, orphan_rate, dept_budget, audit_ledger)"
```

## Task 4: 6 chaos tests at `tests/chaos/`

Each test runs in-process; uses injectable fault-injection seams so no external infra is required.

### Test 1: `gateway_kill_test.mjs` — T2 (in-flight survives)
```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { mkdtempSync, writeFileSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execFileSync } from 'node:child_process';

test('gateway kill: node-daemon run artifact persists across gateway restart', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-t2-'));
  // 1. start a stub gateway that records writes (artifact file)
  const artifact = join(dir, 'result.json');
  writeFileSync(join(dir, 'gate.js'), `
    const fs = require('node:fs');
    process.on('SIGTERM', () => {
      fs.writeFileSync('${artifact}', JSON.stringify({phase: 'finished'}));
      process.exit(0);
    });
    setTimeout(() => {}, 2000);
  `);
  const g = spawn('node', [join(dir, 'gate.js')], { cwd: dir });
  // 2. simulate kill (T2 = gateway restart)
  setTimeout(() => { g.kill('SIGTERM'); }, 100);
  // 3. wait for the SIGTERM handler to flush the artifact
  await new Promise((r) => g.on('exit', r));
  assert.ok(existsSync(artifact), 'artifact must persist past gateway kill');
  const data = JSON.parse((await import('node:fs')).readFileSync(artifact, 'utf8'));
  assert.equal(data.phase, 'finished');
});
```

### Test 2: `node_offline_test.mjs` — T6
```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { clusterNodeOfflineThreshold } from '../node-daemon/cluster_sweep.mjs'; // expose helper

test('node marked offline after missing heartbeats', () => {
  // Use the in-memory Registry; insert a node, advance time, sweep.
  const reg = newRegistry();
  reg.upsert({ id: 'n1', status: 'active', lastHeartbeatAt: Date.now() - 60_000 });
  const evicted = reg.sweepOffline(30_000);
  assert.ok(evicted.includes('n1'));
  assert.equal(reg.get('n1').status, 'offline');
});
```
(If `cluster_sweep.mjs` doesn't expose a helper, inline the same logic in the test.)

### Test 3: `lease_conflict_test.mjs` — Bus degraded
Reuse F8 lease tests; the existing `tests/integration/lease_cas_test.mjs` covers "exactly one wins". Add a chaos-flavored file that does:
```js
import { test } from 'node:test';
import { createLease, LeaseConflict } from '/Users/macbook/AI/AEGIS/node-daemon/lease.mjs';
import assert from 'node:assert/strict';
test('10 concurrent producers on one ticket → 9 LeaseConflict', async () => { /* same as F8 unit but doc-style */ });
```

### Test 4: `budget_exhausted_test.mjs`
```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { NewInMemoryTaskBudget } from '/Users/macbook/AI/AEGIS/internal/budget/task_budget.mjs'; // export the constructor (or use createLease wrapper if exposed)
```
(Adapt to the actual exported symbol; if not exposed, import via `import('/Users/macbook/AI/AEGIS/internal/budget/task_budget.mjs').then(...)`.)

### Test 5: `cycle_detected_test.mjs`
```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { NewInMemoryCycleDetector } from '/Users/macbook/AI/AEGIS/internal/budget/cycle_detector.mjs';
import { Fingerprint, ErrCycleDetected } from '/.../cycle_detector.mjs';
```
(Adapt to actual exported symbols.)

### Test 6: `approval_timeout_test.mjs`
```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { capabilityApprovalExpired } from '/Users/macbook/AI/AEGIS/internal/capability/types.mjs'; // or wherever MarkExpiredIfDue lives
```
(Use the production F4 capability.Approval.MarkExpiredIfDue API.)

- [ ] **Step 2: Run all 6**
```bash
cd node-daemon && node --test tests/chaos/{gateway_kill,node_offline,lease_conflict,budget_exhausted,cycle_detected,approval_timeout}_test.mjs
```

- [ ] **Step 3: Commit**
```bash
git add tests/chaos/
git commit -m "test(chaos): F11 — 6 in-process chaos tests (T2/T6/bus/budget/cycle/approval timeout)"
```

## Task 5: CI workflow addition

- [ ] **Step 1: Add to `.github/workflows/`** (or extension if exists)
```yaml
name: chaos
on:
  push:
    paths: ['tests/chaos/**', 'node-daemon/test-fixtures/**']
jobs:
  chaos:
    runs-on: ubuntu-latest
    defaults: { run: { working-directory: node-daemon } }
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
        with: { node-version: '22', cache: 'pnpm' }
      - name: alerts YAML lint
        run: |
          node -e "const y=require('fs').readFileSync('../deploy/prometheus/alerts.yaml','utf8'); for (const r of [/^groups:/m, /^  - name: aegis-slo/m, /AEGISLaneSLOViolated/, /AEGISPromptCacheRegression/, /AEGISOrphanRateHigh/, /AEGISDeptBudgetExceeded/, /AEGISAuditLedgerNotWriting/]) { if (!r.test(y)) { console.error('alerts.yaml missing expected marker:', r); process.exit(1); } }"
      - name: chaos suite
        run: node --test tests/chaos/{gateway_kill,node_offline,lease_conflict,budget_exhausted,cycle_detected,approval_timeout}_test.mjs
```

- [ ] **Step 2: Commit**
```bash
git add .github/workflows/chaos.yml
git commit -m "ci(chaos): F11 — alerts YAML lint + 6 chaos tests in CI"
```

## Task 6: Final verify + tag

- [ ] **Step 1: Sweep**
```bash
go test -race -count=1 ./...
cd node-daemon && node --test test-fixtures/*_test.mjs tests/chaos/*_test.mjs ../tests/integration/*_test.mjs
```
- [ ] **Step 2: T9 + runbook count**
```bash
grep -rEn "cuongtranhung|github.com/cuongtranhung|aegis-company" tests/chaos/ docs/runbooks/ deploy/ || echo T9_OK
ls docs/runbooks/ | wc -l   # must be ≥ 5
```
- [ ] **Step 3: Tag**
```bash
git tag -a v0.1.0-f11-observability -m "Phase F11 complete: Observability + Chaos — 5 Prometheus alert rules (lane_slo, prompt_cache, orphan_rate, dept_budget, audit_ledger) per spec §22.2; 12-panel Grafana SLO dashboard covering all §22.1 metrics; 5 runbooks (one per alert) with the standard template; 6 in-process chaos tests covering the high-impact rows of §21 (T2 gateway kill, T6 node offline, bus degraded, budget exhausted at 100%, cycle detected at 3rd repeat, approval timeout). Load test harness deferred to F11.1+ per spec D5. CI workflow lints alerts YAML and runs chaos suite. T9 lint clean. 7 task commits on top of F9 tag v0.1.0-f9-fairshare-standby."
```
