// node-daemon/test-fixtures/host_memory_guards_test.mjs — M2.3 (911-689):
// Swap-guarded malloc_trim, dual-trigger memory spike tracker, and Windows
// batch argument guard. Deterministic: no clocks, no real /proc reads.

import test from 'node:test';
import assert from 'node:assert/strict';
import { parseVmSwapKb, isSafeToMallocTrim, maybeMallocTrim } from '../host_malloc_tunables.mjs';
import { createMemorySpikeTracker } from '../machine_metrics.mjs';
import { sanitizeWindowsBatchArg, validateWindowsBatchArgs, isWindowsBatchExecutable } from '../windows_path_merge.mjs';

const MB = 1024 * 1024;
const status = (vmSwap) => `Name:\tnode\nVmRSS:\t  256000 kB\n${vmSwap ?? ''}Threads:\t11\n`;
const NO_SWAP = status('VmSwap:\t       0 kB\n');
const SWAPPED = status('VmSwap:\t   40960 kB\n');
const UNKNOWN = status(null);

test('parseVmSwapKb/isSafeToMallocTrim accept only an explicit VmSwap of 0 kB', () => {
  assert.equal(parseVmSwapKb(NO_SWAP), 0);
  assert.equal(parseVmSwapKb(SWAPPED), 40960);
  assert.equal(parseVmSwapKb('VmSwap: 0 kB\r\nVmRSS: 1 kB\r\n'), 0);
  assert.equal(isSafeToMallocTrim(NO_SWAP), true);
  assert.equal(isSafeToMallocTrim(status('VmSwap:\t       1 kB\n')), false);
  assert.equal(isSafeToMallocTrim(SWAPPED), false);
  // Missing, malformed, duplicated or non-string input must never read as 0 kB.
  const unreadable = [
    UNKNOWN, '', 'VmSwap:   n/a kB', 'VmSwap:\t       0', 'VmSwap:\t      -1 kB', 'VmSwap:\t     1.5 kB',
    'XmSwap:\t       0 kB', 'VmSwap:\t       0 kB\nVmSwap:\t     512 kB', null, undefined, 42, {}, [],
  ];
  for (const bad of unreadable) {
    assert.equal(parseVmSwapKb(bad), null, JSON.stringify(bad));
    assert.equal(isSafeToMallocTrim(bad), false, JSON.stringify(bad));
  }
});

test('maybeMallocTrim calls trim(0) only when VmSwap is 0 kB', () => {
  const calls = [];
  const trim = (pad) => calls.push(pad);
  const boom = () => { throw new Error('EACCES'); };
  assert.deepEqual(maybeMallocTrim({ procStatusText: NO_SWAP, trim }), { trimmed: true, vmSwapKb: 0 });
  for (const text of [SWAPPED, UNKNOWN, 'VmSwap: garbage', '']) {
    assert.deepEqual(maybeMallocTrim({ procStatusText: text, trim }), { trimmed: false, reason: 'swap_guard' });
  }
  assert.deepEqual(maybeMallocTrim({ readProcStatus: boom, trim }), { trimmed: false, reason: 'swap_guard' });
  assert.deepEqual(maybeMallocTrim({ readProcStatus: () => NO_SWAP, trim: boom }), { trimmed: false, reason: 'trim_failed' });
  assert.deepEqual(maybeMallocTrim({ readProcStatus: () => NO_SWAP }), { trimmed: false, reason: 'no_trim_backend' });
  assert.deepEqual(calls, [0], 'trim must run once, and only for VmSwap == 0');
});

test('memory spike tracker reports a >= deltaMb jump inside windowMs', () => {
  const t = createMemorySpikeTracker();
  assert.equal(t.record(100 * MB, 0), null);
  assert.equal(t.record(250 * MB, 60_000), null, '+150MB is below the 300MB threshold');
  const ev = t.record(420 * MB, 119_000);
  assert.deepEqual(
    { reason: ev?.reason, rssBytes: ev?.rssBytes, baselineBytes: ev?.baselineBytes, deltaBytes: ev?.deltaBytes },
    { reason: 'window_jump', rssBytes: 420 * MB, baselineBytes: 100 * MB, deltaBytes: 320 * MB },
  );
  assert.equal(t.record(430 * MB, 119_500), null, 'edge-triggered: not a new spike');

  const w = createMemorySpikeTracker();
  assert.equal(w.record(100 * MB, 0), null);
  assert.equal(w.record(450 * MB, 120_001), null, 'baseline fell out of the 120s window');
  assert.equal(w.record(450 * MB, 240_002), null);

  const c = createMemorySpikeTracker({ windowMs: 1000, deltaMb: 10, retainedMb: 10_000 });
  assert.equal(c.record(500 * MB, 0), null);
  assert.equal(c.record(100 * MB, 400), null);
  assert.equal(c.record(111 * MB, 900)?.reason, 'window_jump', 'baseline is the lowest sample in the window');
});

