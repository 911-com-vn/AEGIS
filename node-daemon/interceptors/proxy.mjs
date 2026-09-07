import http from 'node:http';
import { appendContext } from './append_context.mjs';
import { newTurnEvent } from './wrapper.mjs';

const PROXY_PREFIX = '/proxy';
const DEFAULT_UPSTREAM_TIMEOUT_MS = 10_000;
const FORWARD_HEADERS = ['authorization', 'x-api-key', 'anthropic-version'];

function readBody(req) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => resolve(Buffer.concat(chunks)));
    req.on('error', reject);
  });
}

function parseIncoming(reqUrl) {
  return new URL(reqUrl || '/', 'http://127.0.0.1');
}

function isProxyPath(pathname) {
  return pathname === PROXY_PREFIX || pathname.startsWith(`${PROXY_PREFIX}/`);
}

function remainderPathAndQuery(incoming) {
  const rest = incoming.pathname.length === PROXY_PREFIX.length
    ? '/'
    : incoming.pathname.slice(PROXY_PREFIX.length);
  return rest + incoming.search;
}

function outgoingHeaders(headers, raw) {
  const out = {
    'content-type': headers['content-type'] || 'application/json',
    'content-length': Buffer.byteLength(raw),
  };
  for (const name of FORWARD_HEADERS) {
    const v = headers[name];
    if (v) out[name] = v;
  }
  return out;
}

function forwardPost(upstream, raw, headers, extra = {}) {
  return new Promise((resolve, reject) => {
    const u = new URL(upstream);
    const timeoutMs = extra.timeoutMs ?? DEFAULT_UPSTREAM_TIMEOUT_MS;
    const req = http.request({
      hostname: u.hostname,
      port: u.port || 80,
      path: extra.path || u.pathname || '/',
      method: 'POST',
      timeout: timeoutMs,
      headers: outgoingHeaders(headers, raw),
    }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => resolve({
        status: res.statusCode,
        headers: res.headers,
        body: Buffer.concat(chunks),
      }));
    });
    req.on('timeout', () => {
      req.destroy(new Error('timeout'));
    });
    req.on('error', reject);
    req.write(raw);
    req.end();
  });
}

export function startProxy(opts) {
  const listenHost = opts.listenHost ?? '127.0.0.1';
  const listenPort = opts.listenPort ?? 18080;
  const inject = opts.inject !== false;
  const onEvent = opts.onEvent ?? (() => {});
  const meta = {
    runId: opts.runId ?? 'run_test',
    taskId: opts.taskId ?? 'tsk_test',
    workspaceId: opts.workspaceId ?? 'ws_test',
    engine: opts.engine ?? 'proxy-test',
  };

  const upstreamTimeoutMs = opts.upstreamTimeoutMs ?? DEFAULT_UPSTREAM_TIMEOUT_MS;

  const server = http.createServer(async (req, res) => {
    try {
      const incoming = parseIncoming(req.url);
      if (!isProxyPath(incoming.pathname)) {
        res.writeHead(404);
        res.end();
        return;
      }
      if (req.method !== 'POST') {
        res.writeHead(405);
        res.end();
        return;
      }
      const rawIn = await readBody(req);
      let parsed;
      try {
        parsed = JSON.parse(rawIn.toString('utf8'));
      } catch {
        res.writeHead(400);
        res.end(JSON.stringify({ error: 'invalid json' }));
        return;
      }
      if (!parsed || !Array.isArray(parsed.messages)) {
        res.writeHead(400);
        res.end(JSON.stringify({ error: 'messages required' }));
        return;
      }
      const originalSystem = parsed.system;
      if (inject) {
        const { messages } = appendContext(parsed.messages, opts.dossier ?? '');
        parsed.messages = messages;
      }
      parsed.system = originalSystem;
      const rewritten = Buffer.from(JSON.stringify(parsed));
      const reqEv = newTurnEvent({
        runId: meta.runId, taskId: meta.taskId, workspaceId: meta.workspaceId,
        engine: meta.engine, direction: 'request',
      });
      reqEv.messages = parsed.messages;
      reqEv.can_inject = true;
      reqEv.can_block = true;
      onEvent({ kind: 'turn_event', event: reqEv });
      let up;
      try {
        up = await forwardPost(opts.upstream, rewritten, req.headers, {
          path: remainderPathAndQuery(incoming),
          timeoutMs: upstreamTimeoutMs,
        });
      } catch (err) {
        const resEv = newTurnEvent({
          runId: meta.runId, taskId: meta.taskId, workspaceId: meta.workspaceId,
          engine: meta.engine, direction: 'response',
        });
        resEv.can_inject = true;
        resEv.can_block = true;
        resEv.error = err.message;
        onEvent({ kind: 'turn_event', event: resEv });
        res.writeHead(502);
        res.end(JSON.stringify({ error: 'upstream' }));
        return;
      }
      const resEv = newTurnEvent({
        runId: meta.runId, taskId: meta.taskId, workspaceId: meta.workspaceId,
        engine: meta.engine, direction: 'response',
      });
      resEv.can_inject = true;
      resEv.can_block = true;
      onEvent({ kind: 'turn_event', event: resEv });
      res.writeHead(up.status, { 'content-type': up.headers['content-type'] || 'application/json' });
      res.end(up.body);
    } catch (err) {
      res.writeHead(500);
      res.end(JSON.stringify({ error: err.message }));
    }
  });

  return new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(listenPort, listenHost, () => {
      const addr = server.address();
      resolve({
        url: `http://${listenHost}:${addr.port}/proxy`,
        close: () => new Promise((resClose) => server.close(() => resClose())),
      });
    });
  });
}
