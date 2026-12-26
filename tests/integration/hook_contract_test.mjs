// The Claude Code hook path without a live Claude: run the exact command the
// settings file registers, the way Claude runs it (a shell, JSON on stdin,
// JSON read from stdout), and check what the model would then be sent.
// live_claude_hook_test.mjs covers the real CLI and stays opt-in.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { writeHooksFile } from '../../node-daemon/interceptors/hook.mjs';
import { appendContext } from '../../node-daemon/interceptors/append_context.mjs';

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aegis-hook-'));
test.after(() => fs.rmSync(dir, { recursive: true, force: true }));
const settings = JSON.parse(fs.readFileSync(writeHooksFile(dir), 'utf8'));
const feed = path.join(dir, 'events.jsonl');

function runHook(event, payload) {
  const [{ hooks: [{ type, command }] }] = settings.hooks[event];
  assert.equal(type, 'command');
  const r = spawnSync('sh', ['-c', command], {
    input: JSON.stringify({ session_id: 's1', transcript_path: '', cwd: dir, hook_event_name: event, ...payload }),
    env: { PATH: process.env.PATH, AEGIS_DOSSIER: 'dossier-1', AEGIS_HOOK_EVENTS: feed },
    encoding: 'utf8',
  });
  assert.equal(r.status, 0, r.stderr);
  return r.stdout;
}

test('UserPromptSubmit returns the dossier as additional context', () => {
  const out = JSON.parse(runHook('UserPromptSubmit', { prompt: 'hello' }));
  assert.equal(out.continue, true);
  assert.equal(out.hookSpecificOutput.hookEventName, 'UserPromptSubmit');
  assert.equal(out.hookSpecificOutput.additionalContext, '<aegis-context>dossier-1</aegis-context>');
});

test('both hooks reach the event feed the daemon tails', () => {
  fs.rmSync(feed, { force: true });
  runHook('UserPromptSubmit', { prompt: 'hello' });
  runHook('Stop', { last_assistant_message: 'done' });
  const names = fs.readFileSync(feed, 'utf8').trim().split('\n').map((l) => JSON.parse(l).name);
  assert.deepEqual(names, ['UserPromptSubmit', 'Stop']);
});

// Providers cache by prefix, so a request is served from cache as far as it
// repeats the one before. hitRate is the share of the previous request that
// the next one still starts with; without injection it is 1.
function hitRate(requests) {
  let kept = 0;
  let total = 0;
  for (let i = 1; i < requests.length; i++) {
    const [prev, next] = [requests[i - 1], requests[i]].map((r) => r.map((m) => `${m.role}\n${m.content}\n`).join(''));
    let same = 0;
    while (same < prev.length && prev[same] === next[same]) same++;
    kept += same;
    total += prev.length;
  }
  return kept / total;
}
const system = { role: 'system', content: 'sys '.repeat(200) };
const prompts = ['first question', 'second question', 'third question'];

test('prompt cache hit rate does not drop on the hook path', () => {
  const plain = [];
  const injected = [];
  const plainHistory = [system];
  const history = [system];
  for (const prompt of prompts) {
    // Claude keeps additionalContext in its transcript, so it stays in place on
    // later turns.
    const { additionalContext } = JSON.parse(runHook('UserPromptSubmit', { prompt })).hookSpecificOutput;
    plainHistory.push({ role: 'user', content: prompt });
    history.push({ role: 'user', content: `${prompt}\n${additionalContext}` });
    plain.push([...plainHistory]);
    injected.push([...history]);
    plainHistory.push({ role: 'assistant', content: 'answer' });
    history.push({ role: 'assistant', content: 'answer' });
  }
  assert.equal(hitRate(plain), 1);
  assert.ok(hitRate(injected) >= hitRate(plain), `hit rate fell to ${hitRate(injected)}`);
});

// The proxy sees the client's own history, which never holds the dossier. It
// adds it to the last user message only, so on the next turn that message
// reverts and everything after it misses the cache. startProxy has no
// production caller; this has to pass before it gets one.
test('prompt cache hit rate does not drop on the proxy path', { todo: 'proxy moves the dossier each turn' }, () => {
  const history = [system];
  const requests = [];
  for (const prompt of prompts) {
    history.push({ role: 'user', content: prompt });
    requests.push(appendContext(history, 'dossier-1').messages);
    history.push({ role: 'assistant', content: 'answer' });
  }
  assert.equal(hitRate(requests), 1);
});
