// node-daemon/test-fixtures/coding_agent_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { buildCodingAgentCommand } from '../executors/coding_agent.mjs';

test('claude: fresh session uses --continue, resumed uses --resume <id>', () => {
  assert.deepEqual(buildCodingAgentCommand('claude', 'hi', ''), {
    command: 'claude', args: ['-p', '--continue', 'hi'],
  });
  assert.deepEqual(buildCodingAgentCommand('claude', 'hi', 'ses_abc'), {
    command: 'claude', args: ['-p', '--resume', 'ses_abc', 'hi'],
  });
});

test('codex: fresh uses resume --last, resumed uses resume <id>', () => {
  assert.deepEqual(buildCodingAgentCommand('codex', 'hi', ''), {
    command: 'codex', args: ['exec', 'resume', '--last', 'hi'],
  });
  assert.deepEqual(buildCodingAgentCommand('codex', 'hi', 'ses_abc'), {
    command: 'codex', args: ['exec', 'resume', 'ses_abc', 'hi'],
  });
});

test('agy: fresh uses --continue -p, resumed uses --conversation <id> -p', () => {
  assert.deepEqual(buildCodingAgentCommand('agy', 'hi', ''), {
    command: 'agy', args: ['--continue', '-p', 'hi'],
  });
  assert.deepEqual(buildCodingAgentCommand('agy', 'hi', 'ses_abc'), {
    command: 'agy', args: ['--conversation', 'ses_abc', '-p', 'hi'],
  });
});

test('qodercli: fresh uses -p --continue, resumed uses -p --resume <id>', () => {
  assert.deepEqual(buildCodingAgentCommand('qodercli', 'hi', ''), {
    command: 'qodercli', args: ['-p', '--continue', 'hi'],
  });
  assert.deepEqual(buildCodingAgentCommand('qodercli', 'hi', 'ses_abc'), {
    command: 'qodercli', args: ['-p', '--resume', 'ses_abc', 'hi'],
  });
});

test('codex: --sandbox switches to codex exec --sandbox <mode> <prompt>', () => {
  assert.deepEqual(
    buildCodingAgentCommand('codex', 'review', '', { args: ['--sandbox', 'read-only'] }),
    { command: 'codex', args: ['exec', '--sandbox', 'read-only', 'review'] },
  );
  assert.deepEqual(
    buildCodingAgentCommand('codex', 'review', 'ses_abc', { args: ['--sandbox', 'read-only'] }),
    { command: 'codex', args: ['exec', '--sandbox', 'read-only', 'review'] },
  );
});

test('unknown engine falls back to claude', () => {
  assert.equal(buildCodingAgentCommand('bogus', 'hi', '').command, 'claude');
});
