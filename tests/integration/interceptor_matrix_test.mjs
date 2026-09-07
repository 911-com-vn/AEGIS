import { test } from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { startProxy } from '../../node-daemon/interceptors/proxy.mjs';
import { handleUserPromptSubmit, handleStop } from '../../node-daemon/interceptors/hook.mjs';
import { parseTurnEvent } from '../../node-daemon/interceptors/wrapper.mjs';
import { selectInterceptor } from '../../node-daemon/interceptors/select.mjs';

function listenCapture() {
  return new Promise((resolve) => {
    let captured = null;
    const s = http.createServer((req, res) => {
      const chunks = [];
      req.on('data', (c) => chunks.push(c));
      req.on('end', () => {
        captured = JSON.parse(Buffer.concat(chunks).toString('utf8'));
        res.writeHead(200, { 'content-type': 'application/json' });
        res.end(JSON.stringify({ usage: { prompt_tokens: 1, completion_tokens: 1 } }));
      });
    });
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address();
      resolve({
        server: s,
        url: `http://127.0.0.1:${port}/`,
        getCaptured: () => captured,
      });
    });
  });
}

function postJson(url, obj) {
  return new Promise((resolve, reject) => {
    const raw = JSON.stringify(obj);
    const u = new URL(url);
    const req = http.request({
      hostname: u.hostname, port: u.port, path: u.pathname,
      method: 'POST',
      headers: { 'content-type': 'application/json', 'content-length': Buffer.byteLength(raw) },
    }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => resolve({ status: res.statusCode, body: Buffer.concat(chunks).toString() }));
    });
    req.on('error', reject);
    req.write(raw);
    req.end();
  });
}

async function assertProxyFlavor(t, flavor, body) {
  const up = await listenCapture();
  const events = [];
  const proxy = await startProxy({
    listenPort: 0, upstream: up.url, flavor, dossier: 'live-f7-probe',
    onEvent: (e) => events.push(e), engine: flavor,
  });
  try {
    const r = await postJson(proxy.url, body);
    assert.equal(r.status, 200);
    const cap = up.getCaptured();
    assert.equal(cap.system, body.system);
    const lastUser = [...cap.messages].reverse().find((m) => m.role === 'user');
    assert.ok(String(lastUser.content).endsWith('</aegis-context>'));
    if (cap.messages[0]?.role === 'system') {
      assert.equal(String(cap.messages[0].content).includes('<aegis-context>'), false);
    }
    const reqEv = events.find((e) => e.event?.direction === 'request');
    assert.equal(reqEv.event.can_inject, true);
    assert.equal(reqEv.event.can_block, true);
  } finally {
    await proxy.close();
    up.server.close();
  }
}

test('matrix proxy openai: inject last user, not system', async (t) => {
  await assertProxyFlavor(t, 'openai', {
    system: 'sys',
    messages: [
      { role: 'system', content: 'sys' },
      { role: 'user', content: 'hello' },
    ],
  });
});

test('matrix proxy anthropic: inject last user, leave body.system', async (t) => {
  await assertProxyFlavor(t, 'anthropic', {
    system: 'sys-anthropic',
    messages: [{ role: 'user', content: 'hello' }],
  });
});

test('matrix hook UserPromptSubmit + Stop', () => {
  const r = handleUserPromptSubmit({ prompt: 'hello' }, { dossier: 'live-f7-probe' });
  assert.equal(r.injected, true);
  assert.ok(r.messages[0].content.endsWith('</aegis-context>'));
  const events = [];
  handleStop({ hook_event_name: 'Stop' }, { onEvent: (e) => events.push(e), engine: 'claude' });
  assert.equal(events[0].event.direction, 'response');
  assert.equal(events[0].event.can_inject, true);
  assert.equal(events[0].event.can_block, false);
});

test('matrix wrapper still parses JSONL', () => {
  const line = JSON.stringify({
    engine: 'mock-inline', direction: 'response', messages: [], files_touched: [], can_inject: false,
  });
  const ev = parseTurnEvent(line);
  assert.equal(ev.engine, 'mock-inline');
  assert.equal(ev.can_inject, false);
});

test('selectInterceptor table', () => {
  assert.equal(selectInterceptor('claude').strategy, 'hook');
  assert.equal(selectInterceptor('claude').can_block, false);
  assert.equal(selectInterceptor('codex').strategy, 'proxy');
  assert.equal(selectInterceptor('codex').flavor, 'openai');
  assert.equal(selectInterceptor('qodercli').flavor, 'openai');
  assert.equal(selectInterceptor('opencode').flavor, 'openai');
  assert.equal(selectInterceptor('anthropic-apikey').flavor, 'anthropic');
  assert.equal(selectInterceptor('mock-inline').strategy, 'wrapper');
  assert.equal(selectInterceptor('unknown-engine').strategy, 'wrapper');
});
