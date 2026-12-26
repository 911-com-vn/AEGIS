#!/usr/bin/env node
// node-daemon/healthcheck.mjs - preflight checks for the node execution path
// and the core dependencies it needs to actually deliver a run.
//
//     node node-daemon/healthcheck.mjs
//
// Exits 0 when every check passes and 1 otherwise. Each check reports WHAT it
// proved. Dependency probes are TCP-level (liveness) and gated by whether the
// deployment uses them:
//   - NATS is ALWAYS probed (the daemon cannot run without its bus).
//   - Redis is probed only when AEGIS_REDIS_ADDR is set (gateway/queue).
//   - Postgres is probed only when AEGIS_PG_DSN is set (gateway ledger).

import { existsSync, statSync } from 'node:fs';
import { connect as tcpConnect } from 'node:net';
import { verifyStagingReadability } from './claude_staging.mjs';
import { redisTarget, redisAuth, postgresTarget } from './addr_target.mjs';

const CRLF = String.fromCharCode(13, 10);

/** @type {{name: string, ok: boolean, detail: string[], problems: string[]}[]} */
const results = [];

async function run(name, fn) {
  try {
    const value = await fn();
    const { detail = [], problems = [] } = value ?? {};
    results.push({ name, ok: problems.length === 0, detail, problems });
  } catch (err) {
    results.push({ name, ok: false, detail: [], problems: [err.message] });
  }
}

// Probe a TCP endpoint: optionally send a line and wait for a match in the first
// bytes. Returns null on success, or an error string. Bounded by a timeout.
function tcpProbe(host, port, send, match, timeoutMs = 1500) {
  return new Promise((resolve) => {
    const sock = tcpConnect({ host, port });
    let buf = '';
    const done = (err) => { sock.destroy(); resolve(err); };
    const timer = setTimeout(() => done('timeout after ' + timeoutMs + 'ms'), timeoutMs);
    sock.setTimeout(timeoutMs);
    sock.on('connect', () => {
      if (send) sock.write(send);
      else if (!match) done(null); // a bare connect is itself the probe (e.g. Postgres)
    });
    sock.on('data', (d) => {
      buf += d.toString('utf8');
      if (!match || match.test(buf)) { clearTimeout(timer); done(null); }
    });
    sock.on('error', (e) => { clearTimeout(timer); done(e.message); });
    sock.on('timeout', () => { clearTimeout(timer); done('timeout'); });
  });
}

// 1. The container uid must be able to read the staged Claude config.
await run('claude-staging-readable', () => {
  const { ok, problems, checked } = verifyStagingReadability();
  return { detail: checked.map((p) => 'readable-by-10001: ' + p), problems: ok ? [] : problems };
});

// 2. The workspace source must exist - Docker creates an empty dir otherwise.
await run('workspace-source-exists', () => {
  const src = process.env.AEGIS_WORKSPACE_SRC || process.cwd();
  if (!existsSync(src)) return { problems: ['workspace source does not exist: ' + src] };
  if (!statSync(src).isDirectory()) return { problems: ['workspace source is not a directory: ' + src] };
  return { detail: ['workspace source: ' + src] };
});

// 3. NATS must answer a PING - the daemon lives or dies on its message bus.
await run('nats-reachable', async () => {
  const u = new URL(process.env.AEGIS_NATS_URL || 'nats://127.0.0.1:4222');
  const host = u.hostname; const port = u.port || '4222';
  // A TLS server sends INFO in the clear and then expects a handshake, so a
  // plaintext PING never gets its PONG.
  const tls = u.protocol === 'tls:';
  const err = await tcpProbe(host, port, tls ? null : 'PING' + CRLF, tls ? /^INFO / : /PONG/);
  return err
    ? { problems: ['NATS at ' + host + ':' + port + ' did not answer PING (' + err + ')'] }
    : { detail: ['NATS at ' + host + ':' + port + (tls ? ' sent INFO (TLS)' : ' answered PING')] };
});

// 4. Redis, when configured, must answer PING.
//
// The Redis address means "host:port" everywhere in AEGIS — asynq's
// RedisClientOpt.Addr, the budget cycle detector, the automation
// occurrence locker — so that is what this probes. A redis:// URL is also
// accepted, for a deployment whose Redis requires a password.
//
// This used to read AEGIS_REDIS_URL and parse it with new URL(): a
// variable nothing else in the system reads. Setting the documented
// AEGIS_REDIS_ADDR therefore left this check silently skipped, and
// setting AEGIS_REDIS_URL made the parse throw.
if (process.env.AEGIS_REDIS_ADDR) {
  await run('redis-reachable', async () => {
    const { host, port } = redisTarget(process.env.AEGIS_REDIS_ADDR);
    const auth = redisAuth(process.env.AEGIS_REDIS_ADDR);
    let payload = 'PING' + CRLF;
    if (auth && auth.password) {
      const respCmd = (parts) =>
        '*' + parts.length + CRLF + parts.map((p) => '$' + Buffer.byteLength(p) + CRLF + p + CRLF).join('');
      const authArgs = auth.username ? ['AUTH', auth.username, auth.password] : ['AUTH', auth.password];
      payload = respCmd(authArgs) + respCmd(['PING']);
    }
    const err = await tcpProbe(host, port, payload, /\+PONG/);
    return err
      ? { problems: ['Redis at ' + host + ':' + port + ' did not answer PING (' + err + ')'] }
      : { detail: ['Redis at ' + host + ':' + port + ' answered PING'] };
  });
}

if (process.env.AEGIS_PG_DSN) {
  await run('postgres-reachable', async () => {
    const { host, port } = postgresTarget(process.env.AEGIS_PG_DSN);
    const err = await tcpProbe(host, port, null, null);
    return err
      ? { problems: ['Postgres at ' + host + ':' + port + ' did not accept a connection (' + err + ')'] }
      : { detail: ['Postgres at ' + host + ':' + port + ' accepted a TCP connection'] };
  });
}

const failed = results.filter((r) => !r.ok);
for (const r of results) {
  console.log((r.ok ? 'PASS' : 'FAIL') + '  ' + r.name);
  for (const d of r.detail) console.log('        ' + d);
  for (const p of r.problems) console.log('        ! ' + p);
}
if (failed.length > 0) {
  console.log('\nhealthcheck: ' + failed.length + '/' + results.length + ' check(s) failed');
  process.exit(1);
}
console.log('\nhealthcheck: all ' + results.length + ' checks passed');
