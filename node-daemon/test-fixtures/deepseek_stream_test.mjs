import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { runDeepSeek } from '../executors/deepseek.mjs';

// Tokens are fragments, not lines. Sent as lines, the gateway puts a newline
// after each one and a fenced result block no longer parses.
test('deepseek tokens are streamed as deltas', async () => {
  const tokens = ['``', '`aegis', '-output\n{"summary":', '"ok"}\n``', '`'];
  const server = createServer((req, res) => {
    if (!req.url.endsWith('/chat/completions')) {
      res.end(JSON.stringify({ data: [{ id: 'deepseek-chat' }] }));
      return;
    }
    for (const content of tokens) res.write(`data: ${JSON.stringify({ choices: [{ delta: { content } }] })}\n\n`);
    res.end('data: [DONE]\n\n');
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const dir = mkdtempSync(join(tmpdir(), 'ds-'));
  const saved = { key: process.env.DEEPSEEK_API_KEY, base: process.env.DEEPSEEK_BASE_URL };
  process.env.DEEPSEEK_API_KEY = 'test';
  process.env.DEEPSEEK_BASE_URL = `http://127.0.0.1:${server.address().port}`;
  try {
    const events = [];
    await runDeepSeek('hi', (e) => events.push(e), { sessionsDir: dir });
    const deltas = events.filter((e) => e.event?.type === 'run.output.delta').map((e) => e.event.text);
    assert.deepEqual(deltas, tokens, JSON.stringify(events));
  } finally {
    server.close();
    rmSync(dir, { recursive: true, force: true });
    for (const [name, v] of [['DEEPSEEK_API_KEY', saved.key], ['DEEPSEEK_BASE_URL', saved.base]]) {
      if (v === undefined) delete process.env[name];
      else process.env[name] = v;
    }
  }
});
