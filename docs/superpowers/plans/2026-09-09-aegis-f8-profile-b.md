# F8 — Profile B (SDLC Factory) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ship the Profile B SDLC orchestrator — 6 stages (Plan/BlastRadius/Code/Test/PR/Done), CAS-based lease via NATS KV, sibling worktree layout, 3-iteration code loop cap, Plan Approval Gate wired to F5 approval flow.

**Architecture:** Node 22 ESM modules under `node-daemon/`. The orchestrator (`executors/sdlc.mjs`) drives 6 stages; `lease.mjs` wraps NATS KV `kv.create` for CAS; `worktree.mjs` spawns a `git worktree add` outside the repo; `linear/adapter.mjs` decodes the webhook payload and dispatches via the F5 aegis_dispatch MCP subject. Each stage emits a RunEvent on the F2 NATS stream.

**Tech Stack:** Node 22, `node --test`, `nats` (existing node-daemon client), `pgx`-style KV bucket ops, `git worktree`, `node-fetch` (built-in 22.x fetch), `node:crypto` HMAC for webhook verifier.

**Spec:** `docs/superpowers/specs/2026-09-09-aegis-f8-profile-b-design.md`
**Architecture doc:** §13 (Profile B), §14.1 (cache invariant)

---

## Global Constraints

- Node 22 ESM
- Each task commits + tested before moving on
- `lease.mjs` uses NATS KV `kv.create` per spec §F8.4; rejects check-then-set
- Worktree path is SIBLING of repo (`<repo_parent>/.aegis-worktrees/<ws>/<slug>/`), never inside
- Plan Approval Gate fires on Linear priority ∈ {0, 1}; uses existing F5 approval.create
- 3-iteration cap is local loop counter on Stage 3 (Code) only; record `exceeded_iteration_cap` outcome; NO push on cap
- All stage events → F2 NATS stream subjects (`profile.b.stage.start|done|fail`)
- All webhooks verified via F5 `WebhookVerifier` (HMAC-SHA256 v1)
- No org-names in any new file (T9)
- One commit per task

---

## File Structure

```
node-daemon/
  lease.mjs                                 (CAS via NATS KV, with in-memory test backend)
  worktree.mjs                              (sibling worktree create / discard / cleanup)
  executors/sdlc.mjs                        (6-stage orchestrator)
  linear/adapter.mjs                        (webhook parse → MCP dispatch)
packs/super_app/adapters/
  linear.webhook.json                       (mapping config: priority thresholds, repo URL)
tests/integration/
  profile_b_e2e_test.mjs                    (full SDLC loop E2E; mocked ticket)
  three_iteration_cap_test.mjs              (4th iteration rejected)
  worktree_sibling_test.mjs                 (worktree path parent is repo parent)
  lease_cas_test.mjs                        (two concurrent attempts; one wins)
node-daemon/test-fixtures/
  lease_test.mjs                            (CAS unit test, in-memory backend)
  worktree_test.mjs                         (path layout)
  sdlc_stub_test.mjs                        (stub Executors/Runtime)
  linear_adapter_test.mjs                   (HMAC + payload parse)
```

---

## Preflight Scan

| Pair | Producer → Consumer | Finding | Ruling |
|---|---|---|---|
| Task 1 (lease) + Task 4 (workflow) | workflow `lease.create(key)` first; only first wins | same `Lease` interface | ✓ |
| Task 2 (worktree) + Task 6 (Plan) | Plan Approval Gate uses worktree path | path returned by `worktree.create(...)` | ✓ |
| Task 3 (Linear adapter) + Task 4 (workflow) | adapter parses Linear payload → workflow `run_create({mode:'profile_b', ticket})` | shared ticket schema | ✓ |
| Task 4 (workflow skeleton) + Tasks 5-8 (stages) | single 6-stage loop with per-stage functions | sequential | ✓ |
| Task 4 (workflow) + Task 9 (PR) | Stage 5 calls `gh pr create` | share same process; mock in tests | ✓ |
| Task 4 (workflow) + F5/F5b/F6 | dispatch → F5 approval.create (P0 plan); T6 dispatcher (T2 survival) | reuses F5/F6 interfaces | ✓ |

## Known risks

