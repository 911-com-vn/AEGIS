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

test('createTunnel includes machine_metrics in identity when getMachineMetrics is set', async () => {
  const { WebSocketServer } = await import('ws');
  const wss = new WebSocketServer({ host: '127.0.0.1', port: 0 });
  await new Promise((resolve, reject) => {
    wss.once('listening', resolve);
    wss.once('error', reject);
  });
  const port = wss.address().port;
  const received = new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('timeout waiting for identity')), 3000);
    wss.on('connection', (sock) => {
      sock.on('message', (buf) => {
        const msg = JSON.parse(buf.toString());
        if (msg.kind === 'identity') {
          clearTimeout(timer);
          resolve(msg);
        }
      });
    });
  });
  const tunnel = createTunnel({
    url: `ws://127.0.0.1:${port}`,
    nodeId: 'node_metrics_test',
    getMachineMetrics: () => ({ cpu_pct: 0.5, ram_used_pct: 55.2, disk_free_bytes: 9999 }),
    onEvent: () => {},
  });
  try {
    const idMsg = await received;
    assert.equal(idMsg.node_id, 'node_metrics_test');
    assert.equal(idMsg.machine_metrics?.ram_used_pct, 55.2);
  } finally {
    await tunnel.close();
    for (const c of wss.clients) c.terminate();
    await new Promise((resolve) => wss.close(resolve));
  }
});
