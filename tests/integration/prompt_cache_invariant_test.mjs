import { test } from 'node:test';
import assert from 'node:assert/strict';
import { appendContext } from '../../node-daemon/interceptors/append_context.mjs';

const TAG_OPEN = '<aegis-context>';
const TAG_CLOSE = '</aegis-context>';

test('appends dossier to last user string content; leaves system untouched', () => {
  const input = [
    { role: 'system', content: 'you are a bot' },
    { role: 'user', content: 'first' },
    { role: 'assistant', content: 'ok' },
    { role: 'user', content: 'second' },
  ];
  const frozenSystem = input[0].content;
  const { messages, injected } = appendContext(input, 'dossier-1');
  assert.equal(injected, true);
  assert.equal(messages[0].content, frozenSystem);
  assert.equal(messages[0].content.includes(TAG_OPEN), false);
  assert.ok(messages[3].content.startsWith('second'));
  assert.ok(messages[3].content.endsWith(TAG_CLOSE));
  assert.ok(messages[3].content.includes(`${TAG_OPEN}dossier-1${TAG_CLOSE}`));
  assert.equal(input[3].content, 'second');
});

test('appends to last text part of array content', () => {
  const { messages, injected } = appendContext([
    { role: 'user', content: [{ type: 'image', url: 'x' }, { type: 'text', text: 'hello' }] },
  ], 'd');
  assert.equal(injected, true);
  const parts = messages[0].content;
  assert.equal(parts[0].url, 'x');
  assert.ok(parts[1].text.endsWith(TAG_CLOSE));
});

test('no user message → injected false, system unchanged', () => {
  const input = [{ role: 'system', content: 'sys' }];
  const { messages, injected } = appendContext(input, 'd');
  assert.equal(injected, false);
  assert.equal(messages[0].content, 'sys');
});
