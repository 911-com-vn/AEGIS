import { test } from 'node:test';
import assert from 'node:assert/strict';
import { catchUpOnReconnect, createCancelCatchup } from '../cancel_catchup.mjs';

/** A run event stream that holds only cancels, one per sequence number. */
function fakeStream(ids) {
  const s = { ids: [...ids], batch: 500, fail: 0 };
  s.jsm = { streams: {
    find: async () => 'AEGIS_RUN_EVENTS',
    info: async () => {
      if (s.fail > 0) { s.fail -= 1; throw new Error('no responders'); }
      return { state: { last_seq: s.ids.length } };
    },
  } };
  s.js = { consumers: { get: async (_stream, { opt_start_seq: from }) => {
    const left = s.ids.slice(from - 1);
    return {
      info: async () => ({ num_pending: left.length }),
      delete: async () => true,
      fetch: async ({ max_messages: max }) => left.splice(0, Math.min(max, s.batch)).map((id) => ({ string: () => id })),
    };
  } } };
  return s;
}

test('only cancels sent after the last read are delivered', async () => {
  const s = fakeStream(['run_old']);
  s.batch = 2;
  const got = [];
  const c = await createCancelCatchup({ ...s, onCancel: (id) => got.push(id) });
  assert.equal(await c.run(), 0);
  s.ids.push('run_1', 'run_2', 'run_3');
  assert.equal(await c.run(), 3);
  assert.equal(await c.run(), 0);
  s.ids = ['run_4']; // the stream was made anew
  assert.equal(await c.run(), 1);
  assert.deepEqual(got, ['run_1', 'run_2', 'run_3', 'run_4']);
});

test('a batch that ends early is an error, and nothing is skipped next time', async () => {
  const s = fakeStream([]);
  const got = [];
  const c = await createCancelCatchup({ ...s, onCancel: (id) => got.push(id) });
  s.ids.push('run_1');
  s.batch = 0;
  await assert.rejects(c.run(), /read 0 of 1/);
  s.batch = 1;
  assert.equal(await c.run(), 1);
  assert.deepEqual(got, ['run_1']);
});

test('the catch-up runs on reconnect and is retried until it works', async () => {
  const s = fakeStream([]);
  let done;
  const delivered = new Promise((resolve) => { done = resolve; });
  const catchup = await createCancelCatchup({ ...s, onCancel: done });
  s.ids.push('run_1');
  s.fail = 2;
  const nc = { isClosed: () => false, async *status() { yield { type: 'disconnect' }; yield { type: 'reconnect' }; } };
  const keepAlive = setTimeout(() => {}, 5_000);
  await catchUpOnReconnect({ nc, catchup, retryMs: 5, log: () => {} });
  assert.equal(await delivered, 'run_1');
  clearTimeout(keepAlive);
  assert.equal(s.fail, 0);
});
