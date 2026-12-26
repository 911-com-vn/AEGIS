import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import https from 'node:https';
import os from 'node:os';
import path from 'node:path';
import { WebSocketServer } from 'ws';
import { createTunnel, tunnelTLSFromEnv } from '../tunnel.mjs';

test('the tunnel presents this node\'s certificate and trusts the private CA', async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aegis-tls-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const f = (name) => path.join(dir, name);
  const openssl = (...args) => execFileSync('openssl', args, { stdio: 'pipe' });
  const newKey = ['-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:prime256v1', '-nodes'];
  openssl('req', '-x509', ...newKey, '-keyout', f('ca.key'), '-out', f('ca.crt'), '-subj', '/CN=test ca', '-days', '1');
  for (const cn of ['localhost', 'node-a']) {
    openssl('req', ...newKey, '-keyout', f(`${cn}.key`), '-out', f(`${cn}.csr`), '-subj', `/CN=${cn}`);
    openssl('x509', '-req', '-in', f(`${cn}.csr`), '-CA', f('ca.crt'), '-CAkey', f('ca.key'), '-CAcreateserial', '-out', f(`${cn}.crt`), '-days', '1');
  }
  const server = https.createServer({
    cert: fs.readFileSync(f('localhost.crt')), key: fs.readFileSync(f('localhost.key')),
    ca: fs.readFileSync(f('ca.crt')), requestCert: true, rejectUnauthorized: true,
  });
  const wss = new WebSocketServer({ server });
  const peer = new Promise((resolve) => wss.on('connection', (_ws, req) => resolve(req.socket.getPeerCertificate().subject.CN)));
  await new Promise((resolve) => server.listen(0, 'localhost', resolve));
  const tunnel = createTunnel({
    url: `wss://localhost:${server.address().port}`,
    nodeId: 'node-a',
    tls: tunnelTLSFromEnv({
      AEGIS_NODE_TLS_CERT_FILE: f('node-a.crt'), AEGIS_NODE_TLS_KEY_FILE: f('node-a.key'), AEGIS_NODE_TLS_CA_FILE: f('ca.crt'),
    }),
    onEvent: () => {},
  });
  t.after(async () => {
    await tunnel.close();
    for (const ws of wss.clients) ws.terminate();
    server.close();
  });
  assert.equal(await peer, 'node-a');
});

test('half a certificate pair is a startup error', () => {
  assert.throws(() => tunnelTLSFromEnv({ AEGIS_NODE_TLS_CERT_FILE: '/x' }), /set together/);
  assert.deepEqual(tunnelTLSFromEnv({})(), {});
});
