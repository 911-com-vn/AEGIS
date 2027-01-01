// node-daemon/node_auto_sizing_test.mjs — Unit tests for automatic Linux &
// Windows VPS hardware sizing (`AEGIS_NODE_AUTO_SIZING=1` and `=auto`).
import test from 'node:test';
import assert from 'node:assert/strict';

import { computeAutoNodeProfile, resolveNodeSizing } from './node_auto_sizing.mjs';

const GiB = 1024 * 1024 * 1024;

test('computeAutoNodeProfile scales cleanly across Linux VPS tiers', () => {
  // 4 vCPU / 4 GiB Linux
  const small = computeAutoNodeProfile({ platform: 'linux', cpuCount: 4, totalBytes: 4 * GiB, freeBytes: 2.5 * GiB });
  assert.equal(small.verifyMaxConcurrency, 1);
  assert.ok(small.maxConcurrency >= 3 && small.maxConcurrency <= 4, `got cap=${small.maxConcurrency}`);

  // 8 vCPU / 7.8 GiB Linux (matches 100.78.252.13 benchmark sweet spot!)
  const med = computeAutoNodeProfile({ platform: 'linux', cpuCount: 8, totalBytes: 7.8 * GiB, freeBytes: 5.2 * GiB });
  assert.equal(med.maxConcurrency, 8);
  assert.equal(med.verifyMaxConcurrency, 2);
  assert.equal(med.acpPoolMaxIdle, 4);
  assert.ok(med.weight >= 95 && med.weight <= 105, `got weight=${med.weight}`);

  // 12 vCPU / 16 GiB Linux
  const large = computeAutoNodeProfile({ platform: 'linux', cpuCount: 12, totalBytes: 16 * GiB, freeBytes: 12 * GiB });
  assert.equal(large.maxConcurrency, 16);
  assert.equal(large.verifyMaxConcurrency, 4);
  assert.equal(large.acpPoolMaxIdle, 8);
  assert.ok(large.weight >= 145 && large.weight <= 165, `got weight=${large.weight}`);

  // 16 vCPU / 32 GiB Linux
  const xl = computeAutoNodeProfile({ platform: 'linux', cpuCount: 16, totalBytes: 32 * GiB, freeBytes: 26 * GiB });
  assert.equal(xl.maxConcurrency, 32);
  assert.equal(xl.verifyMaxConcurrency, 6);
  assert.equal(xl.acpPoolMaxIdle, 12);
});

test('computeAutoNodeProfile keeps Windows VPS conservative and lower-weight than Linux', () => {
  // 10 vCPU / 18 GiB Windows with 5 GiB free (matches local Windows host benchmark!)
  const win = computeAutoNodeProfile({ platform: 'win32', cpuCount: 10, totalBytes: 18 * GiB, freeBytes: 5 * GiB });
  assert.ok(win.maxConcurrency >= 2 && win.maxConcurrency <= 4, `got win cap=${win.maxConcurrency}`);
  assert.equal(win.verifyMaxConcurrency, 1);
  assert.equal(win.acpPoolMaxIdle, 2);
  assert.ok(win.weight >= 45 && win.weight <= 60, `got win weight=${win.weight}`);
});

test('resolveNodeSizing preserves legacy defaults when auto is off and honors explicit overrides', () => {
  // Legacy mode (no auto flag): exact backward compatibility
  const legacy = resolveNodeSizing({});
  assert.equal(legacy.autoUsed, false);
  assert.equal(legacy.maxConcurrency, 0);
  assert.equal(legacy.verifyMaxConcurrency, 0);
  assert.equal(legacy.acpPoolConfig.maxIdle, 0);

  // Full auto mode with one explicit override (weight=120)
  const mixed = resolveNodeSizing(
    { AEGIS_NODE_AUTO_SIZING: '1', AEGIS_NODE_WEIGHT: '120' },
    { platform: 'linux', cpuCount: 8, totalBytes: 7.8 * GiB, freeBytes: 5.2 * GiB },
  );
  assert.equal(mixed.autoUsed, true);
  assert.equal(mixed.maxConcurrency, 8);
  assert.equal(mixed.verifyMaxConcurrency, 2);
  assert.equal(mixed.acpPoolConfig.maxIdle, 4);
  assert.equal(mixed.weight, 120);

  // Per-knob "=auto" without global flag
  const perKnob = resolveNodeSizing(
    { AEGIS_NODE_MAX_CONCURRENCY: 'auto', AEGIS_VERIFY_MAX_CONCURRENCY: 'auto' },
    { platform: 'linux', cpuCount: 12, totalBytes: 16 * GiB, freeBytes: 12 * GiB },
  );
  assert.equal(perKnob.autoUsed, true);
  assert.equal(perKnob.maxConcurrency, 16);
  assert.equal(perKnob.verifyMaxConcurrency, 4);
  assert.equal(perKnob.weight, 0);
});
