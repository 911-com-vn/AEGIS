import { test } from 'node:test';
import assert from 'node:assert/strict';
import { appendFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, rmdirSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createEventOutbox } from '../event_outbox.mjs';
import { connectNatsWithRetry } from '../nats_client.mjs';

function setup(t, opts = {}) {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-outbox-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const path = join(dir, 'spool.ndjson');
  const nats = { up: true, got: [], fail: () => false, max: 2000 };
  nats.client = {
    connected: () => nats.up,
    maxPayload: () => nats.max,
    publish: async (subject, raw, { msgID }) => {
      await null;
      if (nats.fail(raw)) throw new Error('timeout');
      if (raw.includes('refuse')) throw Object.assign(new Error('bad subject'), { name: 'InvalidSubjectError' });
      nats.got.push({ subject, raw, msgID });
    },
  };
  const logs = [];
  // Retries are started by hand; the timer only has to stay out of the way.
  const make = () => createEventOutbox({ path, client: () => nats.client, retryMs: 5, log: (m) => logs.push(m), ...opts });
  return { path, nats, logs, make, out: make() };
}
const ev = (id) => JSON.stringify({ event_id: id });
const ids = (nats) => nats.got.map((m) => m.msgID);
async function until(fn) {
  for (let i = 0; i < 400 && !fn(); i++) await new Promise((r) => setTimeout(r, 5));
  assert.ok(fn(), 'timed out');
}

test('events go straight out while NATS answers', async (t) => {
  const { path, nats, out } = setup(t);
  out.send('s.stdout', ev('a'));
  out.send('s.completed', ev('b'));
  await until(() => nats.got.length === 2);
  assert.deepEqual(nats.got[0], { subject: 's.stdout', raw: ev('a'), msgID: 'a' });
  assert.equal(existsSync(path), false);
});

test('an outage delays events without a restart, and keeps their order', async (t) => {
  const { path, nats, out } = setup(t);
  out.send('s.stdout', ev('a'));
  await until(() => nats.got.length === 1);
  nats.up = false;
  out.send('s.stdout', ev('b'));
  out.send('s.completed', ev('c'));
  assert.equal(readFileSync(path, 'utf8').trim().split('\n').length, 2);
  await new Promise((r) => setTimeout(r, 30));
  assert.deepEqual(ids(nats), ['a']);
  nats.up = true;
  await until(() => nats.got.length === 3);
  assert.deepEqual(ids(nats), ['a', 'b', 'c']);
  await until(() => readFileSync(path, 'utf8') === '');
  out.send('s.stdout', ev('d'));
  await until(() => nats.got.length === 4);
  assert.equal(readFileSync(path, 'utf8'), '', 'direct again');
});

test('a publish that times out takes everything unconfirmed after it to disk, in order', async (t) => {
  const { nats, out } = setup(t);
  let broken = true;
  nats.fail = () => broken;
  for (const id of ['a', 'b', 'c']) out.send('s.stdout', ev(id));
  await until(() => !broken || nats.got.length === 0);
  await new Promise((r) => setTimeout(r, 20));
  out.send('s.completed', ev('d'));
  broken = false;
  await until(() => nats.got.length === 4);
  assert.deepEqual(ids(nats), ['a', 'b', 'c', 'd']);
});

test('events sent while the file is being delivered come after it', async (t) => {
  const { nats, out } = setup(t, { chunkBytes: 40 });
  nats.up = false;
  for (let i = 0; i < 20; i++) out.send('s.stdout', ev(`old${i}`));
  nats.up = true;
  void out.drain();
  for (let i = 0; i < 20; i++) { out.send('s.stdout', ev(`new${i}`)); await null; }
  await until(() => nats.got.length === 40);
  assert.deepEqual(ids(nats), [...Array(20).keys()].map((i) => `old${i}`).concat([...Array(20).keys()].map((i) => `new${i}`)));
});

test('the next daemon sends what the last one left, past a torn line and foreign records', async (t) => {
  const { path, nats, make } = setup(t);
  appendFileSync(path, `${JSON.stringify({ name: 'Stop', event: {} })}\n${JSON.stringify({ subject: 's.old', event_id: 'bare' })}\n{"subject":"s.x","ra`);
  const out = make();
  out.send('s.completed', ev('é-new'));
  await until(() => nats.got.length === 2);
  assert.deepEqual(ids(nats), ['bare', 'é-new']);
});

