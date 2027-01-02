import test from 'node:test';
import assert from 'node:assert/strict';
import { parseDarwinVmStat } from '../machine_metrics.mjs';

test('parseDarwinVmStat sums free, inactive, speculative, and purgeable pages', () => {
  const sample = [
    'Mach Virtual Memory Statistics: (page size of 16384 bytes)',
    'Pages free:                               10000.',
    'Pages active:                            500000.',
    'Pages inactive:                          400000.',
    'Pages speculative:                        20000.',
    'Pages throttled:                              0.',
    'Pages wired down:                        300000.',
    'Pages purgeable:                         170000.',
  ].join('\n');
  const total32GiB = 32 * 1024 * 1024 * 1024;
  const avail = parseDarwinVmStat(sample, total32GiB);
  assert.equal(avail, (10000 + 400000 + 20000 + 170000) * 16384);
  const usedPct = Number((((total32GiB - avail) / total32GiB) * 100).toFixed(1));
  assert.ok(usedPct > 60 && usedPct < 80, `expected realistic macOS usedPct, got ${usedPct}`);
});

test('parseDarwinVmStat clamps to totalBytes and returns null on empty/invalid input', () => {
  assert.equal(parseDarwinVmStat('', 1024), null);
  assert.equal(parseDarwinVmStat('no stats here', 1024), null);
  const huge = 'Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 99999999.';
  assert.equal(parseDarwinVmStat(huge, 1024 * 1024), 1024 * 1024);
});
