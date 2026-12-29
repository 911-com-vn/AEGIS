import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { runDeepSeek } from '../executors/deepseek.mjs';

const OVERFLOW = JSON.stringify({ error: { message: "This model's maximum context length is 20000 tokens. However, you requested 40000 tokens." } });

// A provider that refuses conversations above `limit` characters.
async function withProvider(limit, fn) {
  const chats = [];
  const summaries = [];
  const server = createServer(async (req, res) => {
    if (!req.url.endsWith('/chat/completions')) return res.end(JSON.stringify({ data: [{ id: 'deepseek-chat' }] }));
    let raw = '';
    for await (const c of req) raw += c;
    const body = JSON.parse(raw);
    if (!body.stream) {
      summaries.push(body);
      return res.end(JSON.stringify({ choices: [{ message: { content: '## Goal\nfix the total\n## Critical context\nNOTES.md' } }], usage: { prompt_tokens: 1000, completion_tokens: 100 } }));
    }
    chats.push(body.messages);
    if (JSON.stringify(body.messages).length > limit) {
      res.statusCode = 400;
      return res.end(OVERFLOW);
    }
    res.write(`data: ${JSON.stringify({ choices: [{ delta: { content: 'ok' } }] })}\n\n`);
    res.end(`data: ${JSON.stringify({ choices: [], usage: { prompt_tokens: 10, completion_tokens: 1 } })}\n\ndata: [DONE]\n\n`);
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const dir = mkdtempSync(join(tmpdir(), 'ds-'));
  const saved = { DEEPSEEK_API_KEY: process.env.DEEPSEEK_API_KEY, DEEPSEEK_BASE_URL: process.env.DEEPSEEK_BASE_URL };
  process.env.DEEPSEEK_API_KEY = 'test';
  process.env.DEEPSEEK_BASE_URL = `http://127.0.0.1:${server.address().port}`;
  const run = async (prompt, opts = {}) => {
    const events = [];
    const notes = [];
    await runDeepSeek(prompt, (e) => events.push(e), { sessionId: 's', sessionsDir: dir, onCompact: (c) => notes.push(c), ...opts });
    return { events, notes, end: events.at(-1) };
  };
  try {
    await fn({ run, chats, summaries, dir, history: join(dir, 's.json') });
  } finally {
    server.close();
    rmSync(dir, { recursive: true, force: true });
    for (const [name, v] of Object.entries(saved)) {
      if (v === undefined) delete process.env[name];
      else process.env[name] = v;
    }
  }
}

const past = () => [{ role: 'user', content: 'FIRST instructions' },
  ...Array.from({ length: 40 }, (_, i) => ({ role: i % 2 ? 'user' : 'assistant', content: `${i} ${'x'.repeat(4000)}` }))];

test('an overflow shortens the conversation and tries again', async () => {
  await withProvider(80_000, async ({ run, chats, summaries, history }) => {
    writeFileSync(history, JSON.stringify(past()));
    const { events, notes, end } = await run('newest question');
    assert.deepEqual(end, { kind: 'eof', code: 0 }, JSON.stringify(events));
    assert.equal(chats.length, 2);
    assert.equal(summaries.length, 1);
    assert.equal(notes[0].why, 'overflow');
    assert.equal(chats[1][0].content, 'FIRST instructions');
    assert.match(chats[1][1].content, /^Summary of the conversation[^]*## Goal\nfix the total/);
    assert.equal(chats[1].at(-1).content, 'newest question');
    const cost = events.filter((e) => e.event?.cost_usd).map((e) => e.event.cost_usd);
    assert.equal(cost.length, 1);
    assert.ok(cost[0] > 0.001, `the summary is not in the cost: ${cost}`);

    // What is stored stays whole, and the next run starts from the summary.
    const stored = JSON.parse(readFileSync(history, 'utf8'));
    assert.deepEqual(stored.slice(0, 41), past());
    assert.equal(stored.length, 43);
    await run('and then?');
    assert.equal(chats.length, 3);
    assert.match(chats[2][1].content, /^Summary/);
    assert.equal(summaries.length, 1);
  });
});

test('a second overflow fails, without a third try', async () => {
  await withProvider(100, async ({ run, chats, history }) => {
    writeFileSync(history, JSON.stringify(past()));
    const { events, end } = await run('newest question');
    assert.equal(chats.length, 2);
    assert.equal(events.length, 1);
    assert.equal(end.kind, 'error');
    assert.match(end.error, /HTTP 400.*maximum context length/);
    assert.deepEqual(JSON.parse(readFileSync(history, 'utf8')), past());
  });
});

test('an overflow with nothing to fold fails at once', async () => {
  await withProvider(100, async ({ run, chats, summaries }) => {
    const { end } = await run('x'.repeat(500));
    assert.equal(end.kind, 'error');
    assert.deepEqual([chats.length, summaries.length], [1, 0]);
  });
});

test('a conversation over the limit is shortened before it is sent', async () => {
  await withProvider(1e9, async ({ run, chats, history }) => {
    writeFileSync(history, JSON.stringify(past()));
    const { notes } = await run('q', { compactionWindows: { deepseek: 20_000 } });
    assert.equal(notes[0].why, 'limit');
    assert.equal(chats.length, 1);
    assert.ok(JSON.stringify(chats[0]).length < 60_000);
  });
});

test('the replay goes in only when this node has no history, or an old one', async () => {
  await withProvider(1e9, async ({ run, chats, dir }) => {
    const why = [];
    const opts = { replay: 'REPLAY', onReplay: (w) => why.push(w) };
    await run('one', opts);
    assert.equal(chats[0][0].content, 'REPLAY\n\none');
    await run('two', opts);
    assert.equal(chats[1].at(-1).content, 'two');
    await run('three', { ...opts, sessionStale: true });
    assert.equal(chats[2].at(-1).content, 'REPLAY\n\nthree');
    assert.equal(why.length, 2);
    assert.ok(!existsSync(join(dir, 's.fold.json')));
  });
});

test('a session id never chooses a file elsewhere', async (t) => {
  const key = process.env.DEEPSEEK_API_KEY;
  process.env.DEEPSEEK_API_KEY = 'test';
  t.after(() => { if (key === undefined) delete process.env.DEEPSEEK_API_KEY; else process.env.DEEPSEEK_API_KEY = key; });
  await assert.rejects(runDeepSeek('hi', () => {}, { sessionId: '../../outside', sessionsDir: '/nonexistent' }), /invalid session id/);
});
