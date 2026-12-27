// node-daemon/test-fixtures/acp_lifecycle_test.mjs
// Unit tests for Paperclip Wave 1: 4-phase ACP run coordinator, 6-slot Resource
// Ledger, pure runtime-reuse decision, per-session staging lease, and allowlisted
// per-phase run-log events.

import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import {
  RUN_RESOURCE_SLOTS,
  createRunResourceLedger,
  decideRuntimeReuse,
  emitPhaseEvent,
  runACPLifecycle,
} from '../executors/acp_lifecycle.mjs';
import { createStagingLeaseManager } from '../staging_lease.mjs';

test('decideRuntimeReuse saves only on completed without unrevoked run token', () => {
  assert.equal(decideRuntimeReuse({ candidate: { id: 1 }, cause: 'completed', hasUnrevokedRunToken: false }), 'save');
  assert.equal(decideRuntimeReuse({ candidate: { id: 1 }, cause: 'completed', hasUnrevokedRunToken: true }), 'discard');
  assert.equal(decideRuntimeReuse({ candidate: { id: 1 }, cause: 'failed', hasUnrevokedRunToken: false }), 'discard');
  assert.equal(decideRuntimeReuse({ candidate: null, cause: 'completed', hasUnrevokedRunToken: false }), 'discard');
});

test('Resource Ledger settles all 6 slots in exact deterministic order even when earlier steps fail', async () => {
  assert.deepEqual([...RUN_RESOURCE_SLOTS], [
    'acp_runtime',
    'staged_runtime',
    'control_bridge',
    'agent_bridge',
    'managed_home',
    'staging_lease',
  ]);

  const order = [];
  const ledger = createRunResourceLedger();
  ledger.acquire('acp_runtime', {
    close: async () => { order.push('end_session'); throw new Error('boom-close'); },
  });
  ledger.acquire('staged_runtime', {
    cleanup: async () => { order.push('settle_reuse'); },
  });
  ledger.acquire('control_bridge', {
    close: async () => { order.push('stop_transport:control'); },
  });
  ledger.acquire('agent_bridge', {
    close: async () => { order.push('stop_transport:agent'); throw new Error('boom-bridge'); },
  });
  ledger.acquire('managed_home', {
    syncBack: async () => { order.push('sync_back'); },
  });
  ledger.acquire('staging_lease', {
    release: async () => { order.push('release_staging_lease'); },
  });

  const report = await ledger.settle({ cause: 'failed' });
  assert.equal(report.reuseDecision, 'discard');
  assert.equal(report.errors.length, 2);
  assert.equal(order[0], 'end_session');
  assert.equal(order[1], 'settle_reuse');
  assert.ok(order.slice(2, 4).includes('stop_transport:control'));
  assert.ok(order.slice(2, 4).includes('stop_transport:agent'));
  assert.equal(order[4], 'sync_back');
  assert.equal(order[5], 'release_staging_lease');

  // Idempotent second settle returns same report without re-running steps.
  const second = await ledger.settle({ cause: 'completed' });
  assert.strictEqual(second, report);
  assert.equal(order.length, 6);
});

test('Resource Ledger rejects unknown slots and post-settlement acquisition', async () => {
  const ledger = createRunResourceLedger();
  assert.throws(() => ledger.acquire('unknown_slot', {}), /unknown resource slot/);
  await ledger.settle();
  assert.throws(() => ledger.acquire('acp_runtime', {}), /after settlement/);
});

test('runACPLifecycle settles before result reproduction and releases staging_lease last', async () => {
  const trace = [];
  const phases = [];

  const result = await runACPLifecycle({
    acquireStagingLease: async () => {
      trace.push('acquire_lease');
      return { release: () => trace.push('release_lease') };
    },
    startup: async (ledger) => {
      trace.push('startup');
      ledger.acquire('acp_runtime', { close: () => trace.push('close_runtime') });
      ledger.acquire('staged_runtime', { cleanup: () => trace.push('cleanup_staged') });
      return { status: 'ready', context: { token: 'ok' } };
    },
    turn: async () => {
      trace.push('turn');
      return { ok: true, value: 42 };
    },
    reproduceResult: (outcome) => {
      trace.push('reproduce_result');
      return outcome.value;
    },
    onPhaseEvent: (ev) => phases.push(ev),
  });

  assert.equal(result, 42);
  assert.deepEqual(trace, [
    'acquire_lease',
    'startup',
    'turn',
    'close_runtime',
    'cleanup_staged',
    'reproduce_result',
    'release_lease',
  ]);
  assert.deepEqual(phases.map((p) => p.phase), ['startup', 'turn', 'settlement', 'staging_lease']);
  assert.ok(phases.every((p) => p.outcome === 'ok' && typeof p.duration_ms === 'number'));
});

test('emitPhaseEvent drops unknown phases and swallows callback errors', () => {
  const seen = [];
  emitPhaseEvent((e) => seen.push(e), { phase: 'startup', durationMs: 12.7, outcome: 'ok' });
  emitPhaseEvent((e) => seen.push(e), { phase: 'not_allowed', durationMs: 5, outcome: 'ok' });
  assert.equal(seen.length, 1);
  assert.deepEqual(seen[0], { phase: 'startup', duration_ms: 13, outcome: 'ok' });
  assert.doesNotThrow(() => emitPhaseEvent(() => { throw new Error('sink down'); }, { phase: 'turn', durationMs: 1, outcome: 'failed' }));
});

test('StagingLeaseManager serializes concurrent runs for the same session_id and cleans lockfiles', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-lease-test-'));
  try {
    const mgr = createStagingLeaseManager({ leaseDir: dir });
    const events = [];

    const first = mgr.withStagingLease('sess_abc', async () => {
      events.push('run1:start');
      assert.equal(mgr.isActive('sess_abc'), true);
      assert.equal(existsSync(join(dir, 'sess_abc.lease.json')), true);
      await new Promise((r) => setTimeout(r, 30));
      events.push('run1:end');
    }, { runId: 'run_1' });

    const second = mgr.withStagingLease('sess_abc', async () => {
      events.push('run2:start');
      events.push('run2:end');
    }, { runId: 'run_2' });

    // Different session runs concurrently without waiting.
    const other = mgr.withStagingLease('sess_xyz', async () => {
      events.push('other:ran');
    }, { runId: 'run_3' });

    await Promise.all([first, second, other]);
    assert.ok(events.indexOf('run1:end') < events.indexOf('run2:start'));
    assert.equal(mgr.activeCount(), 0);
    assert.equal(existsSync(join(dir, 'sess_abc.lease.json')), false);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