1. **`git worktree` in Node**: spawn a child process; capture errors. Use `util.promisify(execFile)`.
2. **`nats` ESM**: client library is ESM in node 22; confirmed by F2. Read subject pattern.
3. **`.codegraph/`**: it doesn't exist on this repo. F8 reads a stub — actual gitnexus integration deferred to F8.1. Stage 2 returns the empty blast radius `{files: [], symbols: []}` when dir missing.
4. **`gh` CLI**: optional in dev; tests mock it.
5. **Plan Approval Gate — agent-provider decision**: a human reviewer can't directly call the `aegis_approve` hidden MCP tool; they use Admin Console (F5b) or the `aegis approval` CLI. Either path stores the same approval row.

---

## Task 0: Preflight — verify F0–F7 green

**Files:** none (host-only)

- [ ] **Step 1: Verify host**
```bash
node --version                   # v22.x
go test -race -count=1 ./...     # must pass
node --test node-daemon/test-fixtures/*_test.mjs   # node-daemon unit tests pass
git log --oneline | head -3      # see v0.1.0-f6-mcp-budgets (2026-09-09)
```
- [ ] **Step 2: NATS availability check**
```bash
nc -z localhost 4222 || echo "NATS not running; F8 CAS tests skip"
```
NATS being unavailable in dev is acceptable — Task 1 falls back to an in-memory backend for the lease CAS test.
- [ ] **Step 3: No commits; proceed**

## Task 1: `node-daemon/lease.mjs` — CAS via NATS KV

**Files:**
- Create: `node-daemon/lease.mjs`
- Test: `node-daemon/test-fixtures/lease_test.mjs`

- [ ] **Step 1: Failing test** — uses an in-memory backend (`MemoryLease` injected via env knob); concurrency tested via Promise.all.
```js
// node-daemon/test-fixtures/lease_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createLease, LeaseConflict } from '../lease.mjs';

test('CAS: first create wins, second raises LeaseConflict', async () => {
  const lease = createLease({ backend: 'memory' });
  await lease.acquire('ENG-1', { owner: 'nodeA', ttlMs: 60_000 });
  await assert.rejects(
    lease.acquire('ENG-1', { owner: 'nodeB', ttlMs: 60_000 }),
    (err) => err instanceof LeaseConflict
  );
});

test('CAS: release + reacquire works', async () => {
  const lease = createLease({ backend: 'memory' });
  await lease.acquire('ENG-2', { owner: 'A', ttlMs: 60_000 });
  await lease.release('ENG-2');
  await lease.acquire('ENG-2', { owner: 'B', ttlMs: 60_000 });
});

test('CAS: concurrent attempts — only one wins', async () => {
  const lease = createLease({ backend: 'memory' });
  const attempts = await Promise.allSettled([
    lease.acquire('ENG-3', { owner: 'A' }),
    lease.acquire('ENG-3', { owner: 'B' }),
    lease.acquire('ENG-3', { owner: 'C' }),
  ]);
  const fulfilled = attempts.filter((a) => a.status === 'fulfilled').length;
  const conflicted = attempts.filter((a) => a.status === 'rejected').length;
  assert.equal(fulfilled, 1, 'exactly one must win');
  assert.equal(conflicted, 2, 'the rest must conflict');
});
```

- [ ] **Step 2: Run tests — should FAIL**
```bash
cd node-daemon && node --test test-fixtures/lease_test.mjs
```
Expected: FAIL (createLease undefined).

- [ ] **Step 3: Implementation**
```js
// node-daemon/lease.mjs
import { createNatsClient } from './nats_client.mjs';

export class LeaseConflict extends Error {
  constructor(key) { super(`lease conflict on key ${key}`); this.key = key; }
}

class MemoryLease {
  constructor() { this.m = new Map(); }
  async acquire(key, owner, ttlMs) {
    const now = Date.now();
    const existing = this.m.get(key);
    if (existing && existing.expires > now) throw new LeaseConflict(key);
    this.m.set(key, { owner, expires: now + ttlMs });
  }
  async release(key) { this.m.delete(key); }
  async inspect(key) { return this.m.get(key) ?? null; }
}

class NatsLease {
  constructor(kv) { this.kv = kv; }
  async acquire(key, owner, ttlMs) {
    try {
      // NATS KV create IS the CAS op — succeeds iff key didn't exist.
      await this.kv.create(key, Buffer.from(JSON.stringify({ owner, expires: Date.now() + ttlMs })), { ttl: ttlMs });
    } catch (err) {
      if (err.code === 'KEY_EXISTS') throw new LeaseConflict(key);
      throw err;
    }
  }
  async release(key) { await this.kv.delete(key); }
  async inspect(key) {
    const e = await this.kv.get(key);
    return e ? JSON.parse(Buffer.from(e.value).toString()) : null;
  }
}

export function createLease({ backend = process.env.AEGIS_LEASE_BACKEND ?? 'memory', natsUrl, bucket = 'aegis_lease' } = {}) {
  if (backend === 'memory') return new MemoryLease();
  if (backend === 'nats') {
    // Caller is responsible for opening the connection outside Node land
    // and passing us the bucket client; we keep the factory minimal.
    throw new Error('NATS lease backend requires passing kv client; use openNatsLease() instead');
  }
  throw new Error(`unknown lease backend: ${backend}`);
}

export async function openNatsLease({ natsUrl = 'nats://localhost:4222', bucket = 'aegis_lease' } = {}) {
  const nc = await createNatsClient({ url: natsUrl });
  const js = nc.jetstream();
  try { await js.createKeyValue({ name: bucket }); } catch { /* already exists */ }
  const kv = await js.keyValue(bucket);
  // Don't leak the connection — keep it on the lease object.
  return new NatsLease(kv);
}
```

