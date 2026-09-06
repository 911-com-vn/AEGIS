// node-daemon/test-fixtures/wrapper_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseTurnEvent, newTurnEvent } from '../interceptors/wrapper.mjs';

test('parseTurnEvent handles valid JSONL line', () => {
  const line = JSON.stringify({
    turn_id: 'trn_01J7Z8',
    run_id: 'run_01J7Z8',
    task_id: 'tsk_01J7Z8',
    workspace_id: 'ws_test',
    engine: 'mock-inline',
    direction: 'response',
    messages: [{ role: 'assistant', content: 'hello world' }],
    files_touched: [],
    tokens: { in: 10, out: 5 },
    can_inject: true,
  });
  const ev = parseTurnEvent(line);
  assert.equal(ev.engine, 'mock-inline');
  assert.equal(ev.can_inject, true);
  assert.equal(ev.messages[0].content, 'hello world');
});

test('parseTurnEvent returns null on malformed line', () => {
  const ev = parseTurnEvent('not valid json');
  assert.equal(ev, null);
});

test('newTurnEvent generates a ULID-shaped turn_id', () => {
  const ev = newTurnEvent({
    runId: 'run_x', taskId: 'tsk_x', workspaceId: 'ws_x', engine: 'mock-inline',
    direction: 'request',
  });
  assert.match(ev.turn_id, /^trn_[0-9A-HJKMNP-TV-Z]{26}$/);
  assert.equal(ev.engine, 'mock-inline');
});
