import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createDaemonAsyncIoProbe } from '../async_io_probe.mjs';
import { createBoundedLogWriter } from '../bounded_log_writer.mjs';
import {
  createBoundedOutputDrain,
  createBusyDbThrottle,
  createCoalescingKeyedRunner,
  createInFlightDedupe,
  createKeyedSerializer,
  createPhysicalExitTracker,
  shouldCheckpointWal,
  shouldIgnoreWatchPath,
} from '../concurrency_wave_h.mjs';
import {
  buildChildProxyEnv,
  createCapabilityProbeCache,
  createReaderPauseHolds,
  formatReadOnlySqliteUri,
  mapWithConcurrency,
  translateNetworkError,
} from '../concurrency_wave_i.mjs';
import { memoizeSuccessful, proxyPoolKey, timelineLanePriority } from '../system_wave_j.mjs';

// Production timers are unref'ed on purpose. Keep the loop alive while a test
// waits on one, or node cancels every test still pending.
import { before as keepBefore, after as keepAfter } from 'node:test';
let keepAlive;
keepBefore(() => { keepAlive = setInterval(() => {}, 1000); });
keepAfter(() => clearInterval(keepAlive));

test('Waves H-J node suite (#251-#290)', async () => {
  // #251 DaemonAsyncIoProbe
  const transitions = [];
  let t = 0;
  const probe = createDaemonAsyncIoProbe({
    targetPath: 'fake',
    deadlineMs: 30,
    successCacheMs: 100,
    now: () => t,
    statFn: () => new Promise(() => {}),
    onTransition: (ev) => transitions.push(ev),
  });
  const stalled = await probe.probe();
  assert.equal(stalled.status, 'stalled');
  assert.deepEqual(transitions, ['async-io-stalled']);

  // #285 bounded log writer rotation
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aegis-log-'));
  const logFile = path.join(dir, 'daemon.log');
  const writer = createBoundedLogWriter(logFile, { maxBytes: 40 });
  writer.write('1234567890123456789012345');
  writer.write('abcdefghijklmnopqrstuvwxyz');
  assert.equal(fs.existsSync(`${logFile}.1`), true);
  fs.rmSync(dir, { recursive: true, force: true });

  // #252 in-flight dedupe
  let calls = 0;
  const dedupe = createInFlightDedupe();
  const [a, b] = await Promise.all([
    dedupe('k', async () => { calls++; return 7; }),
    dedupe('k', async () => { calls++; return 8; }),
  ]);
  assert.equal(calls, 1);
  assert.equal(a, 7);
  assert.equal(b, 7);

  // #253 coalescing runner
  let ran = 0;
  const coalesce = createCoalescingKeyedRunner(async () => { ran++; });
  await coalesce('node1');
  assert.equal(ran, 1);

  // #255 keyed serializer ordering
  const order = [];
  const serialize = createKeyedSerializer();
  await Promise.all([
    serialize('ws', async () => { order.push(1); }),
    serialize('ws', async () => { order.push(2); }),
  ]);
  assert.deepEqual(order, [1, 2]);

  // #261, #262, #273, #275, #277
  assert.equal(shouldCheckpointWal(64, 0, 2000), true);
  const throttle = createBusyDbThrottle({ reportAfterMs: 100, newPeriodAfterMs: 500 });
  assert.equal(throttle(0).report, false);
  assert.equal(throttle(150).report, true);
  const drain = createBoundedOutputDrain(5);
  assert.equal(drain.push('abcdef'), false);
  assert.equal(drain.text(), 'abcde');
  assert.equal(drain.isTruncated(), true);
  const exit = createPhysicalExitTracker();
  exit.markPipeClosed(10);
  assert.equal(exit.canCleanWorkspace(10), false);
  exit.markExited(10, 0);
  assert.equal(exit.canCleanWorkspace(10), true);
  assert.equal(shouldIgnoreWatchPath('repo/node_modules/pkg/index.js'), true);

  // Wave I helpers
  assert.deepEqual(await mapWithConcurrency([1, 2, 3], 2, async (x) => x * 2), [2, 4, 6]);
  const capCache = createCapabilityProbeCache({ ttlMs: 1000 });
  capCache.set('agy', '1.6.3', { ok: true });
  assert.deepEqual(capCache.get('agy', '1.6.3'), { ok: true });
  assert.equal(capCache.get('agy', '1.6.4'), null);
  assert.equal(formatReadOnlySqliteUri('C:\\db\\a.sqlite'), 'file:C:/db/a.sqlite?mode=ro');
  let paused = false;
  const holds = createReaderPauseHolds({ pause: () => { paused = true; }, resume: () => { paused = false; } });
  holds.acquire('a');
  holds.acquire('b');
  holds.release('a');
  assert.equal(paused, true);
  holds.release('b');
  assert.equal(paused, false);
  assert.ok(buildChildProxyEnv({ HTTP_PROXY: 'http://p:8080' }).NO_PROXY.includes('127.0.0.1'));
  assert.ok(translateNetworkError('ETIMEDOUT').includes('timed out'));

  // Wave J helpers
  let memoCalls = 0;
  const memo = memoizeSuccessful(async () => {
    memoCalls++;
    if (memoCalls === 1) throw new Error('boom');
    return 'ok';
  });
  await assert.rejects(() => memo(), /boom/);
  assert.equal(await memo(), 'ok');
  assert.equal(await memo(), 'ok');
  assert.equal(memoCalls, 2);
  assert.equal(timelineLanePriority('cancel'), 0);
  assert.equal(proxyPoolKey('http://proxy.local:8080/path'), 'http://proxy.local:8080');
});