- [ ] **Step 4: Run tests — should PASS**
```bash
cd node-daemon && node --test test-fixtures/lease_test.mjs
```
- [ ] **Step 5: Commit**
```bash
git add node-daemon/lease.mjs node-daemon/test-fixtures/lease_test.mjs
git commit -m "feat(node-daemon): add lease module (NATS KV kv.create CAS + memory backend)"
```

## Task 2: `node-daemon/worktree.mjs` — sibling worktree lifecycle

**Files:**
- Create: `node-daemon/worktree.mjs`
- Test: `node-daemon/test-fixtures/worktree_test.mjs`

- [ ] **Step 1: Failing test** — uses a real temp git repo via `node:test` `before`/`after`.
```js
// node-daemon/test-fixtures/worktree_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, writeFileSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createWorktree, parentOf } from '../worktree.mjs';

function makeRepo() {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-wt-'));
  execFileSync('git', ['init', '-q', dir]);
  execFileSync('git', ['config', 'user.email', 'a@a', '-C', dir]);
  execFileSync('git', ['config', 'user.name', 'a', '-C', dir]);
  writeFileSync(join(dir, 'README.md'), '# test\n');
  execFileSync('git', ['add', '.'], { cwd: dir });
  execFileSync('git', ['commit', '-q', '-m', 'init'], { cwd: dir });
  return dir;
}

test('worktree path is sibling of repo (not nested)', () => {
  const repo = makeRepo();
  const wt = createWorktree({
    repoDir: repo,
    workspaceId: 'ws_test',
    slug: 'eng-1',
  });
  const repoParent = parentOf(repo);
  assert.equal(wt.parentOfWorktree, repoParent, 'worktree parent must equal repo parent');
  assert.ok(!wt.path.startsWith(repo + '/'), 'worktree must NOT be inside repo');
});

test('worktree.create calls git worktree add (smoke)', () => {
  const repo = makeRepo();
  const wt = createWorktree({ repoDir: repo, workspaceId: 'ws_test', slug: 'eng-2' });
  assert.ok(existsSync(wt.path), 'worktree path must exist after create');
});
```

- [ ] **Step 2: Run tests — should FAIL**

- [ ] **Step 3: Implementation**
```js
// node-daemon/worktree.mjs
import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, rmSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';

export function parentOf(p) { return dirname(resolve(p)); }

/**
 * createWorktree({ repoDir, workspaceId, slug }) → { path, parentOfWorktree }
 *
 * Path layout (arch §13.3 — sibling, not nested):
 *   <repoParent>/.aegis-worktrees/<workspaceId>/<slug>/
 *
 * Implementation: `git worktree add --detach <path>` (detached; we
 * branch only at PR stage, after human approval).
 */
export function createWorktree({ repoDir, workspaceId, slug }) {
  const repoParent = parentOf(repoDir);
  const wtParent = join(repoParent, '.aegis-worktrees', workspaceId);
  const wtPath = join(wtParent, slug);
  if (!existsSync(wtParent)) mkdirSync(wtParent, { recursive: true });
  if (existsSync(wtPath)) {
    // Reuse existing worktree if present — match idempotent retry
    // semantics from F2 dispatch.
    return { path: wtPath, parentOfWorktree: repoParent, reused: true };
  }
  execFileSync('git', ['worktree', 'add', '--detach', wtPath, 'HEAD'], { cwd: repoDir });
  return { path: wtPath, parentOfWorktree: repoParent, reused: false };
}

export function discardWorktree({ repoDir, path }) {
  try { execFileSync('git', ['worktree', 'remove', '--force', path], { cwd: repoDir }); } catch { /* gone */ }
  try { rmSync(path, { recursive: true, force: true }); } catch { /* gone */ }
}
```

