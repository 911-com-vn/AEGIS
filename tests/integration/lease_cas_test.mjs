// tests/integration/lease_cas_test.mjs — F8 Task 10.1
// Real Node-level integration test of the F8 lease CAS primitive.
//
// Run: `node --test tests/integration/lease_cas_test.mjs`

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createLease, LeaseConflict } from '../../node-daemon/lease.mjs';

test('10 concurrent acquires on the same key — exactly one wins', async () => {
  const lease = createLease({ backend: 'memory' });
  const promises = Array.from({ length: 10 }, (_, i) =>
    lease.acquire('profile_b/ENG-1', { owner: `node${i}`, ttlMs: 60_000 })
  );
  const results = await Promise.allSettled(promises);
  const ok = results.filter((r) => r.status === 'fulfilled').length;
  const bad = results.filter((r) => r.status === 'rejected').length;
  assert.equal(ok, 1, 'exactly one must win');
  assert.equal(bad, 9);
  for (const r of results) {
    if (r.status === 'rejected') {
      assert.ok(r.reason instanceof LeaseConflict, 'rejections are LeaseConflict');
      assert.equal(r.reason.key, 'profile_b/ENG-1');
    }
  }
});

test('release + reacquire cycle', async () => {
  const lease = createLease({ backend: 'memory' });
  await lease.acquire('profile_b/ENG-2', { owner: 'A', ttlMs: 60_000 });
  await lease.release('profile_b/ENG-2');
  await lease.acquire('profile_b/ENG-2', { owner: 'B', ttlMs: 60_000 });
  const ins = await lease.inspect('profile_b/ENG-2');
  assert.ok(ins);
  // The acquire() signature is (key, {owner, ttlMs}); we store
  // {owner, expires} so ins.owner is the literal owner string.
  assert.equal(ins.owner, 'B');
});