test('unconfirmed events are on disk after persist, for a daemon that exits', async (t) => {
  const { path, nats, out } = setup(t);
  nats.client.publish = () => new Promise(() => {});
  out.send('s.completed', ev('a'));
  out.persist();
  assert.equal(JSON.parse(readFileSync(path, 'utf8')).raw, ev('a'));
});

test('an event NATS can never take does not hold up the others', async (t) => {
  const { nats, logs, out } = setup(t);
  nats.up = false;
  out.send('s.stdout', JSON.stringify({ event_id: 'big', line: 'x'.repeat(2000) }));
  out.send('s.completed', ev('a'));
  nats.up = true;
  await until(() => nats.got.length === 1);
  assert.deepEqual(ids(nats), ['a']);
  assert.ok(logs.some((l) => l.includes('larger than NATS accepts')));
});

test('a full file still takes the end of a run', async (t) => {
  const { nats, logs, out } = setup(t, { maxBytes: 100 });
  nats.up = false;
  for (let i = 0; i < 10; i++) out.send('s.stdout', ev(`o${i}`));
  out.send('s.completed', ev('end'));
  nats.up = true;
  await until(() => ids(nats).includes('end'));
  assert.ok(nats.got.length < 10);
  await until(() => logs.some((l) => l.includes('were dropped')));
});

test('an event that only fits without its header, or is refused, does not hold up the others', async (t) => {
  const { nats, out } = setup(t);
  nats.up = false;
  out.send('s.stdout', JSON.stringify({ event_id: 'edge', line: 'x'.repeat(1950) }));
  out.send('s.stdout', ev('refuse'));
  out.send('s.completed', ev('a'));
  nats.up = true;
  await until(() => nats.got.length === 1);
  assert.deepEqual(ids(nats), ['a']);
});

test('the end of a run is shortened, not dropped, when it is too large', async (t) => {
  const { nats, out } = setup(t);
  out.send('s.failed', JSON.stringify({ event_id: 'a', run_id: 'run_1', type: 'failed', status: 'FAILED', error: 'é'.repeat(9000), list: Array(5000).fill('x') }));
  await until(() => nats.got.length === 1);
  const sent = JSON.parse(nats.got[0].raw);
  assert.equal(sent.run_id, 'run_1');
  assert.equal(sent.status, 'FAILED');
  assert.match(sent.error, /^é+ \[cut\]$/);
  assert.equal(nats.got[0].msgID, 'a');
});

test('a run never ends before its own output, whichever publish fails', async (t) => {
  for (const viaDisk of [false, true]) {
    const { nats, out } = setup(t);
    let failures = 2;
    nats.fail = (raw) => raw.includes('"o1"') && failures-- > 0;
    nats.up = !viaDisk;
    for (const id of ['o1', 'o2']) out.send('s.stdout', ev(id));
    out.send('s.completed', ev('end'));
    nats.up = true;
    await until(() => ids(nats).includes('end'));
    assert.ok(ids(nats).indexOf('o1') >= 0 && ids(nats).indexOf('o1') < ids(nats).indexOf('end'), String(ids(nats)));
  }
});

test('a failed write costs no later event, and an unwritable file does not stop the daemon', async (t) => {
  const { path, nats, logs, make, out } = setup(t);
  nats.up = false;
  mkdirSync(path); // cannot be written
  out.send('s.stdout', ev('lost'));
  assert.ok(logs.some((l) => l.includes('cannot write')));
  assert.doesNotThrow(make);
  rmdirSync(path);
  writeFileSync(path, '{"subject":"s.stdout","ra'); // half a line, as a full disk leaves
  out.send('s.completed', ev('end'));
  nats.up = true;
  await until(() => ids(nats).includes('end'));
});

test('what was already delivered does not count towards a full file', async (t) => {
  const { nats, out } = setup(t, { maxBytes: 1000, chunkBytes: 100 });
  nats.up = false;
  for (let i = 0; i < 15; i++) out.send('s.stdout', ev(`old${i}`));
  nats.up = true;
  void out.drain();
  await until(() => nats.got.length >= 10);
  for (let i = 0; i < 5; i++) out.send('s.stdout', ev(`new${i}`));
  await until(() => nats.got.length === 20);
});

test('connecting is retried until NATS is there', async () => {
  let tries = 0;
  const logs = [];
  const client = await connectNatsWithRetry({ url: 'u' }, {
    retryMs: 1, log: (m) => logs.push(m),
    create: async (opts) => { tries += 1; if (tries < 4) throw new Error('refused'); return opts; },
  });
  assert.deepEqual(client, { url: 'u' });
  assert.equal(logs.length, 3);
});