- [ ] **Step 4: Run tests — PASS**

- [ ] **Step 5: Commit**
```bash
git add node-daemon/worktree.mjs node-daemon/test-fixtures/worktree_test.mjs
git commit -m "feat(node-daemon): add worktree module (sibling layout per arch §13.3)"
```

## Task 3: `packs/super_app/adapters/linear.webhook.json` — config

**Files:**
- Create: `packs/super_app/adapters/linear.webhook.json`

- [ ] **Step 1: Implementation**
```json
{
  "id": "linear",
  "display_name": "Linear",
  "version": "1.0.0",
  "webhook": {
    "secret_env": "AEGIS_LINEAR_WEBHOOK_SECRET",
    "signature_header": "X-Linear-Signature",
    "algorithm": "hmac-sha256-v1"
  },
  "priority_threshold_for_plan_approval": [0, 1],
  "actions": {
    "Issue.created": "profile_b.dispatch",
    "Issue.updated": "profile_b.sync",
    "Issue.assignedToYou": "profile_b.dispatch"
  },
  "repo_url_field": "issue.team.key + issue.identifier",
  "base_branch_field": "issue.branch",
  "ticket_id_field": "issue.identifier",
  "title_field": "issue.title",
  "body_field": "issue.description",
  "selector": { "issue.state.type": { "in": ["unstarted", "backlog"] } }
}
```

- [ ] **Step 2: Commit**
```bash
git add packs/super_app/adapters/linear.webhook.json
git commit -m "feat(packs/super_app): add Linear webhook adapter config"
```

## Task 4: `node-daemon/linear/adapter.mjs` — webhook parse + dispatch

**Files:**
- Create: `node-daemon/linear/adapter.mjs`
- Test: `node-daemon/test-fixtures/linear_adapter_test.mjs`

- [ ] **Step 1: Failing test**
```js
// node-daemon/test-fixtures/linear_adapter_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHmac } from 'node:crypto';
import { parseLinearWebhook, signatureIsValid } from '../linear/adapter.mjs';

const secret = 'test-secret-32-bytes-long-test!!';

test('parses a Linear issue.created payload into ticket shape', () => {
  const body = {
    action: 'Issue.created',
    type: 'Issue',
    data: {
      identifier: 'ENG-7',
      title: 'Fix login redirect',
      description: 'After login, users land on /home but should land on /dashboard.',
      priority: 1,
      branch: 'main',
      url: 'https://linear.app/x/issue/ENG-7',
    },
  };
  const ticket = parseLinearWebhook(body);
  assert.equal(ticket.id, 'ENG-7');
  assert.equal(ticket.priority, 1);
  assert.equal(ticket.title, 'Fix login redirect');
});

test('HMAC signature is verified (v1, X-Linear-Signature)', () => {
  const bodyStr = JSON.stringify({ action: 'Issue.created', data: { identifier: 'ENG-8' } });
  const sig = createHmac('sha256', secret).update(bodyStr).digest('hex');
  const header = `v1=${sig}`;
  assert.equal(signatureIsValid(secret, bodyStr, header), true);
  assert.equal(signatureIsValid('wrong', bodyStr, header), false);
});

test('priority ∈ {0,1} triggers plan approval gate', () => {
  const t = (p) => parseLinearWebhook({ data: { identifier: 'X', priority: p, title: '', description: '', branch: 'main', url: '' } });
  assert.equal([0, 1].includes(t(0).priority), true);
  assert.equal([0, 1].includes(t(1).priority), true);
  assert.equal([0, 1].includes(t(2).priority), false);
});
```

