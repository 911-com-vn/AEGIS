import http from 'node:http';
import { appendContext } from './append_context.mjs';
import { newTurnEvent } from './wrapper.mjs';

function readBody(req) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => resolve(Buffer.concat(chunks)));
    req.on('error', reject);
  });
}

function forwardPost(upstream, raw, headers) {
  return new Promise((resolve, reject) => {
    const u = new URL(upstream);
    const req = http.request({
      hostname: u.hostname,
      port: u.port || 80,
      path: u.pathname || '/',
      method: 'POST',
      headers: {
        'content-type': headers['content-type'] || 'application/json',
        'content-length': Buffer.byteLength(raw),
        ...(headers.authorization ? { authorization: headers.authorization } : {}),
      },
    }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => resolve({
        status: res.statusCode,
        headers: res.headers,
        body: Buffer.concat(chunks),
      }));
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

  const server = http.createServer(async (req, res) => {
    try {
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
        up = await forwardPost(opts.upstream, rewritten, req.headers);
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
