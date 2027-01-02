import test from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { DEFAULT_HARD_EXIT_CODE, startEventLoopWatchdog } from '../watchdog.mjs';
import {
  HEARTBEAT_BYTES, LABEL_BYTES, createHeartbeatView, createStallDetector, readHeartbeat, writeHeartbeat,
} from '../watchdog_worker.mjs';

const watchdogUrl = new URL('../watchdog.mjs', import.meta.url).href;
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
// Blocks the main thread synchronously: no timers and no message delivery while it runs.
const blockMainThread = (ms) => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
const within = (promise, ms) => Promise.race([promise, sleep(ms).then(() => { throw new Error(`timed out after ${ms}ms`); })]);

function stallRecorder() {
  const seen = [];
  const waiters = [];
  return {
    seen,
    next: (kind) => new Promise((resolve) => waiters.push({ kind, resolve })),
    on: (kind) => (info) => {
      seen.push([kind, info]);
      waiters.filter((w) => w.kind === kind).forEach((w) => {
        waiters.splice(waiters.indexOf(w), 1);
        w.resolve(info);
      });
    },
  };
}

const startWatchdog = (recorder, options = {}) => startEventLoopWatchdog({
  softMs: 40, hardMs: 60, tickMs: 5, pollMs: 5, onSoftStall: recorder.on('soft'), onHardStall: recorder.on('hard'), ...options,
});

test('seqlock heartbeat round-trips the operation label and truncates it to 256 bytes', () => {
  const view = createHeartbeatView(new SharedArrayBuffer(HEARTBEAT_BYTES));
  writeHeartbeat(view, { monoNs: 12_500_000n, wallMs: 99, label: 'sync-json' });
  assert.deepEqual(readHeartbeat(view), { seq: 2, monoMs: 12.5, wallMs: 99, label: 'sync-json' });
  writeHeartbeat(view, { monoNs: 13_000_000n, wallMs: 100, label: 'x'.repeat(1000) });
  assert.deepEqual(readHeartbeat(view), { seq: 4, monoMs: 13, wallMs: 100, label: 'x'.repeat(LABEL_BYTES) });
});

test('worker thread detects a blocked main thread and captures the active operation label', async () => {
  const stalls = stallRecorder();
  const wd = startWatchdog(stalls, { hardMs: 60_000 });
  try {
    await wd.ready;
    wd.setOperation('sync-json-parse');
    blockMainThread(120);
    const info = await within(stalls.next('soft'), 2000);
    assert.equal(info.type, 'soft-stall');
    assert.equal(info.label, 'sync-json-parse');
    // Reported by the worker while the main thread was still blocked, not after it resumed.
    assert.ok(info.gapMs >= 40 && info.gapMs < 180, `gapMs=${info.gapMs}`);
    await sleep(50);
    assert.equal(stalls.seen.length, 1, 'one report per stall episode');
  } finally {
    await wd.stop();
  }
});

test('default hard stall exits with hardExitCode despite a SIGTERM listener on the main loop', () => {
  const child = spawnSync(process.execPath, ['--input-type=module', '-e', `
    import { startEventLoopWatchdog } from ${JSON.stringify(watchdogUrl)};
    process.on('SIGTERM', () => {});
    const wd = startEventLoopWatchdog({ softMs: 40, hardMs: 60, tickMs: 5, pollMs: 5 });
    await wd.ready;
    wd.setOperation('blocking-spawn');
    Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 300);
    wd.stop();
  `], { encoding: 'utf8', timeout: 15000 });
  assert.equal(child.status, DEFAULT_HARD_EXIT_CODE, child.stderr);
  assert.match(child.stderr, /soft stall .*op="blocking-spawn"/);
  assert.match(child.stderr, /hard stall .*op="blocking-spawn"/);
});

test('no false positive after an OS sleep jump (wall clock 60s ahead of monotonic)', async () => {
  const stalls = stallRecorder();
  const wd = startWatchdog(stalls, { now: () => Date.now() - 60_000 });
  try {
    await wd.ready;
    wd.setOperation('after-sleep');
    await sleep(150);
    assert.deepEqual(stalls.seen, []);
  } finally {
    await wd.stop();
  }
});

test('stall detector ignores sleep jumps on both clock shapes and still reports real stalls', () => {
  const seen = [];
  const clock = { mono: 0, wall: 0 };
  const det = createStallDetector({
    softMs: 40, hardMs: 80, pollMs: 5,
    nowMonoMs: () => clock.mono, nowWallMs: () => clock.wall,
    onSoftStall: (i) => seen.push(['soft', i.gapMs]), onHardStall: (i) => seen.push(['hard', i.gapMs]),
  });
  const hb = { monoMs: 0, wallMs: 0, label: 'idle' };
  assert.equal(det.sample(hb).state, 'ok');
  clock.mono += 5; clock.wall += 5;
  assert.equal(det.sample(hb).state, 'ok');
  // Suspend on a platform whose monotonic clock keeps counting: the observer froze too.
  clock.mono += 60_000; clock.wall += 60_000;
  assert.equal(det.sample(hb).state, 'ok');
  // Suspend on a platform whose monotonic clock stops: only the wall clock jumped.
  clock.mono += 5; clock.wall += 60_000;
  assert.equal(det.sample(hb).state, 'sleep_jump');
  assert.deepEqual(seen, []);
  // Main thread ticks again after the resume, then really stalls while the
  // observer keeps polling on schedule.
  hb.monoMs = clock.mono; hb.wallMs = clock.wall;
  assert.equal(det.sample(hb).state, 'ok');
  for (let i = 0; i < 20; i += 1) {
    clock.mono += 5; clock.wall += 5;
    det.sample(hb);
  }
  assert.deepEqual(seen, [['soft', 45], ['hard', 85]]);
});

test('worker startup errors are surfaced instead of being swallowed', async () => {
  const errors = [];
  const wd = startEventLoopWatchdog({ softMs: 40, hardMs: 80, tickMs: 5, pollMs: 0, onError: (e) => errors.push(e) });
  try {
    await assert.rejects(wd.ready, /invalid workerData/);
    assert.equal(errors.length, 1);
  } finally {
    await wd.stop();
  }
});
