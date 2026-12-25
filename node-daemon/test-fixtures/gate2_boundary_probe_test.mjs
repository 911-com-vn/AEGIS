import { test } from 'node:test';
import assert from 'node:assert/strict';
import { runACPAgent } from '../executors/acp.mjs';
import { isPathInsideWorkspace } from '../workspace_sandbox_guard.mjs';
import { createWorktreeTrustStore } from '../worktree_trust.mjs';

function waitForTerminal(events, timeoutMs = 4000) {
  return new Promise((resolve, reject) => {
    const start = Date.now();
    const tick = () => {
      const term = events.find((e) => e.kind === 'eof' || e.kind === 'failed');
      if (term) return resolve(term);
      if (Date.now() - start > timeoutMs) {
        return reject(new Error('timed out waiting for terminal event: ' + JSON.stringify(events)));
      }
      setTimeout(tick, 15);
    };
    tick();
  });
}

test('Gate 2 regression: runACPAgent skipOversized=true skips chunked oversized NDJSON line without failing', async () => {
  const script = `
    const rl = require('readline').createInterface({ input: process.stdin });
    rl.on('line', (line) => {
      const m = JSON.parse(line);
      if (m.method === 'initialize') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { protocolVersion: 1 } }) + '\\n');
      } else if (m.method === 'session/new') {
        process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { sessionId: 's_chunk_skip' } }) + '\\n');
      } else if (m.method === 'session/prompt') {
        const big = JSON.stringify({
          jsonrpc: '2.0',
          method: 'session/update',
          params: { update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'x'.repeat(1200) } } },
        }) + '\\n';
        process.stdout.write(big.slice(0, 700));
        setTimeout(() => {
          process.stdout.write(big.slice(700));
          process.stdout.write(JSON.stringify({
            jsonrpc: '2.0',
            method: 'session/update',
            params: { update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'AFTER_CHUNKED_SKIP' } } },
          }) + '\\n');
          process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: m.id, result: { stopReason: 'end_turn' } }) + '\\n');
        }, 20);
      }
    });
  `;
  const events = [];
  runACPAgent('hi', (e) => events.push(e), {
    command: process.execPath,
    args: ['-e', script],
    maxLineBytes: 512,
    skipOversized: true,
  });
  const term = await waitForTerminal(events);
  assert.equal(term.kind, 'eof');
  assert.equal(term.code, 0);
  assert.ok(events.some((e) => e.event?.category === 'oversized_record'));
  assert.ok(events.some((e) => e.event?.text === 'AFTER_CHUNKED_SKIP'));
});

test('Gate 2 regression: workspace_sandbox_guard handles Windows mixed casing, drive roots, and traversal', () => {
  assert.equal(isPathInsideWorkspace('C:\\AEGIS', '..\\other'), false);
  assert.equal(isPathInsideWorkspace('C:\\AEGIS', 'C:\\AEGIS2\\foo'), false);
  if (process.platform === 'win32') {
    assert.equal(isPathInsideWorkspace('c:\\AEGIS', 'C:\\AEGIS\\node-daemon'), true);
    assert.equal(isPathInsideWorkspace('C:\\AEGIS', 'C:\\aegis\\node-daemon'), true);
    assert.equal(isPathInsideWorkspace('C:\\', 'C:\\sub'), true);
  }
});

test('Gate 2 regression: worktree_trust normalizes path separators and trailing slashes', () => {
  if (process.platform === 'win32') {
    const store1 = createWorktreeTrustStore(['C:/AEGIS/repo']);
    assert.equal(store1.canRunSetupHooks('C:\\AEGIS\\repo'), true);
    const store2 = createWorktreeTrustStore(['C:\\AEGIS\\repo\\']);
    assert.equal(store2.canRunSetupHooks('C:\\AEGIS\\repo'), true);
  } else {
    const store = createWorktreeTrustStore(['/tmp/aegis/repo/']);
    assert.equal(store.canRunSetupHooks('/tmp/aegis/repo'), true);
  }
});