test('memory spike tracker reports retained RSS above retainedMb on consecutive samples', () => {
  const t = createMemorySpikeTracker();
  assert.equal(t.record(600 * MB, 0), null, 'one high sample is not retention yet');
  const ev = t.record(610 * MB, 1000);
  assert.equal(ev?.reason, 'retained');
  assert.equal(ev?.rssBytes, 610 * MB);
  assert.equal(t.record(620 * MB, 2000), null, 'already reported; do not spam every sample');
  // 450MB is below retainedMb (resets the streak) but high enough that the next
  // episode is not also a +300MB window jump.
  assert.equal(t.record(450 * MB, 3000), null);
  assert.equal(t.record(700 * MB, 4000), null);
  assert.equal(t.record(710 * MB, 5000)?.reason, 'retained', 'a new episode reports again');

  const s = createMemorySpikeTracker();
  for (const mb of [600, 400, 600]) assert.equal(s.record(mb * MB, 0), null, 'non-consecutive high samples');

  const b = createMemorySpikeTracker();
  assert.equal(b.record(512 * MB, 0), null);
  assert.equal(b.record(512 * MB - 1, 1000), null);
  assert.equal(b.record(512 * MB, 2000), null);
  assert.equal(b.record(512 * MB, 3000)?.reason, 'retained', 'exactly retainedMb counts as above');

  // Both triggers can open on one sample: the baseline is the lowest sample in
  // the window (100MB) and retention needs two high samples in a row.
  const d = createMemorySpikeTracker({ deltaMb: 1000 });
  for (const mb of [600, 100, 600]) assert.equal(d.record(mb * MB, 0), null);
  assert.deepEqual(d.record(1100 * MB, 0)?.reasons, ['window_jump', 'retained']);
});

test('memory spike tracker ignores invalid samples and bounds its window', () => {
  const t = createMemorySpikeTracker({ windowMs: 1000, deltaMb: 10, retainedMb: 10_000 });
  t.record(100 * MB, 0);
  for (const bad of [NaN, -1, Infinity, 'x', null, undefined]) assert.equal(t.record(bad, 500), null);
  assert.equal(t.snapshot().samples, 1);
  assert.equal(t.record(105 * MB, 500), null);
  for (let i = 1; i <= 500; i += 1) t.record(100 * MB, 1000 + i);
  assert.ok(t.snapshot().samples <= 64, 'sample buffer must stay bounded');
  t.reset();
  assert.equal(t.snapshot().samples, 0);
});

test('Windows batch arg guard rejects cmd metacharacters fail-closed', () => {
  const safe = ['--flag', 'C:\\Program Files\\tool\\file.txt', 'plain value with spaces', '-x=1', 'a,b;c:d/e', '""', ''];
  for (const arg of safe) assert.equal(sanitizeWindowsBatchArg(arg), arg);

  const dangerous = [
    'foo & calc', 'a|b', 'a||b', 'x<y', 'x>y', 'a^b', '%PATH%', '!VAR!', 'a\nb', 'a\rb', 'a\u0000b', '&', '"&whoami',
    null, undefined, {}, [], ['a'], true,
  ];
  for (const arg of dangerous) {
    assert.throws(() => sanitizeWindowsBatchArg(arg), /unsafe windows batch argument/, JSON.stringify(arg));
  }

  assert.deepEqual(validateWindowsBatchArgs(['--flag', 'value 1']), { ok: true, args: ['--flag', 'value 1'] });
  const rejected = validateWindowsBatchArgs(['--flag', 'x & calc', '%TEMP%']);
  assert.equal(rejected.ok, false);
  assert.equal(rejected.index, 1);
  assert.match(rejected.reason, /unsafe windows batch argument/);
  for (const bad of [null, undefined, 'x', 7, {}]) assert.equal(validateWindowsBatchArgs(bad).ok, false);

  assert.equal(isWindowsBatchExecutable('npm.cmd'), true);
  assert.equal(isWindowsBatchExecutable('C:\\npm\\RUN.BAT'), true);
  for (const not of ['npm.exe', 'npm', null]) assert.equal(isWindowsBatchExecutable(not), false);
});
