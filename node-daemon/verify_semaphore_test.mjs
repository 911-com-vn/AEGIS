// node-daemon/verify_semaphore_test.mjs — Unit tests for Dual-Lane Verify
// Semaphore (FIFO, cap, AbortSignal cancel) & profile-tiered container sizing.
import test from 'node:test';
import assert from 'node:assert/strict';

import { createVerifySemaphore, parseVerifyMaxConcurrency } from './verify_semaphore.mjs';
import { buildAgentRunArgs, resolveAgentResourceFlags } from './container.mjs';

test('parseVerifyMaxConcurrency clamps safely and defaults to 0', () => {
  assert.equal(parseVerifyMaxConcurrency({}), 0);
  assert.equal(parseVerifyMaxConcurrency({ AEGIS_VERIFY_MAX_CONCURRENCY: '-1' }), 0);
  assert.equal(parseVerifyMaxConcurrency({ AEGIS_VERIFY_MAX_CONCURRENCY: '2' }), 2);
  assert.equal(parseVerifyMaxConcurrency({ AEGIS_VERIFY_MAX_CONCURRENCY: '99' }), 16);
});

test('createVerifySemaphore enforces cap=2 in FIFO order and tracks queue wait', async () => {
  const sem = createVerifySemaphore({ maxConcurrency: 2 });
  let peakActive = 0;
  let currentActive = 0;
  const order = [];

  const runTask = async (id, holdMs) => {
    const slot = await sem.acquire();
    order.push(`start:${id}`);
    currentActive += 1;
    if (currentActive > peakActive) peakActive = currentActive;
    try {
      await new Promise((r) => setTimeout(r, holdMs));
      return slot.waitedMs;
    } finally {
      currentActive -= 1;
      slot.release();
      // Double release must be a safe no-op
      slot.release();
    }
  };

  const waits = await Promise.all([
    runTask(1, 30),
    runTask(2, 30),
    runTask(3, 15),
    runTask(4, 15),
  ]);

  assert.equal(peakActive, 2, `peakActive=${peakActive} exceeded cap=2`);
  assert.equal(sem.stats().active, 0);
  assert.equal(sem.stats().queued, 0);
  assert.deepEqual(order.slice(0, 4), ['start:1', 'start:2', 'start:3', 'start:4']);
  assert.equal(waits[0], 0);
  assert.equal(waits[1], 0);
  assert.ok(waits[2] >= 15, `expected task 3 to wait, got ${waits[2]}ms`);
});

test('createVerifySemaphore removes cancelled waiter immediately via AbortSignal', async () => {
  const sem = createVerifySemaphore({ maxConcurrency: 1 });
  const holder = await sem.acquire();

  const ac = new AbortController();
  const cancelledPromise = sem.acquire({ signal: ac.signal });
  const nextPromise = sem.acquire();

  assert.equal(sem.stats().queued, 2);
  ac.abort();
  await assert.rejects(cancelledPromise, /verify_queue_cancelled/);
  assert.equal(sem.stats().queued, 1);

  holder.release();
  const nextSlot = await nextPromise;
  assert.equal(sem.stats().active, 1);
  nextSlot.release();
  assert.equal(sem.stats().active, 0);
});

test('resolveAgentResourceFlags & buildAgentRunArgs tier readonly vs write profiles', () => {
  const ro = resolveAgentResourceFlags('readonly', {});
  assert.ok(ro.includes('--cpus=1.5'));
  assert.ok(ro.includes('--memory=1536m'));
  assert.ok(ro.includes('--memory-swap=1536m'));
  assert.ok(ro.includes('--pids-limit=256'));
  assert.ok(!ro.some((f) => f.includes('/var/tmp')), 'readonly must not allocate 3g /var/tmp compiler tmpfs');

  const wr = resolveAgentResourceFlags('write', {});
  assert.ok(wr.includes('--cpus=3.5'));
  assert.ok(wr.includes('--memory=6g'));
  assert.ok(wr.includes('--pids-limit=512'));
  assert.ok(wr.includes('--tmpfs=/var/tmp:rw,exec,nosuid,size=3g'));

  const argsRo = buildAgentRunArgs({
    name: 'c-ro', image: 'img', workspaceMount: '/w:/w', agentSessionsMount: '/s:/s', toolProfile: 'readonly',
  });
  assert.ok(argsRo.includes('--memory=1536m'));
});
