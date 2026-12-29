// node-daemon/test-fixtures/wrapper_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseTurnEvent, newTurnEvent, parseClaudeStreamLine } from '../interceptors/wrapper.mjs';
import { createSecretScrubber } from '../secret_scrub.mjs';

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

test('parseClaudeStreamLine scrubs before it shortens: half a secret is not found later', () => {
  const secret = 'sk-ant-0123456789abcdef';
  const scrub = createSecretScrubber([{ name: 'K', value: secret }]);
  const said = JSON.stringify({ type: 'assistant', message: { content: [{ type: 'tool_use', name: 'Bash', input: { command: 'x'.repeat(190) + secret } }] } });
  assert.doesNotMatch(parseClaudeStreamLine(said, scrub)[0].input, /sk-ant/);
  const failed = JSON.stringify({ type: 'user', message: { content: [{ type: 'tool_result', is_error: true, content: 'x'.repeat(230) + secret }] } });
  assert.doesNotMatch(parseClaudeStreamLine(failed, scrub)[0].detail, /sk-ant/);
});

test('parseClaudeStreamLine passes on what a tool answered, scrubbed', () => {
  const scrub = createSecretScrubber([{ name: 'K', value: 'sk-ant-0123456789abcdef' }]);
  const line = JSON.stringify({ type: 'user', message: { content: [{ type: 'tool_result', content: [{ type: 'text', text: 'key sk-ant-0123456789abcdef\nexit status 3' }, { type: 'image', source: { data: 'x'.repeat(99) } }] }] } });
  const [item, ...rest] = parseClaudeStreamLine(line, scrub);
  assert.equal(rest.length, 0);
  assert.equal(item.kind, 'tool_result');
  assert.equal(item.is_error, false);
  assert.match(item.output, /exit status 3\n\[image\]$/);
  assert.doesNotMatch(item.output, /sk-ant/);
});

test('parseClaudeStreamLine extracts init, tool_use, text delta, and result', () => {
  const init = parseClaudeStreamLine(JSON.stringify({ type: 'system', subtype: 'init', model: 'claude-sonnet-4-6', tools: ['Read', 'Grep'] }));
  assert.equal(init.length, 1);
  assert.match(init[0].detail, /claude-sonnet-4-6/);

  const asst = parseClaudeStreamLine(JSON.stringify({
    type: 'assistant',
    message: {
      content: [
        { type: 'tool_use', name: 'Read', input: { file_path: '/app/workspaces/cmd/gatewayd/main.go' } },
        { type: 'text', text: 'Inspecting gatewayd routes...' },
      ],
    },
  }));
  assert.equal(asst.length, 2);
  assert.deepEqual(asst[0], { kind: 'tool_use', tool: 'Read', input: '/app/workspaces/cmd/gatewayd/main.go' });
  assert.deepEqual(asst[1], { kind: 'delta', text: 'Inspecting gatewayd routes...' });

  const res = parseClaudeStreamLine(JSON.stringify({ type: 'result', num_turns: 3, duration_ms: 12400, total_cost_usd: 0.0421, result: 'Done!',
    usage: { input_tokens: 4, cache_read_input_tokens: 90, cache_creation_input_tokens: 'x' } }));
  assert.deepEqual(res[0].prompt_tokens, { uncached: 4, cache_read: 90, cache_write: 0 });
  assert.equal(res[0].kind, 'note');
  assert.match(res[0].detail, /turns=3/);
  assert.equal(res[1].kind, 'result_text');
  assert.equal(res[1].text, 'Done!');
});
