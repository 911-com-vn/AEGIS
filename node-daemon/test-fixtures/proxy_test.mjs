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

function rawPost(url, raw, contentType = 'application/json', extraHeaders = {}) {
  return new Promise((resolve, reject) => {
    const u = new URL(url);
    const req = http.request({
      hostname: u.hostname, port: u.port, path: u.pathname + u.search,
      method: 'POST',
      headers: {
        'content-type': contentType,
        'content-length': Buffer.byteLength(raw),
        ...extraHeaders,
      },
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

function proxyOrigin(proxyUrl) {
  return proxyUrl.replace(/\/proxy$/, '');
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

test('404 on POST outside /proxy', async () => {
  let hitUpstream = false;
  const echo = await listenEcho((req, res) => {
    hitUpstream = true;
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ ok: true }));
  });
  const proxy = await startProxy({ listenPort: 0, upstream: echo.url, flavor: 'openai', dossier: 'd', onEvent() {} });
  try {
    const origin = proxyOrigin(proxy.url);
    const body = JSON.stringify({ messages: [{ role: 'user', content: 'hi' }] });
    const other = await rawPost(`${origin}/other`, body);
    assert.equal(other.status, 404);
    const sibling = await rawPost(`${origin}/proxyfoo`, body);
    assert.equal(sibling.status, 404);
    assert.equal(hitUpstream, false);
  } finally {
    await proxy.close();
    echo.server.close();
  }
});

test('forwards remaining /proxy path, query, and auth headers', async () => {
  let seen = null;
  const echo = await listenEcho((req, res) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      seen = { url: req.url, headers: req.headers };
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ ok: true }));
    });
  });
  const proxy = await startProxy({ listenPort: 0, upstream: echo.url, flavor: 'openai', dossier: 'd', onEvent() {} });
  try {
    const r = await rawPost(
      `${proxy.url}/v1/messages?n=1`,
      JSON.stringify({ messages: [{ role: 'user', content: 'hi' }] }),
      'application/json',
      {
        authorization: 'Bearer secret',
        'x-api-key': 'k',
        'anthropic-version': '2023-06-01',
      },
    );
    assert.equal(r.status, 200);
    assert.equal(seen.url, '/v1/messages?n=1');
    assert.equal(seen.headers.authorization, 'Bearer secret');
    assert.equal(seen.headers['x-api-key'], 'k');
    assert.equal(seen.headers['anthropic-version'], '2023-06-01');
  } finally {
    await proxy.close();
    echo.server.close();
  }
});

test('502 when upstream times out', { timeout: 5000 }, async () => {
  const hung = http.createServer((_req, _res) => {});
  await new Promise((resolve) => hung.listen(0, '127.0.0.1', resolve));
  const { port } = hung.address();
  const events = [];
  const proxy = await startProxy({
    listenPort: 0,
    upstream: `http://127.0.0.1:${port}/`,
    flavor: 'openai',
    dossier: 'd',
    upstreamTimeoutMs: 50,
    onEvent: (e) => events.push(e),
  });
  try {
    const r = await rawPost(proxy.url, JSON.stringify({ messages: [{ role: 'user', content: 'hi' }] }));
    assert.equal(r.status, 502);
    const resEv = events.find((e) => e.event?.direction === 'response');
    assert.ok(resEv?.event?.error);
  } finally {
    await proxy.close();
    hung.closeAllConnections();
    await new Promise((resolve) => hung.close(resolve));
  }
});
