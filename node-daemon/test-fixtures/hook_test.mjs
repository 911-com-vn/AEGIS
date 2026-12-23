import { test } from 'node:test';
import assert from 'node:assert/strict';
import { handleUserPromptSubmit, handleStop } from '../interceptors/hook.mjs';

test('malformed submit does not throw', () => {
  const r = handleUserPromptSubmit(null, { dossier: 'd' });
  assert.equal(r.injected, false);
  assert.equal(r.stdoutJson.continue, true);
});

test('malformed stop does not throw', () => {
  const events = [];
  handleStop('nope', { onEvent: (e) => events.push(e) });
  assert.equal(events[0].event.direction, 'response');
  assert.deepEqual(events[0].event.messages, []);
});

test('submit appends to prompt string', () => {
  const r = handleUserPromptSubmit({ prompt: 'hello' }, { dossier: 'x' });
  assert.equal(r.injected, true);
  assert.ok(r.stdoutJson.updatedPrompt.endsWith('</aegis-context>'));
  assert.equal(r.messages[0].role, 'user');
});

test('stop extracts Claude Code last_assistant_message and redacts PII', () => {
  const events = [];
  handleStop(
    { hook_event_name: 'Stop', last_assistant_message: 'AEGIS_CLAUDE_OK contact alice@example.com' },
    { onEvent: (e) => events.push(e) },
  );
  assert.equal(events.length, 1);
  assert.deepEqual(events[0].event.messages, [
    { role: 'assistant', content: 'AEGIS_CLAUDE_OK contact ***' },
  ]);
});
