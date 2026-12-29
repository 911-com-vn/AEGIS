import { test } from 'node:test';
import assert from 'node:assert/strict';
import { buildView, chooseCut, compact, estimateTokens, headLength, inSections, isContextOverflow, SUMMARY_SECTIONS } from '../compaction.mjs';

function rng(seed) {
  let a = seed;
  return () => {
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

// Results can be out of order, have other messages between them, or miss their call.
function randomHistory(rand) {
  const int = (n) => Math.floor(rand() * n);
  const text = (who) => `${who} ${'x'.repeat(int(rand() < 0.1 ? 40_000 : 600))}`;
  const out = [];
  if (rand() < 0.7) out.push({ role: 'system', content: text('system') });
  if (rand() < 0.95) out.push({ role: 'user', content: text('first instructions') });
  let id = 0;
  for (let turns = int(25); turns > 0; turns -= 1) {
    const kind = rand();
    if (kind < 0.3) out.push({ role: 'user', content: text('user') });
    else if (kind < 0.5) out.push({ role: 'assistant', content: text('assistant') });
    else if (kind < 0.55) out.push({ role: 'tool', tool_call_id: 'nobody', content: text('orphan') });
    else {
      // Some providers use the same ids again in every turn.
      const calls = Array.from({ length: 1 + int(4) }, () => ({ id: rand() < 0.2 ? `call_${int(3)}` : `c${id += 1}`, type: 'function', function: { name: 'run', arguments: '{}' } }))
        .filter((c, i, all) => all.findIndex((o) => o.id === c.id) === i);
      out.push({ role: 'assistant', content: null, tool_calls: calls });
      for (const c of [...calls].sort(() => rand() - 0.5)) {
        if (rand() < 0.1) out.push({ role: 'user', content: 'meanwhile' });
        out.push({ role: 'tool', tool_call_id: c.id, content: text('result') });
      }
    }
  }
  return out;
}

function checkView(messages, view, seed) {
  const head = messages.slice(0, headLength(messages));
  assert.deepEqual(view.slice(0, head.length), head, `seed ${seed}: the first messages changed`);
  if (messages.length > 0 && messages.at(-1).tool_call_id !== 'nobody') assert.equal(view.at(-1), messages.at(-1), `seed ${seed}: the newest message is gone`);
  view.forEach((m, i) => {
    if (m.role === 'tool') {
      assert.ok(view.slice(0, i).some((o) => o.tool_calls?.some((c) => c.id === m.tool_call_id)), `seed ${seed}: a result without its call`);
    }
    for (const c of m.tool_calls ?? []) {
      assert.ok(view.slice(i + 1).some((o) => o.role === 'tool' && o.tool_call_id === c.id), `seed ${seed}: a call without its result`);
    }
  });
}

test('no cut separates a call from its result or loses the first instructions', async () => {
  let folds = 0;
  let refolds = 0;
  for (let seed = 1; seed <= 5000; seed += 1) {
    const rand = rng(seed);
    const messages = randomHistory(rand);
    const stored = JSON.stringify(messages);
    const keepTokens = Math.floor(rand() * 6000);
    const cut = chooseCut(messages, keepTokens);
    assert.ok(cut === 0 || (cut > headLength(messages) && cut < messages.length), `seed ${seed}: cut ${cut}`);
    if (cut) checkView(messages, buildView(messages, { cut, summary: 's' }), seed);
    checkView(messages, buildView(messages, null), seed);

    const summarize = async () => '## Goal\nfix it';
    const first = await compact(messages, null, { keepTokens, inputTokens: 5000, summarize });
    if (!first) continue;
    folds += 1;
    const view = buildView(messages, first);
    checkView(messages, view, seed);
    assert.ok(estimateTokens(view) < estimateTokens(buildView(messages, null)), `seed ${seed}: nothing gained`);
    // The conversation goes on and is folded again.
    const longer = [...messages, ...randomHistory(rand).filter((m) => m.role !== 'system')];
    const second = await compact(longer, first, { keepTokens, inputTokens: 5000, summarize });
    if (second) {
      refolds += 1;
      assert.ok(second.cut > first.cut);
      checkView(longer, buildView(longer, second), seed);
    }
    assert.equal(JSON.stringify(messages), stored, `seed ${seed}: the stored messages changed`);
  }
  assert.ok(folds > 500 && refolds > 100, `${folds} folds, ${refolds} again`);
});

test('a fold that gains too little is not made', async () => {
  const messages = [{ role: 'user', content: 'do it' }, { role: 'assistant', content: 'a'.repeat(4000) }, { role: 'user', content: 'go on' }];
  const summarize = async () => assert.fail('asked for a summary');
  assert.equal(await compact(messages, null, { keepTokens: 10, inputTokens: 1000, summarize }), null);
});

test('the request for a summary holds the earlier one, is bounded, and keeps the end of a result', async () => {
  const messages = [{ role: 'user', content: 'do it' }, { role: 'assistant', content: 'old' },
    { role: 'assistant', content: '', tool_calls: [{ id: '1', function: { name: 'run', arguments: 'go test' } }] },
    { role: 'tool', tool_call_id: '1', content: 'y'.repeat(90_000) + 'exit status 3' }, { role: 'user', content: 'go on' }];
  let asked;
  await compact(messages, { cut: 2, summary: 'EARLIER' }, { keepTokens: 5, inputTokens: 2000, summarize: async (r) => { asked = r; return '## Goal\nx'; } });
  const text = asked[1].content;
  assert.match(text, /Earlier summary:\nEARLIER/);
  assert.match(text, /called run\(go test\)/);
  assert.match(text, /exit status 3/);
  assert.doesNotMatch(text, /assistant: old/);
  assert.ok(text.length < 2000 * 4 + 500, `${text.length}`);
});

test('the summary has its sections in order, and a long one loses its end', () => {
  const out = inSections('Intro line\n## Done\nold things\n## Goal:\nfix the total\n### unknown\nkept too');
  assert.deepEqual([...out.matchAll(/^## (.+)$/gm)].map((m) => m[1]), SUMMARY_SECTIONS);
  assert.match(out, /## Goal\nfix the total\n### unknown\nkept too/);
  assert.match(out, /## Critical context\nIntro line/);
  assert.match(out, /## Next steps\nnone/);
  const long = inSections(`## Done\n${'z'.repeat(50_000)}\n## Goal\nfix the total`);
  assert.ok(long.length < 9000);
  assert.match(long, /fix the total/);
  assert.equal(inSections('  '), '');
});

test('only a refusal for length is an overflow', () => {
  assert.ok(isContextOverflow(400, "This model's maximum context length is 65536 tokens. However, you requested 70000 tokens"));
  assert.ok(isContextOverflow(400, '{"error":{"code":"context_length_exceeded"}}'));
  assert.ok(!isContextOverflow(400, 'Model Not Exist'));
  assert.ok(!isContextOverflow(429, 'too many tokens per minute'));
});
