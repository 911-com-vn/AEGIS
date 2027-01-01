import test from 'node:test';
import assert from 'node:assert/strict';
import {
  DEFAULT_MIN_FREE_DISK_BYTES,
  MAX_NODE_CONCURRENCY,
  MAX_NODE_WEIGHT,
  createAdaptiveConcurrencyController,
  evaluateDispatchBackpressure,
  parseNodeCapacity,
} from '../scheduler_guard.mjs';

test('parseNodeCapacity clamps concurrency and weight safely', () => {
  assert.deepEqual(parseNodeCapacity({}), { maxConcurrency: 0, weight: 0 });
  assert.deepEqual(parseNodeCapacity({ AEGIS_NODE_MAX_CONCURRENCY: '-2', AEGIS_NODE_WEIGHT: 'NaN' }), { maxConcurrency: 0, weight: 0 });
  assert.deepEqual(parseNodeCapacity({ AEGIS_NODE_MAX_CONCURRENCY: '2', AEGIS_NODE_WEIGHT: '100' }), { maxConcurrency: 2, weight: 100 });
  assert.deepEqual(parseNodeCapacity({ AEGIS_NODE_MAX_CONCURRENCY: '999', AEGIS_NODE_WEIGHT: '99999' }), {
    maxConcurrency: MAX_NODE_CONCURRENCY,
    weight: MAX_NODE_WEIGHT,
  });
});

test('evaluateDispatchBackpressure refuses overloaded, low-RAM, and low-disk nodes', () => {
  assert.deepEqual(
    evaluateDispatchBackpressure({ activeRuns: 2, maxConcurrency: 2, metrics: { ramUsedPct: 40, diskFreeBytes: 10e9 } }),
    { refuse: true, reason: 'overloaded' },
  );
  assert.deepEqual(
    evaluateDispatchBackpressure({ activeRuns: 0, maxConcurrency: 2, metrics: { ramUsedPct: 93.5, diskFreeBytes: 10e9 } }),
    { refuse: true, reason: 'low_ram' },
  );
  assert.deepEqual(
    evaluateDispatchBackpressure({ activeRuns: 0, maxConcurrency: 2, metrics: { ramUsedPct: 45, diskFreeBytes: DEFAULT_MIN_FREE_DISK_BYTES - 1 } }),
    { refuse: true, reason: 'low_disk' },
  );
  assert.deepEqual(
    evaluateDispatchBackpressure({ activeRuns: 1, maxConcurrency: 2, metrics: { ramUsedPct: 60, diskFreeBytes: 20e9 } }),
    { refuse: false, reason: '' },
  );
  assert.deepEqual(
    evaluateDispatchBackpressure({ activeRuns: 4, maxConcurrency: 8, effectiveCap: 4, metrics: { ramUsedPct: 78, diskFreeBytes: 20e9 } }),
    { refuse: true, reason: 'adaptive_backpressure' },
  );
});

test('createAdaptiveConcurrencyController halves on high RAM/load and recovers after 2 cool samples', () => {
  const ctrl = createAdaptiveConcurrencyController({ maxConcurrency: 8, enabled: true });
  assert.equal(ctrl.current(), 8);

  // RAM >= 75% -> halve to 4
  assert.equal(ctrl.sample({ ramUsedPct: 76, load1m: 2, cpuCount: 8 }), 4);
  // High CPU load (>= 1.5 * 8 = 12) -> halve to 2
  assert.equal(ctrl.sample({ ramUsedPct: 50, load1m: 13, cpuCount: 8 }), 2);
  // Another hot sample -> halve to floor 1
  assert.equal(ctrl.sample({ ramUsedPct: 80, load1m: 2, cpuCount: 8 }), 1);
  assert.equal(ctrl.sample({ ramUsedPct: 80, load1m: 2, cpuCount: 8 }), 1);

  // 1st cool sample: hysteresis holds at 1
  assert.equal(ctrl.sample({ ramUsedPct: 50, load1m: 2, cpuCount: 8 }), 1);
  // 2nd cool sample: additive increase +1 -> 2
  assert.equal(ctrl.sample({ ramUsedPct: 50, load1m: 2, cpuCount: 8 }), 2);
});
