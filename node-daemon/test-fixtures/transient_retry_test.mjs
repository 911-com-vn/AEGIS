import test from 'node:test';
import assert from 'node:assert/strict';
import { classifyTransientError, runTransientWithRetry } from '../run_recovery.mjs';

test('classifyTransientError categorizes 429, 502/504, timeout, and fatal', () => {
  assert.deepEqual(classifyTransientError({ status: 429, message: 'Too many requests' }), {
    retryable: true,
    tag: 'provider.rate-limit',
  });
  assert.deepEqual(classifyTransientError(new Error('502 Bad Gateway')), {
    retryable: true,
    tag: 'provider.internal',
  });
  assert.deepEqual(classifyTransientError(new Error('ETIMEDOUT')), {
    retryable: true,
    tag: 'provider.timeout',
  });
  assert.deepEqual(classifyTransientError({ status: 401, message: 'unauthorized' }), {
    retryable: false,
    tag: 'fatal',
  });
});

test('runTransientWithRetry emits retryUpdate and succeeds', async () => {
  const updates = [];
  let calls = 0;
  const out = await runTransientWithRetry({
    fn: async () => {
      calls += 1;
      if (calls === 1) throw Object.assign(new Error('429 rate limit'), { status: 429 });
      if (calls === 2) throw new Error('504 Gateway Timeout');
      return 'ok';
    },
    sleep: async () => {},
    onRetryUpdate: (u) => updates.push(u),
  });
  assert.equal(out, 'ok');
  assert.equal(calls, 3);
  assert.equal(updates.length, 2);
  assert.equal(updates[0].type, 'retryUpdate');
  assert.equal(updates[0].tag, 'provider.rate-limit');
  assert.equal(updates[1].tag, 'provider.internal');
});