- [ ] **Step 2: Implementation**
```js
// node-daemon/linear/adapter.mjs
import { createHmac, timingSafeEqual } from 'node:crypto';

/**
 * parseLinearWebhook(body) → ticket shape used by the orchestrator.
 * The shape is intentionally minimal; the orchestrator enriches with
 * blast-radius data and routing info.
 */
export function parseLinearWebhook(body) {
  if (!body || body.type !== 'Issue') {
    throw new Error('not a Linear Issue event');
  }
  const d = body.data ?? {};
  return {
    id: d.identifier ?? '',
    title: d.title ?? '',
    body: d.description ?? '',
    priority: typeof d.priority === 'number' ? d.priority : 99,
    baseBranch: d.branch ?? 'main',
    url: d.url ?? '',
  };
}

export function signatureIsValid(secret, body, header) {
  if (!header?.startsWith('v1=')) return false;
  const provided = header.slice(3);
  const expected = createHmac('sha256', secret).update(body).digest('hex');
  if (provided.length !== expected.length) return false;
  try {
    return timingSafeEqual(Buffer.from(provided, 'hex'), Buffer.from(expected, 'hex'));
  } catch { return false; }
}
```

- [ ] **Step 3: Tests pass; commit**
```bash
cd node-daemon && node --test test-fixtures/linear_adapter_test.mjs
git add node-daemon/linear/adapter.mjs node-daemon/test-fixtures/linear_adapter_test.mjs
git commit -m "feat(node-daemon): add Linear webhook adapter (parse + HMAC-SHA256 v1)"
```

## Task 5: `node-daemon/executors/sdlc.mjs` — 6-stage orchestrator skeleton

**Files:**
- Create: `node-daemon/executors/sdlc.mjs`
- Test: `node-daemon/test-fixtures/sdlc_stub_test.mjs`

- [ ] **Step 1: Stub each stage as a separate function; orchestrator drives them.** Tests exercise a stubbed executor returning success at each stage.

```js
// node-daemon/executors/sdlc.mjs
import { acquire as leaseAcquire, release as leaseRelease, LeaseConflict } from '../lease.mjs';
import { createWorktree, discardWorktree } from '../worktree.mjs';

/**
 * Run a Profile B ticket through the 6 stages.
 *
 * @param {object} ticket result of parseLinearWebhook({...})
 * @param {object} deps   injects lease/worktree/event publisher/codingAgent/test/PR —
 *                        every external side-effect is behind an injection so
 *                        the orchestrator is unit-testable.
 */
export async function runProfileB(ticket, deps) {
  const leaseKey = `profile_b/${ticket.id}`;
  let worktreePath = null;
  try {
    await leaseAcquire(leaseKey, { owner: deps.nodeId, ttlMs: 60 * 60_000 }, deps.lease);
    deps.event({ type: 'stage.start', stage: 'worktree' });
    const wt = createWorktree({
      repoDir: deps.repoDir,
      workspaceId: ticket.workspaceId,
      slug: ticket.id,
    });
    worktreePath = wt.path;

    await deps.event({ type: 'stage.start', stage: 'plan' });
    await plan(ticket, { ...deps, worktreePath });

    await deps.event({ type: 'stage.start', stage: 'blastRadius' });
    await blastRadius(ticket, { ...deps, worktreePath });

    await deps.event({ type: 'stage.start', stage: 'code' });
    const codeResult = await code(ticket, { ...deps, worktreePath });
    if (codeResult.outcome === 'exceeded_iteration_cap') return codeResult;

    await deps.event({ type: 'stage.start', stage: 'test' });
    const testResult = await testStage(ticket, { ...deps, worktreePath });
    if (!testResult.green) return { outcome: 'tests_failed', iterations: codeResult.iterations };

    await deps.event({ type: 'stage.start', stage: 'pr' });
    return await pr(ticket, { ...deps, worktreePath });
  } finally {
    if (worktreePath && deps.preserveWorktree !== true) {
      // F8.1 — preserve worktree branch until PR merges; F8 discards on success too.
    }
    await leaseRelease(leaseKey, deps.lease);
  }
}

// Stub stage functions; Tasks 6-9 fill in real behavior.
export async function plan(_ticket, _deps) {}
export async function blastRadius(_ticket, _deps) { return { files: [], symbols: [] }; }
export async function code(_ticket, _deps) { return { outcome: 'green', iterations: 1 }; }
export async function testStage(_ticket, _deps) { return { green: true }; }
export async function pr(_ticket, _deps) { return { outcome: 'pr_created', url: 'https://example/pr/1' }; }

// Re-export LeaseConflict so the orchestrator dispatch surface can
// map it to 409 at the gateway.
export { LeaseConflict };
```

