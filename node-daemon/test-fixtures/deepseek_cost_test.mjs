import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { runDeepSeek } from '../executors/deepseek.mjs';
import { deepseekCostUSD } from '../executors/deepseek_pricing.mjs';

const usage = { prompt_tokens: 1_000_000, completion_tokens: 1_000_000 };

test('the price is the peak one, and unknown models cost as much as the dearest', () => {
  assert.equal(deepseekCostUSD('deepseek-flash', usage, {}), 1.5);
  assert.equal(deepseekCostUSD('deepseek-v4-pro', usage, {}), 5.28);
  assert.equal(deepseekCostUSD('something-new', usage, {}), 5.28);
  assert.equal(deepseekCostUSD('deepseek-flash', usage, { DEEPSEEK_PRICE_INPUT_PER_1M: '0.1', DEEPSEEK_PRICE_OUTPUT_PER_1M: '0.2' }), 0.3);
  // A bad override must not turn the ceiling off.
  assert.equal(deepseekCostUSD('deepseek-flash', usage, { DEEPSEEK_PRICE_INPUT_PER_1M: 'free', DEEPSEEK_PRICE_OUTPUT_PER_1M: '-1' }), 1.5);
});

async function run(chunks, { end = true } = {}) {
  const bodies = [];
  const server = createServer((req, res) => {
    if (!req.url.endsWith('/chat/completions')) return res.end(JSON.stringify({ data: [{ id: 'deepseek-flash' }] }));
    let body = '';
    req.on('data', (c) => { body += c; });
    req.on('end', () => {
      bodies.push(JSON.parse(body));
      for (const c of chunks) res.write(`data: ${JSON.stringify(c)}\n\n`);
      if (end) res.end('data: [DONE]\n\n');
      else setTimeout(() => res.destroy(), 20);
    });
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const dir = mkdtempSync(join(tmpdir(), 'ds-'));
  const saved = { key: process.env.DEEPSEEK_API_KEY, base: process.env.DEEPSEEK_BASE_URL };
  process.env.DEEPSEEK_API_KEY = 'test';
  process.env.DEEPSEEK_BASE_URL = `http://127.0.0.1:${server.address().port}`;
  try {
    const events = [];
    await runDeepSeek('x'.repeat(4000), (e) => events.push(e), { sessionsDir: dir, model: 'deepseek-flash' });
    return { events, bodies };
  } finally {
    server.close();
    rmSync(dir, { recursive: true, force: true });
    for (const [name, v] of [['DEEPSEEK_API_KEY', saved.key], ['DEEPSEEK_BASE_URL', saved.base]]) {
      if (v === undefined) delete process.env[name];
      else process.env[name] = v;
    }
  }
}

const costs = (events) => events.filter((e) => e.event?.cost_usd !== undefined).map((e) => e.event);
const text = { choices: [{ delta: { content: 'y'.repeat(400) } }] };

test('a run reports its cost once, before it ends', async () => {
  const { events, bodies } = await run([text, { choices: [], usage: { prompt_tokens: 100_000, completion_tokens: 10_000 } }]);
  assert.deepEqual(bodies[0].stream_options, { include_usage: true });
  assert.equal(costs(events).length, 1);
  assert.equal(costs(events)[0].type, 'run.note');
  assert.equal(costs(events)[0].cost_usd, 0.042);
  assert.equal(events.at(-1).kind, 'eof');
});

test('a run that breaks off is still charged, from an estimate', async () => {
  const { events } = await run([text], { end: false });
  assert.equal(events.at(-1).kind, 'error');
  const [note] = costs(events);
  assert.ok(note.cost_usd > 0, JSON.stringify(events));
});

test('a stream that breaks before any text stays retryable', async () => {
  const { events } = await run([], { end: false });
  assert.deepEqual(events.map((e) => e.kind), ['error']);
});
