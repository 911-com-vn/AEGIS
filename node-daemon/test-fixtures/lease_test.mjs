// node-daemon/test-fixtures/lease_test.mjs
// F8 lease CAS tests (Task 1). Run with: `node --test test-fixtures/lease_test.mjs`
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createLease, LeaseConflict } from '../lease.mjs';

test('CAS: first create wins, second raises LeaseConflict', async () => {
  const lease = createLease({ backend: 'memory' });
  await lease.acquire('ENG-1', { owner: 'nodeA', ttlMs: 60_000 });
  await assert.rejects(
    lease.acquire('ENG-1', { owner: 'nodeB', ttlMs: 60_000 }),
    (err) => err instanceof LeaseConflict,
  );
});

test('CAS: release + reacquire works', async () => {
  const lease = createLease({ backend: 'memory' });
  await lease.acquire('ENG-2', { owner: 'A', ttlMs: 60_000 });
  await lease.release('ENG-2');
  await lease.acquire('ENG-2', { owner: 'B', ttlMs: 60_000 });
});

test('CAS: concurrent attempts — exactly one wins', async () => {
  const lease = createLease({ backend: 'memory' });
  const attempts = await Promise.allSettled([
    lease.acquire('ENG-3', { owner: 'A', ttlMs: 60_000 }),
    lease.acquire('ENG-3', { owner: 'B', ttlMs: 60_000 }),
    lease.acquire('ENG-3', { owner: 'C', ttlMs: 60_000 }),
  ]);
  const ok = attempts.filter((a) => a.status === 'fulfilled').length;
  const bad = attempts.filter((a) => a.status === 'rejected').length;
  assert.equal(ok, 1, 'exactly one must win');
  assert.equal(bad, 2, 'the rest must conflict');
  for (const r of attempts) {
    if (r.status === 'rejected') assert.ok(r.reason instanceof LeaseConflict);
  }
});

test('CAS: TTL expiry allows reacquire', async () => {
  const lease = createLease({ backend: 'memory' });
  await lease.acquire('ENG-4', { owner: 'A', ttlMs: 5 });
  await new Promise((r) => setTimeout(r, 20));
  // After TTL the entry is treated as gone; second acquire succeeds.
  await lease.acquire('ENG-4', { owner: 'B', ttlMs: 60_000 });
});

test('LeaseConflict has key attribute', async () => {
  const lease = createLease({ backend: 'memory' });
  await lease.acquire('ENG-5', { owner: 'A', ttlMs: 60_000 });
  try {
    await lease.acquire('ENG-5', { owner: 'B', ttlMs: 60_000 });
    assert.fail('expected conflict');
  } catch (err) {
    assert.ok(err instanceof LeaseConflict);
    assert.equal(err.key, 'ENG-5');
  }
});