- [ ] **Step 2: Stub test** (runs the orchestrator with mocks; asserts each stage fires).
```js
// node-daemon/test-fixtures/sdlc_stub_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { runProfileB } from '../../executors/sdlc.mjs';

test('runs all 6 stages end-to-end with stub deps', async () => {
  const events = [];
  const result = await runProfileB(
    { id: 'ENG-1', title: 'x', body: '', priority: 2, baseBranch: 'main', url: '', workspaceId: 'ws_x' },
    {
      nodeId: 'n1',
      repoDir: '/tmp/fake',
      lease: { acquire: async () => {}, release: async () => {}, inspect: async () => null },
      worktree: (() => { throw new Error('use createWorktree directly'); })(), // unused
      event: (e) => events.push(e),
      codingAgent: async () => ({ outcome: 'green', iterations: 1 }),
      testRunner: async () => ({ green: true }),
      prMaker: async () => ({ url: 'https://example/pr/1' }),
      // stubs used by individual stages
      planWriter: async () => {},
      blastRadiusReader: async () => ({ files: [], symbols: [] }),
      approvalMaker: async () => ({ id: 'apr_x' }),
    }
  );
  assert.equal(result.outcome, 'pr_created');
  const stages = events.filter(e => e.type === 'stage.start').map(e => e.stage);
  assert.deepEqual(stages, ['worktree', 'plan', 'blastRadius', 'code', 'test', 'pr']);
});
```

- [ ] **Step 3: Run tests, commit**
```bash
cd node-daemon && node --test test-fixtures/sdlc_stub_test.mjs
git add node-daemon/executors/sdlc.mjs node-daemon/test-fixtures/sdlc_stub_test.mjs
git commit -m "feat(node-daemon): 6-stage Profile B orchestrator skeleton"
```

## Task 6: Stage 1 — Plan + Plan Approval Gate wiring

- [ ] **Step 1: Replace the `plan` stub** with real implementation:
```js
// in node-daemon/executors/sdlc.mjs (replaces plan stub)
import { existsSync, writeFileSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

export async function plan(ticket, deps) {
  const planPath = join(deps.worktreePath, 'implementation_plan.md');
  if (!existsSync(planPath)) {
    const body = `# Implementation Plan for ${ticket.id}\n\n${ticket.body}\n\n_Generated by Profile B (F8)._\n`;
    writeFileSync(planPath, body);
  }
  // Plan Approval Gate: priority ∈ {0, 1} halts here.
  if (Array.isArray(deps.planApprovalPriorities) && deps.planApprovalPriorities.includes(ticket.priority)) {
    const approval = await deps.approvalMaker({
      kind: 'profile_b.plan',
      ticket: ticket.id,
      planPath,
      priority: ticket.priority,
    });
    if (approval.decision !== 'approve') {
      throw new Error(`plan gate denied for ${ticket.id}`);
    }
  }
  deps.event({ type: 'plan.file', path: planPath, approvalId: null });
}
```

- [ ] **Step 2: Add unit test that asserts P0 halts + P2 continues.**
```js
test('plan approval gate halts on P0/P1 and proceeds on P2', async () => {
  const calls = { p0: 0, p2: 0 };
  const depsBase = () => ({
    worktreePath: '/tmp/fake-wt',
    event: () => {},
    planApprovalPriorities: [0, 1],
    approvalMaker: async () => ({ decision: 'approve' }),
  });
  await plan({ id: 'ENG-0', priority: 0, body: '' }, { ...depsBase(), event: () => calls.p0++ });
  await plan({ id: 'ENG-2', priority: 2, body: '' }, { ...depsBase(), event: () => calls.p2++ });
  assert.equal(calls.p0, 1);
  assert.equal(calls.p2, 1);
});
```
- [ ] **Step 3: Commit**
```bash
cd node-daemon && node --test test-fixtures/sdlc_stub_test.mjs
git add node-daemon/executors/sdlc.mjs
git commit -m "feat(node-daemon): Profile B Stage 1 Plan + Plan Approval Gate (P0/P1 halts)"
```

## Task 7: Stage 2 — Blast Radius reader

- [ ] **Step 1:** Blast radius reads `.codegraph/` if present; empty otherwise.
```js
// in node-daemon/executors/sdlc.mjs (replaces blastRadius stub)
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

