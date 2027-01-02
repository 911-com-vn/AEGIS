import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, writeFile, appendFile, truncate, rm, stat } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { scanJsonlIncremental, pairToolEvents } from '../incremental_jsonl_scanner.mjs';

const KIB = 1024;
const jsonlLine = (seq, pad = 0) => JSON.stringify({ type: 'event', seq, pad: 'x'.repeat(pad) });
const numberedLines = (from, count, pad = 64) => Array.from({ length: count }, (_, i) => jsonlLine(from + i, pad));
const seqs = (scan) => scan.records.map((r) => r.seq);
const toolCall = (id) => (id ? { type: 'tool_call', tool_call_id: id } : { type: 'tool_call' });
const toolResult = (id) => (id ? { type: 'tool_result', tool_call_id: id } : { type: 'tool_result' });

async function makeFile(t, lines) {
  const dir = await mkdtemp(join(tmpdir(), 'aegis-jsonl-scan-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const file = join(dir, 'events.jsonl');
  await writeFile(file, lines.map((line) => `${line}\n`).join(''));
  return file;
}

test('initial scan parses every line and reports a dual-window checkpoint', async (t) => {
  const file = await makeFile(t, numberedLines(1, 3, 0));
  const scan = await scanJsonlIncremental(file);
  assert.equal(scan.rewound, false);
  assert.deepEqual(seqs(scan), [1, 2, 3]);
  assert.equal(scan.bytesRead, (await stat(file)).size);
  assert.deepEqual(Object.keys(scan.checkpoint).sort(), ['offset', 'prefixWindowHash', 'tailWindowHash']);
  assert.equal(scan.checkpoint.offset, scan.bytesRead);
  assert.match(scan.checkpoint.prefixWindowHash, /^[0-9a-f]{64}$/);
  assert.match(scan.checkpoint.tailWindowHash, /^[0-9a-f]{64}$/);
});

test('incremental append on a 10,000-line file reads only the appended bytes', async (t) => {
  const file = await makeFile(t, numberedLines(0, 10000));
  const first = await scanJsonlIncremental(file);
  assert.equal(first.records.length, 10000);
  assert.equal(first.rewound, false);
  const sizeBefore = first.checkpoint.offset;
  assert.ok(sizeBefore > 512 * KIB, `fixture too small: ${sizeBefore}`);
  const appended = `${numberedLines(10000, 5).join('\n')}\n`;
  await appendFile(file, appended);
  const second = await scanJsonlIncremental(file, first.checkpoint);
  assert.equal(second.rewound, false);
  assert.equal(second.bytesRead, Buffer.byteLength(appended));
  assert.ok(second.bytesRead + second.windowBytesRead < 16 * KIB,
    `read ${second.bytesRead + second.windowBytesRead} bytes`);
  assert.deepEqual(seqs(second), [10000, 10001, 10002, 10003, 10004]);
  assert.equal(second.checkpoint.offset, sizeBefore + Buffer.byteLength(appended));
  const third = await scanJsonlIncremental(file, second.checkpoint); // nothing appended since
  assert.equal(third.rewound, false);
  assert.equal(third.bytesRead, 0);
  assert.deepEqual(third.records, []);
});

test('rotation to a different file rewinds to byte 0', async (t) => {
  const file = await makeFile(t, numberedLines(0, 200));
  const first = await scanJsonlIncremental(file);
  await writeFile(file, `${numberedLines(1000, 300, 16).join('\n')}\n`);
  const size = (await stat(file)).size;
  const second = await scanJsonlIncremental(file, first.checkpoint);
  assert.equal(second.rewound, true);
  assert.equal(second.bytesRead, size);
  assert.equal(second.records.length, 300);
  assert.equal(second.records[0].seq, 1000);
  assert.equal(second.checkpoint.offset, size);
});

test('rewrite that keeps the 4KiB prefix but changes the tail window rewinds', async (t) => {
  const shared = numberedLines(0, 100);
  const file = await makeFile(t, [...shared, ...numberedLines(500, 400)]);
  const first = await scanJsonlIncremental(file);
  await writeFile(file, `${[...shared, ...numberedLines(900, 400)].join('\n')}\n`);
  const second = await scanJsonlIncremental(file, first.checkpoint);
  assert.equal(second.rewound, true);
  assert.equal(second.records.length, 500);
  assert.equal(second.records[100].seq, 900);
});

test('truncation below the checkpoint offset rewinds to byte 0', async (t) => {
  const file = await makeFile(t, numberedLines(0, 200));
  const first = await scanJsonlIncremental(file);
  const lineBytes = Buffer.byteLength(`${jsonlLine(0, 64)}\n`);
  await truncate(file, lineBytes * 2);
  const second = await scanJsonlIncremental(file, first.checkpoint);
  assert.equal(second.rewound, true);
  assert.deepEqual(seqs(second), [0, 1]);
  assert.equal(second.checkpoint.offset, lineBytes * 2);
});

test('partial trailing line is held back and completed on the next scan', async (t) => {
  const file = await makeFile(t, numberedLines(1, 2, 0));
  const completeBytes = Buffer.byteLength(`${jsonlLine(1, 0)}\n${jsonlLine(2, 0)}\n`);
  const head = '{"type":"event","seq":3,"pad":"xx';
  const rest = 'xxxx"}\n';
  await appendFile(file, head);
  const first = await scanJsonlIncremental(file);
  assert.deepEqual(seqs(first), [1, 2]);
  assert.equal(first.checkpoint.offset, completeBytes);
  assert.equal(first.partialBytes, Buffer.byteLength(head));
  await appendFile(file, rest);
  const second = await scanJsonlIncremental(file, first.checkpoint);
  assert.equal(second.rewound, false);
  assert.deepEqual(seqs(second), [3]);
  assert.equal(second.records[0].pad, 'xxxxxx');
  assert.equal(second.checkpoint.offset, completeBytes + Buffer.byteLength(head + rest));
  assert.equal(second.partialBytes, 0);
});

test('blank and malformed lines are skipped without consuming the scan', async (t) => {
  const file = await makeFile(t, [jsonlLine(1), 'not json at all', '', jsonlLine(2)]);
  const scan = await scanJsonlIncremental(file);
  assert.deepEqual(seqs(scan), [1, 2]);
  assert.equal(scan.malformed, 1);
  assert.equal(scan.rewound, false);
});

function pairFixture(keyed, count) {
  const events = [];
  for (let i = 0; i < count; i += 2) {
    const call = { type: 'tool_call', name: 'read_file', index: i };
    const res = { type: 'tool_result', ok: true, index: i + 1 };
    if (keyed) call.tool_call_id = res.tool_call_id = `call_${i}`;
    events.push(call, res);
  }
  return events;
}

for (const keyed of [true, false]) {
  test(`pairToolEvents pairs 10,000 ${keyed ? 'keyed' : 'unkeyed FIFO'} events in under 50ms`, () => {
    const events = pairFixture(keyed, 10000);
    pairToolEvents(events.slice(0, 200)); // JIT warm-up, not measured
    const started = performance.now();
    const { pairs, unmatchedCalls, unmatchedResults } = pairToolEvents(events);
    const elapsedMs = performance.now() - started;
    assert.equal(pairs.length, 5000);
    pairs.forEach((pair, i) => assert.deepEqual([pair.call.index, pair.result.index], [i * 2, i * 2 + 1]));
    assert.deepEqual(unmatchedCalls, []);
    assert.deepEqual(unmatchedResults, []);
    assert.ok(elapsedMs < 50, `pairing took ${elapsedMs.toFixed(2)}ms`);
  });
}

test('pairToolEvents matches keyed results by id and unkeyed results in FIFO order', () => {
  // Two keyed calls interleaved with two unkeyed calls; results arrive as b, unkeyed, a, unkeyed.
  const events = [toolCall('a'), toolCall(), toolCall('b'), toolCall(), toolResult('b'), toolResult(), toolResult('a'), toolResult()];
  const { pairs, unmatchedCalls, unmatchedResults } = pairToolEvents(events);
  assert.deepEqual(pairs, [
    { call: events[2], result: events[4] },
    { call: events[1], result: events[5] },
    { call: events[0], result: events[6] },
    { call: events[3], result: events[7] },
  ]);
  assert.deepEqual(unmatchedCalls, []);
  assert.deepEqual(unmatchedResults, []);
});

test('pairToolEvents reports orphan calls and results and ignores other event types', () => {
  // The orphan result arrives while no unkeyed call is pending, so it stays unmatched.
  const events = [toolCall('k'), toolResult(), toolResult('late'), { type: 'assistant_text' }, null, toolCall(), toolCall('late')];
  const { pairs, unmatchedCalls, unmatchedResults } = pairToolEvents(events);
  assert.deepEqual(pairs, [{ call: events[6], result: events[2] }]);
  assert.deepEqual(unmatchedCalls, [events[0], events[5]]);
  assert.deepEqual(unmatchedResults, [events[1]]);
});
