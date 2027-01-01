// node-daemon/executors/acp_pool_test.mjs — Unit tests for Warm Idle-Evict ACP
// Process Pool (isolation, reuse guard, LRU, RSS retire, TTL, pressure eviction).
import test from 'node:test';
import assert from 'node:assert/strict';

import {
  buildAcpPoolKey,
  createAcpProcessPool,
  parseAcpPoolConfig,
} from './acp_pool.mjs';

test('buildAcpPoolKey requires both workspaceId and sessionId and isolates dimensions', () => {
  assert.equal(buildAcpPoolKey({ workspaceId: 'ws_1' }), '');
  assert.equal(buildAcpPoolKey({ sessionId: 'ses_1' }), '');

  const k1 = buildAcpPoolKey({ workspaceId: 'ws_1', sessionId: 'ses_1', preset: 'claude', model: 'sonnet', toolProfile: 'write' });
  const k2 = buildAcpPoolKey({ workspaceId: 'ws_2', sessionId: 'ses_1', preset: 'claude', model: 'sonnet', toolProfile: 'write' });
  const k3 = buildAcpPoolKey({ workspaceId: 'ws_1', sessionId: 'ses_1', preset: 'claude', model: 'sonnet', toolProfile: 'readonly' });
  assert.ok(k1.length === 32);
  assert.notEqual(k1, k2);
  assert.notEqual(k1, k3);
});

test('parseAcpPoolConfig defaults to disabled (0) and clamps values safely', () => {
  assert.equal(parseAcpPoolConfig({}).maxIdle, 0);
  const cfg = parseAcpPoolConfig({
    AEGIS_ACP_POOL_MAX_IDLE: '6',
    AEGIS_ACP_POOL_IDLE_TTL_MS: '60000',
    AEGIS_ACP_MAX_RSS_MB: '600',
  });
  assert.deepEqual(cfg, { maxIdle: 6, idleTtlMs: 60000, maxRssMb: 600 });
});

test('createAcpProcessPool enforces decideRuntimeReuse, RSS retire, LRU, and pressure eviction', () => {
  const destroyed = [];
  const pool = createAcpProcessPool({
    maxIdle: 2,
    idleTtlMs: 60_000,
    maxRssMb: 512,
    pressureRamPct: 75,
    destroy: (h) => destroyed.push(h.id),
    readRssMb: (pid) => (pid === 999 ? 700 : 120),
  });

  // Unrevoked run token -> MUST NOT pool
  const denied = pool.checkin('k1', { id: 'h_tok' }, { pid: 100, cause: 'completed', hasUnrevokedRunToken: true });
  assert.equal(denied.saved, false);
  assert.equal(denied.reason, 'reuse_denied');
  assert.deepEqual(destroyed, ['h_tok']);

  // Bloated RSS (700 MiB > 512 MiB) -> MUST retire
  const rssOut = pool.checkin('k1', { id: 'h_rss' }, { pid: 999, cause: 'completed', hasUnrevokedRunToken: false });
  assert.equal(rssOut.saved, false);
  assert.ok(rssOut.reason.startsWith('rss_retire:'));
  assert.equal(pool.stats().rssRetires, 1);

  // Save 2 clean runtimes -> checkout hit on k1
  assert.equal(pool.checkin('k1', { id: 'h1' }, { pid: 101, cause: 'completed', hasUnrevokedRunToken: false }).saved, true);
  assert.equal(pool.checkin('k2', { id: 'h2' }, { pid: 102, cause: 'completed', hasUnrevokedRunToken: false }).saved, true);
  // 3rd checkin evicts oldest LRU (k1)
  assert.equal(pool.checkin('k3', { id: 'h3' }, { pid: 103, cause: 'completed', hasUnrevokedRunToken: false }).saved, true);
  assert.ok(destroyed.includes('h1'));
  assert.equal(pool.checkout('k1'), null);
  assert.equal(pool.checkout('k2')?.id, 'h2');

  // Host RAM pressure >= 75% evicts remaining idle (k3)
  assert.equal(pool.evictUnderPressure(78), 1);
  assert.ok(destroyed.includes('h3'));
  assert.equal(pool.stats().idleCount, 0);
  pool.closeAll();
});

test('createAcpProcessPool auto-evicts entries after idleTtlMs', async () => {
  const destroyed = [];
  const pool = createAcpProcessPool({
    maxIdle: 2,
    idleTtlMs: 30,
    destroy: (h) => destroyed.push(h.id),
  });
  pool.checkin('k_ttl', { id: 'h_ttl' }, { cause: 'completed', hasUnrevokedRunToken: false });
  assert.equal(pool.stats().idleCount, 1);
  await new Promise((r) => setTimeout(r, 70));
  assert.equal(pool.stats().idleCount, 0);
  assert.equal(pool.stats().ttlEvictions, 1);
  assert.deepEqual(destroyed, ['h_ttl']);
});
