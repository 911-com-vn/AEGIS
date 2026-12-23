// node-daemon/test-fixtures/compaction_test.mjs — F17-Δ4 #9 tests
import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  createCacheExpiryCompactor,
  shouldPrepareCompaction,
} from '../compaction.mjs';

test('shouldPrepareCompaction triggers between 65% and 100% of compactAtTokens', () => {
  assert.equal(shouldPrepareCompaction({ usedTokens: 64_999, compactAtTokens: 100_000 }), false);
  assert.equal(shouldPrepareCompaction({ usedTokens: 65_000, compactAtTokens: 100_000 }), true);
  assert.equal(shouldPrepareCompaction({ usedTokens: 99_999, compactAtTokens: 100_000 }), true);
  assert.equal(shouldPrepareCompaction({ usedTokens: 100_000, compactAtTokens: 100_000 }), false);
});

test('createCacheExpiryCompactor fires near TTL only for large sessions and respects cancel', async () => {
  const fired = [];
  let tokens = 120_000;
  const c = createCacheExpiryCompactor({
    usedTokens: () => tokens,
    onCompact: (id) => fired.push(id),
    minTtlMs: 60 * 60_000,
    delayMsOverride: 15,
  });

  // Short TTL ignored.
  assert.equal(c.idle('s_short', 5 * 60_000), false);
  assert.equal(c.size(), 0);

  // Large session fires.
  assert.equal(c.idle('s_big', 60 * 60_000), true);
  // Cancelled session does not fire.
  assert.equal(c.idle('s_cancel', 60 * 60_000), true);
  assert.equal(c.cancel('s_cancel'), true);

  await new Promise((r) => setTimeout(r, 40));
  assert.deepEqual(fired, ['s_big']);

  // Session below token threshold does not fire.
  tokens = 20_000;
  c.idle('s_small_tokens', 60 * 60_000);
  await new Promise((r) => setTimeout(r, 40));
  assert.deepEqual(fired, ['s_big']);
  c.dispose();
});
