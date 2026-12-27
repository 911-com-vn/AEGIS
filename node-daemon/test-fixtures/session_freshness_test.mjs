// node-daemon/test-fixtures/session_freshness_test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { createSessionFreshnessStore, evaluateSessionFreshness } from '../session_freshness.mjs';

test('evaluateSessionFreshness reuses matching fingerprint and reports safe drift categories', () => {
  const a = { fingerprint: 'fp1', categories: { env: 'e1', mcp: 'm1', runtime: 'r1' } };
  const b = { fingerprint: 'fp2', categories: { env: 'e2', mcp: 'm1', runtime: 'r2' } };

  assert.deepEqual(evaluateSessionFreshness(a, a), { reuse: true, driftCategories: [] });
  assert.deepEqual(evaluateSessionFreshness(a, b), { reuse: false, driftCategories: ['env', 'runtime'] });
});

test('createSessionFreshnessStore tracks per-session drift across turns', () => {
  const store = createSessionFreshnessStore();
  const fp1 = { fingerprint: 'aaa', categories: { mcp: 'v1' } };
  const fp2 = { fingerprint: 'bbb', categories: { mcp: 'v2' } };

  assert.equal(store.checkAndRecord('sess_1', fp1).reuse, true);
  assert.equal(store.checkAndRecord('sess_1', fp1).reuse, true);
  const drift = store.checkAndRecord('sess_1', fp2);
  assert.equal(drift.reuse, false);
  assert.deepEqual(drift.driftCategories, ['mcp']);
  // Subsequent turn with fp2 reuses again.
  assert.equal(store.checkAndRecord('sess_1', fp2).reuse, true);
});
