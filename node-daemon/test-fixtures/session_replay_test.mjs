import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { clipOutput, replayOf, runWithReplay, saysSessionNotFound, sessionIsHere } from '../session_replay.mjs';
import { appendWorkStep } from '../work_steps.mjs';
import { engineCommand } from '../executors/engine_matrix.mjs';

const dispatch = (context) => ({ session_id: 'sess_1', context: { session_replay: 'HISTORY token', ...context } });

test('a blind review never gets the history', () => {
  assert.equal(replayOf(dispatch({})), 'HISTORY token');
  assert.equal(replayOf(dispatch({ context_mode: 'blind_review' })), '');
  assert.equal(replayOf({ ...dispatch({}), session_id: '' }), '');
  assert.equal(replayOf(dispatch({ previous_messages: [{ role: 'user', content: 'x' }] })), '');
  assert.equal(replayOf(dispatch({}), (s) => s.replace('token', '***')), 'HISTORY ***');
});

// A fake engine that remembers its sessions per node.
function engine(sessions, prompts) {
  return (prompt, onEvent, { sessionId, newSession }) => {
    prompts.push(prompt);
    if (!newSession && !sessions.has(sessionId)) onEvent({ kind: 'eof', code: 1, stderrTail: `No conversation found with session ID: ${sessionId}` });
    else onEvent({ kind: 'eof', code: 0 });
    return { newSession };
  };
}

test('the second stage on another node knows what the first one did', () => {
  const nodeA = mkdtempSync(join(tmpdir(), 'node-a-'));
  const nodeB = mkdtempSync(join(tmpdir(), 'node-b-'));
  try {
    appendWorkStep({ baseDir: nodeA, aegisSessionId: 'sess_1', turnId: 'run_1', kind: 'completed', summary: 'exit=0' });
    const go = (baseDir, sessions) => {
      const prompts = [];
      const events = [];
      const why = [];
      runWithReplay({
        start: engine(sessions, prompts), prompt: 'stage two', sessionId: 'sess_1', replay: 'stage one wrote NOTES.md',
        here: sessionIsHere({ baseDir, sessionId: 'sess_1', lastRunId: 'run_1' }), onEvent: (e) => events.push(e), onReplay: (w) => why.push(w),
      });
      return { prompts, events, why };
    };
    const same = go(nodeA, new Set(['sess_1']));
    assert.deepEqual([same.prompts, same.why], [['stage two'], []]);

    const other = go(nodeB, new Set());
    assert.deepEqual(other.prompts, ['stage two\n\nstage one wrote NOTES.md']);
    assert.equal(other.events.length, 1);

    // This node had it, but the engine has dropped it since.
    const expired = go(nodeA, new Set());
    assert.deepEqual(expired.prompts, ['stage two', 'stage two\n\nstage one wrote NOTES.md']);
    assert.deepEqual(expired.events, [{ kind: 'eof', code: 0 }], 'the failed try is not the end of the run');
    assert.equal(expired.why.length, 1);

    // The session went on elsewhere: what this node has is old.
    assert.equal(sessionIsHere({ baseDir: nodeA, sessionId: 'sess_1', lastRunId: 'run_2' }), false);
  } finally {
    rmSync(nodeA, { recursive: true, force: true });
    rmSync(nodeB, { recursive: true, force: true });
  }
});

test('the history is used once, and only for a lost session', () => {
  const run = (event, stopped = false) => {
    let starts = 0;
    const events = [];
    runWithReplay({
      start: (_p, onEvent) => { starts += 1; for (const e of event) onEvent(e); return {}; },
      prompt: 'p', sessionId: 's', replay: 'r', here: true, stopped: () => stopped, onEvent: (e) => events.push(e),
    });
    return [starts, events.at(-1)?.code];
  };
  const lost = { kind: 'eof', code: 1, stderrTail: 'session not found' };
  assert.deepEqual(run([lost]), [2, 1]);
  assert.deepEqual(run([lost], true), [1, 1]);
  assert.deepEqual(run([{ kind: 'eof', code: 1, stderrTail: 'segfault' }]), [1, 1]);
  assert.deepEqual(run([{ kind: 'stdout', line: 'working', tag: 'out' }, lost]), [1, 1]);
});

test('messages of engines about lost sessions', () => {
  assert.ok(saysSessionNotFound('No conversation found with session ID: 1111'));
  assert.ok(saysSessionNotFound('Error: session abc does not exist'));
  assert.ok(!saysSessionNotFound('file not found'));
});

test('a new session does not go on with the latest one', () => {
  assert.deepEqual(engineCommand('agy', 'hi', '', { newSession: true }).args, ['-p', 'hi']);
  assert.deepEqual(engineCommand('qodercli', 'hi', '', { newSession: true }).args, ['-p', 'hi']);
});

test('a clipped output keeps its last 400 characters', () => {
  const end = 'e'.repeat(388) + 'exit code 12';
  assert.ok(clipOutput('s'.repeat(9000) + end).endsWith(end));
  assert.equal(clipOutput('short'), 'short');
});
