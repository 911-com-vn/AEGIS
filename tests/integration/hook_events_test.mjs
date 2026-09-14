// tests/integration/hook_events_test.mjs - the hook-originated event feed (11.5.2):
// the container hook writes {name,payload} JSONL under the sessions volume and the
// daemon tails + maps it into the envelope. Before this, a hook Stop died inside
// the container and never reached the run stream.
//
// Run: node --test tests/integration/hook_events_test.mjs

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, appendFileSync, rmSync, readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { handleHookEventLine, startHookEventTail } from '../../node-daemon/hook_events.mjs';

test('a Stop hook line becomes a turn_event through emitTurn', () => {
  const seen = [];
  const got = handleHookEventLine(
    JSON.stringify({ name: 'Stop', payload: { messages: [{ role: 'user', content: 'x' }] } }),
    { engine: 'claude', runId: 'r1', taskId: 't1', workspaceId: 'w1', emitTurn: (ev) => seen.push(ev) },
  );
  assert.equal(got, true);
  assert.equal(seen.length, 1);
  const ev = seen[0];
  assert.equal(ev.direction, 'response');
  assert.equal(ev.can_inject, true);
  assert.equal(ev.can_block, false);
});

test('an unknown hook name is skipped, never fatal', () => {
  let called = 0;
  const got = handleHookEventLine(JSON.stringify({ name: 'SessionStart', payload: {} }), { emitTurn: () => { called += 1; } });
  assert.equal(got, false);
  assert.equal(called, 0);
});

test('a malformed line is skipped safely', () => {
  assert.equal(handleHookEventLine('not-json', { emitTurn: () => {} }), false);
  assert.equal(handleHookEventLine('', { emitTurn: () => {} }), false);
});

test('the tail reads appended lines and survives a torn write', async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-hookev-'));
  const file = join(dir, 'e.ndjson');
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const got = [];
  const tail = startHookEventTail(file, { onLine: (l) => got.push(JSON.parse(l).name), pollMs: 10 });

  // two complete lines
  appendFileSync(file, JSON.stringify({ name: 'Stop', payload: {} }) + '\n');
  appendFileSync(file, JSON.stringify({ name: 'UserPromptSubmit', payload: {} }) + '\n');
  // a torn line: half now, completed later - read only once whole
  const torn = JSON.stringify({ name: 'AgentCompletion', payload: {} }) + '\n';
  appendFileSync(file, torn.slice(0, 14));
  await new Promise((res) => setTimeout(res, 60));
  appendFileSync(file, torn.slice(14));

  await new Promise((res) => setTimeout(res, 160));
  tail.stop();
  assert.deepEqual(got, ['Stop', 'UserPromptSubmit', 'AgentCompletion']);
});

test('the daemon wires the hook event feed (source binding)', () => {
  const src = readFileSync(join(import.meta.dirname, '..', '..', 'node-daemon', 'daemon.mjs'), 'utf8');
  assert.ok(src.includes('startHookEventTail'), 'daemon does not tail the hook feed');
  assert.ok(src.includes('AEGIS_HOOK_EVENTS'), 'daemon does not pass the hook feed path');
  assert.ok(src.includes('handleHookEventLine'), 'daemon does not map hook lines');
});
