import { test } from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { startProxy } from '../interceptors/proxy.mjs';

function listenEcho(handler) {
  return new Promise((resolve) => {
    const s = http.createServer(handler || ((req, res) => {
      const chunks = [];
      req.on('data', (c) => chunks.push(c));
      req.on('end', () => {
        res.writeHead(200, { 'content-type': 'application/json' });
        res.end(JSON.stringify({ ok: true, echo: JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}') }));
      });
    }));
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address();
      resolve({ server: s, url: `http://127.0.0.1:${port}/` });
    });
  });
}

function rawPost(url, raw, contentType = 'application/json') {
  return new Promise((resolve, reject) => {
    const u = new URL(url);
    const req = http.request({
      hostname: u.hostname, port: u.port, path: u.pathname + u.search,
      method: 'POST',
      headers: { 'content-type': contentType, 'content-length': Buffer.byteLength(raw) },
    }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => resolve({ status: res.statusCode, body: Buffer.concat(chunks).toString('utf8') }));
    });
    req.on('error', reject);
    req.write(raw);
    req.end();
  });
}

test('400 on non-JSON', async () => {
  const echo = await listenEcho();
  const proxy = await startProxy({ listenPort: 0, upstream: echo.url, flavor: 'openai', dossier: 'd', onEvent() {} });
  try {
    const r = await rawPost(proxy.url, 'not-json');
    assert.equal(r.status, 400);
  } finally {
    await proxy.close();
    echo.server.close();
  }
});

test('400 on JSON without messages', async () => {
  const echo = await listenEcho();
  const proxy = await startProxy({ listenPort: 0, upstream: echo.url, flavor: 'openai', dossier: 'd', onEvent() {} });
  try {
    const r = await rawPost(proxy.url, JSON.stringify({ model: 'x' }));
    assert.equal(r.status, 400);
  } finally {
    await proxy.close();
    echo.server.close();
  }
});

test('502 when upstream is down', async () => {
  const proxy = await startProxy({
    listenPort: 0, upstream: 'http://127.0.0.1:1/', flavor: 'openai', dossier: 'd', onEvent() {},
  });
  try {
    const r = await rawPost(proxy.url, JSON.stringify({ messages: [{ role: 'user', content: 'hi' }] }));
    assert.equal(r.status, 502);
  } finally {
    await proxy.close();
  }
});