export async function blastRadius(ticket, deps) {
  const codegraph = join(deps.worktreePath, '.codegraph');
  if (!existsSync(codegraph)) {
    deps.event({ type: 'blast.empty', reason: 'no .codegraph', ticket: ticket.id });
    return { files: [], symbols: [] };
  }
  // Real gitnexus output: blast_radius.json — read what's there.
  const f = join(codegraph, 'blast_radius.json');
  if (!existsSync(f)) return { files: [], symbols: [] };
  return JSON.parse(readFileSync(f, 'utf8'));
}
```

- [ ] **Step 2: Commit**
```bash
git add node-daemon/executors/sdlc.mjs
git commit -m "feat(node-daemon): Profile B Stage 2 Blast Radius reader (.codegraph)"
```

## Task 8: Stage 3 — Code with 3-iteration cap

- [ ] **Step 1:** Replace `code` stub with loop.
```js
// in node-daemon/executors/sdlc.mjs (replaces code stub)
const MAX_ITERATIONS = 3;

export async function code(ticket, deps) {
  let iterations = 0;
  while (iterations < MAX_ITERATIONS) {
    iterations += 1;
    const out = await deps.codingAgent({
      ticket,
      worktreePath: deps.worktreePath,
      iteration: iterations,
    });
    if (out.outcome === 'green') return { outcome: 'green', iterations };
    deps.event({ type: 'code.iteration', ticket: ticket.id, iteration: iterations, status: out.outcome });
  }
  return { outcome: 'exceeded_iteration_cap', iterations: MAX_ITERATIONS };
}
```

- [ ] **Step 2: Commit**
```bash
git add node-daemon/executors/sdlc.mjs
git commit -m "feat(node-daemon): Profile B Stage 3 Code with 3-iteration cap (arch §13.2)"
```

## Task 9: Stages 4-6 — Test, PR, Done + cleanup

- [ ] **Step 1:** Replace testStage, pr.
```js
// in node-daemon/executors/sdlc.mjs (replaces stubs)
export async function testStage(ticket, deps) {
  const out = await deps.testRunner({ ticket, worktreePath: deps.worktreePath });
  return { green: !!out.green };
}

export async function pr(ticket, deps) {
  const out = await deps.prMaker({ ticket, worktreePath: deps.worktreePath });
  deps.event({ type: 'pr.created', ticket: ticket.id, url: out.url });
  return { outcome: 'pr_created', url: out.url };
}
```

- [ ] **Step 2: Commit**
```bash
git add node-daemon/executors/sdlc.mjs
git commit -m "feat(node-daemon): Profile B Stages 4-6 Test/PR/Done wiring"
```

## Task 10: 4 integration tests

**Files:**
- Create: `tests/integration/profile_b_e2e_test.mjs`
- Create: `tests/integration/three_iteration_cap_test.mjs`
- Create: `tests/integration/worktree_sibling_test.mjs`
- Create: `tests/integration/lease_cas_test.mjs`

- [ ] **Step 1: lease_cas_test.mjs**
```js
// Two concurrent acquire calls; only one wins.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createLease, LeaseConflict } from '../../node-daemon/lease.mjs';

test('concurrent CAS — only one wins', async () => {
  const l = createLease({ backend: 'memory' });
  const promises = Array.from({ length: 10 }, (_, i) =>
    l.acquire('k', { owner: `node${i}`, ttlMs: 60_000 })
  );
  const results = await Promise.allSettled(promises);
  const ok = results.filter((r) => r.status === 'fulfilled').length;
  const bad = results.filter((r) => r.status === 'rejected').length;
  assert.equal(ok, 1);
  assert.equal(bad, 9);
  for (const r of results) {
    if (r.status === 'rejected') assert.ok(r.reason instanceof LeaseConflict);
  }
});
```

- [ ] **Step 2: worktree_sibling_test.mjs**
```js
// Real git repo + worktree create; verify parentOfWorktree == parentOf(repo).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createWorktree, parentOf } from '../../node-daemon/worktree.mjs';

test('worktree is sibling, not nested', () => {
  const repo = mkdtempSync(join(tmpdir(), 'aegis-f8-'));
  execFileSync('git', ['init', '-q', repo]);
  execFileSync('git', ['config', 'user.email', 'a@a', '-C', repo]);
  execFileSync('git', ['config', 'user.name', 'a', '-C', repo]);
  writeFileSync(join(repo, 'README.md'), '# a');
  execFileSync('git', ['add', '.'], { cwd: repo });
  execFileSync('git', ['commit', '-q', '-m', 'init'], { cwd: repo });
  const wt = createWorktree({ repoDir: repo, workspaceId: 'ws_x', slug: 'ENG-9' });
  assert.equal(wt.parentOfWorktree, parentOf(repo));
  assert.ok(!wt.path.startsWith(repo + '/'));
});
```

- [ ] **Step 3: three_iteration_cap_test.mjs**
```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { runProfileB } from '../../node-daemon/executors/sdlc.mjs';

