#!/usr/bin/env node
// scripts/aegis-watchdog.mjs — Zero-dependency external control-plane watchdog (WS4 / Issue #217).
// Run via systemd on an always-on Linux host (e.g. interdata) to alert Telegram/Slack
// immediately if AEGIS Gateway, Keycloak OIDC, or NATS becomes unreachable.

import net from 'node:net';
import { pathToFileURL } from 'node:url';

/**
 * Pure state-transition evaluator for unit tests and runtime loop.
 * Returns outbound alert events (`OUTAGE` or `RECOVERED`) when consecutive
 * failures cross `failThreshold` or when a previously failing target recovers.
 */
export function evaluateProbeTransitions(prevState, results, { failThreshold = 2 } = {}) {
  const nextState = {};
  const events = [];
  for (const r of results) {
    const prev = prevState[r.name] || { consecutiveFailures: 0, alerted: false };
    if (r.ok) {
      if (prev.alerted) {
        events.push({ kind: 'RECOVERED', name: r.name, target: r.target, detail: r.detail || 'healthy' });
      }
      nextState[r.name] = { consecutiveFailures: 0, alerted: false };
    } else {
      const fails = prev.consecutiveFailures + 1;
      const shouldAlert = !prev.alerted && fails >= failThreshold;
      if (shouldAlert) {
        events.push({ kind: 'OUTAGE', name: r.name, target: r.target, detail: r.detail || 'unreachable', fails });
      }
      nextState[r.name] = { consecutiveFailures: fails, alerted: prev.alerted || shouldAlert };
    }
  }
  return { nextState, events };
}

export async function probeHttp(name, url, timeoutMs = 5000) {
  const t0 = Date.now();
  try {
    const res = await fetch(url, { signal: AbortSignal.timeout(timeoutMs) });
    const ms = Date.now() - t0;
    if (res.ok) return { name, target: url, ok: true, detail: `HTTP ${res.status} (${ms}ms)` };
    return { name, target: url, ok: false, detail: `HTTP ${res.status} (${ms}ms)` };
  } catch (err) {
    return { name, target: url, ok: false, detail: err?.message || String(err) };
  }
}

export function probeTcp(name, host, port, timeoutMs = 5000) {
  const target = `${host}:${port}`;
  const t0 = Date.now();
  return new Promise((resolve) => {
    const sock = net.createConnection({ host, port: Number(port) });
    let done = false;
    const finish = (ok, detail) => {
      if (done) return;
      done = true;
      sock.destroy();
      resolve({ name, target, ok, detail });
    };
    sock.setTimeout(timeoutMs, () => finish(false, `timeout after ${timeoutMs}ms`));
    sock.once('connect', () => finish(true, `connected (${Date.now() - t0}ms)`));
    sock.once('error', (err) => finish(false, err.message));
  });
}

async function sendAlerts(env, ev) {
  const icon = ev.kind === 'RECOVERED' ? '✅' : '🚨';
  const text = `${icon} [AEGIS WATCHDOG ${ev.kind}] ${ev.name}\n• Target: ${ev.target}\n• Detail: ${ev.detail}\n• Time: ${new Date().toISOString()}`;
  const tasks = [];
  if (env.AEGIS_ALERT_TELEGRAM_BOT_TOKEN && env.AEGIS_ALERT_TELEGRAM_CHAT_ID) {
    const base = (env.AEGIS_ALERT_TELEGRAM_API_BASE || 'https://api.telegram.org').replace(/\/+$/, '');
    tasks.push(
      fetch(`${base}/bot${env.AEGIS_ALERT_TELEGRAM_BOT_TOKEN}/sendMessage`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ chat_id: env.AEGIS_ALERT_TELEGRAM_CHAT_ID, text, disable_web_page_preview: true }),
        signal: AbortSignal.timeout(8000),
      }).catch((e) => console.error('watchdog: telegram error:', e.message)),
    );
  }
  if (env.AEGIS_ALERT_SLACK_WEBHOOK_URL) {
    tasks.push(
      fetch(env.AEGIS_ALERT_SLACK_WEBHOOK_URL, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text }),
        signal: AbortSignal.timeout(8000),
      }).catch((e) => console.error('watchdog: slack error:', e.message)),
    );
  }
  await Promise.all(tasks);
}

async function main() {
  const env = process.env;
  const gwUrl = env.AEGIS_WATCHDOG_GATEWAY_URL || 'https://megahost-server.tail6ebc9c.ts.net/healthz';
  const oidcUrl = env.AEGIS_WATCHDOG_OIDC_URL || 'https://megahost-server.tail6ebc9c.ts.net/realms/aegis/.well-known/openid-configuration';
  const natsHost = env.AEGIS_WATCHDOG_NATS_HOST || '100.123.199.52';
  const natsPort = Number(env.AEGIS_WATCHDOG_NATS_PORT || 4222);
  const intervalMs = Math.max(10_000, Number(env.AEGIS_WATCHDOG_INTERVAL_SEC || 30) * 1000);
  const failThreshold = Math.max(1, Number(env.AEGIS_WATCHDOG_FAIL_THRESHOLD || 2));

  console.log(`aegis-watchdog starting (interval=${intervalMs}ms, threshold=${failThreshold}, gw=${gwUrl}, nats=${natsHost}:${natsPort})`);
  let state = {};
  const tick = async () => {
    const results = await Promise.all([
      probeHttp('gatewayd', gwUrl),
      probeHttp('keycloak_oidc', oidcUrl),
      probeTcp('nats', natsHost, natsPort),
    ]);
    const { nextState, events } = evaluateProbeTransitions(state, results, { failThreshold });
    state = nextState;
    for (const ev of events) {
      console.warn(`aegis-watchdog: ${ev.kind} ${ev.name} (${ev.target}): ${ev.detail}`);
      await sendAlerts(env, ev);
    }
  };
  await tick();
  setInterval(() => { void tick(); }, intervalMs);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  void main();
}
