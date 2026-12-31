// node-daemon/machine_metrics_test.mjs — Unit tests for real diskFreeBytes
// via fs.statfsSync and scheduler_guard separation from free RAM.
import test from 'node:test';
import assert from 'node:assert/strict';

import { sampleDiskFreeBytes, sampleMachineMetrics } from './machine_metrics.mjs';
import { evaluateDispatchBackpressure } from './scheduler_guard.mjs';

test('sampleDiskFreeBytes returns real filesystem free bytes', () => {
  const bytes = sampleDiskFreeBytes(process.cwd());
  assert.ok(Number.isFinite(bytes) && bytes > 0, `expected positive disk bytes, got ${bytes}`);
});

test('sampleMachineMetrics separates diskFreeBytes from RAM freeBytes', () => {
  const m = sampleMachineMetrics({ diskPath: process.cwd() });
  assert.ok(m.totalBytes > 0);
  assert.ok(m.diskFreeBytes > 0);
  assert.ok(m.ramUsedPct >= 0 && m.ramUsedPct <= 100);
});

test('evaluateDispatchBackpressure uses diskFreeBytes, not RAM freeBytes', () => {
  // Low free RAM (1 GiB, 85% used < 92% hard limit) with plenty of disk (50 GiB) -> MUST NOT refuse as low_disk
  const okRes = evaluateDispatchBackpressure({
    activeRuns: 0,
    maxConcurrency: 2,
    metrics: {
      ramUsedPct: 85,
      freeBytes: 1 * 1024 * 1024 * 1024,
      diskFreeBytes: 50 * 1024 * 1024 * 1024,
    },
  });
  assert.equal(okRes.refuse, false);

  // Real low disk (< 2 GiB) -> MUST refuse as low_disk
  const lowDiskRes = evaluateDispatchBackpressure({
    activeRuns: 0,
    maxConcurrency: 2,
    metrics: {
      ramUsedPct: 50,
      freeBytes: 8 * 1024 * 1024 * 1024,
      diskFreeBytes: 1 * 1024 * 1024 * 1024,
    },
  });
  assert.equal(lowDiskRes.refuse, true);
  assert.equal(lowDiskRes.reason, 'low_disk');
});
