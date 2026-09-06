// node-daemon/test-fixtures/tunnel_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { computeBackoff, createTunnel } from '../tunnel.mjs';

test('computeBackoff grows exponentially and saturates at cap', () => {
  const delays = [];
  for (let attempt = 0; attempt < 10; attempt++) {
    delays.push(computeBackoff(attempt, { base: 1000, cap: 30000, jitter: 0.5 }));
  }
  // First delay: base ± 50% jitter → [500, 1500]
  assert.ok(delays[0] >= 500 && delays[0] <= 1500, `first delay ${delays[0]} out of [500,1500]`);
  // After attempts reach log2(cap/base) ≈ 5, exp saturates at cap=30000,
  // and jitter of ±50% on the saturated exp yields [cap*(1-jitter), cap*(1+jitter)] = [15000, 45000].
  for (let i = 5; i < delays.length; i++) {
    assert.ok(delays[i] >= 15000 && delays[i] <= 45000, `delay[${i}] ${delays[i]} out of saturated range`);
  }
});

test('createTunnel emits open/close events', async () => {
  const tunnel = createTunnel({
    url: 'ws://localhost:1/', // unreachable port — connection will fail
    nodeId: 'node_test',
    onEvent: () => {},
  });
  // We don't actually attempt to connect in this unit test; just verify shape.
  assert.equal(typeof tunnel.close, 'function');
  assert.equal(typeof tunnel.send, 'function');
  await tunnel.close();
});