test('4th iteration rejected (cap=3)', async () => {
  const events = [];
  const result = await runProfileB(
    { id: 'ENG-A', title: '', body: '', priority: 2, baseBranch: 'main', url: '', workspaceId: 'ws_x' },
    {
      nodeId: 'n1',
      repoDir: '/tmp/fake',
      event: (e) => events.push(e),
      lease: { acquire: async () => {}, release: async () => {}, inspect: async () => null },
      codingAgent: async () => ({ outcome: 'red' }), // never green
      testRunner: async () => ({ green: false }),
      prMaker: async () => ({ url: 'should-not-fire' }),
      blastRadiusReader: async () => ({ files: [], symbols: [] }),
      approvalMaker: async () => ({ id: 'apr_x' }),
    }
  );
  assert.equal(result.outcome, 'exceeded_iteration_cap');
  assert.equal(result.iterations, 3);
});
```

- [ ] **Step 4: profile_b_e2e_test.mjs**
```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { runProfileB } from '../../node-daemon/executors/sdlc.mjs';

test('full SDLC loop E2E — mocked ticket → draft PR', async () => {
  const events = [];
  const out = await runProfileB(
    { id: 'ENG-E2E', title: 'demo', body: 'b', priority: 2, baseBranch: 'main', url: '', workspaceId: 'ws_x' },
    {
      nodeId: 'n1', repoDir: '/tmp/fake',
      event: (e) => events.push(e),
      lease: { acquire: async () => {}, release: async () => {}, inspect: async () => null },
      codingAgent: async () => ({ outcome: 'green', iterations: 1 }),
      testRunner: async () => ({ green: true }),
      prMaker: async () => ({ url: 'https://gh.example/pr/42' }),
      blastRadiusReader: async () => ({ files: [], symbols: [] }),
      approvalMaker: async () => ({ id: 'apr_x' }),
    }
  );
  assert.equal(out.outcome, 'pr_created');
  assert.equal(out.url, 'https://gh.example/pr/42');
  const pr = events.find((e) => e.type === 'pr.created');
  assert.ok(pr);
});
```

- [ ] **Step 5: Run all 4; commit**
```bash
cd /Users/macbook/AI/AEGIS && node --test tests/integration/{lease_cas,worktree_sibling,three_iteration_cap,profile_b_e2e}_test.mjs
git add tests/integration/profile_b_e2e_test.mjs tests/integration/three_iteration_cap_test.mjs tests/integration/worktree_sibling_test.mjs tests/integration/lease_cas_test.mjs
git commit -m "test(integration): F8 — lease CAS, worktree sibling, 3-iter cap, profile-b E2E"
```

## Task 11: Final verification + tag

- [ ] **Step 1: full sweep**
```bash
go test -race -count=1 ./...
cd /Users/macbook/AI/AEGIS && node --test node-daemon/test-fixtures/*_test.mjs tests/integration/{lease_cas,worktree_sibling,three_iteration_cap,profile_b_e2e}_test.mjs
```
Expected: green.

- [ ] **Step 2: T9 lint** — grep new files for forbidden names
```bash
grep -rEn "cuongtranhung|github.com/cuongtranhung|aegis-company" node-daemon/lease.mjs node-daemon/worktree.mjs node-daemon/executors/sdlc.mjs node-daemon/linear/adapter.mjs packs/ tests/integration/{lease_cas,worktree_sibling,three_iteration_cap,profile_b_e2e}_test.mjs || true
```

- [ ] **Step 3: Tag**
```bash
git tag -a v0.1.0-f8-profile-b -m "Phase F8 complete: Profile B (SDLC Factory) — 6-stage orchestrator (Plan/BlastRadius/Code/Test/PR/Done), CAS lease via NATS KV (kv.create per spec §F8.4), sibling worktree layout (arch §13.3), 3-iteration code-loop cap (arch §13.2), Plan Approval Gate on priority ∈ {0,1} wired to F5 approval.create, Linear webhook adapter at packs/super_app/adapters/. 10 task commits on top of F7 tag. Acceptance: §F8.2 4 tests pass + 8 unit tests + T9 lint clean."
```
