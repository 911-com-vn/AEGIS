// node-daemon/tunnel.mjs — Outbound WSS tunnel to Gateway (arch §11.1)
//
// Reconnect with exponential backoff + jitter (per arch §11.1).
// Heartbeats: 10s (3 missed = run.orphaned per arch §11.1).
// Gateway URL provided by AEGIS_GATEWAY_WSS_URL env or --gateway-url flag.

import fs from 'node:fs';
import WebSocket from 'ws';
import { parseRunnerLabels } from './container.mjs';
import { nextConnectBackoffMs, DEFAULT_CONNECT_TIMEOUT_MS } from './connect_retry.mjs';
import { createInFlightDedupe } from './concurrency_wave_h.mjs';
import { abortAwareDelay } from './concurrency_wave_i.mjs';

// F17 §8.1 / W13: runner labels advertised by the node (AEGIS_RUNNER_LABELS),
// e.g. "linux,docker,isolation:gvisor". Parsing lives in container.mjs so it
// is testable without the ws package and mirrors Go's cluster.SanitizeLabels.

/**
 * Read the tunnel secret and remove it from the environment. Host-mode
 * executors spawn agents with a copy of process.env, and an agent holding this
 * token could register as a node.
 * @param {NodeJS.ProcessEnv} env
 * @returns {string} the token, or '' when unset
 */
export function takeNodeToken(env = process.env) {
  const token = (env.AEGIS_NODE_TOKEN ?? '').trim();
  delete env.AEGIS_NODE_TOKEN;
  return token;
}

/**
 * TLS files for the tunnel: a client certificate for this node, and the CA of
 * the gateway when it is a private one. Re-read on every connect, so a renewed
 * certificate is used without a restart.
 * @param {NodeJS.ProcessEnv} env
 * @returns {() => {cert?: Buffer, key?: Buffer, ca?: Buffer}}
 */
export function tunnelTLSFromEnv(env = process.env) {
  const certFile = env.AEGIS_NODE_TLS_CERT_FILE;
  const keyFile = env.AEGIS_NODE_TLS_KEY_FILE;
  const caFile = env.AEGIS_NODE_TLS_CA_FILE;
  if (Boolean(certFile) !== Boolean(keyFile)) {
    throw new Error('AEGIS_NODE_TLS_CERT_FILE and AEGIS_NODE_TLS_KEY_FILE must be set together');
  }
  return () => ({
    ...(certFile ? { cert: fs.readFileSync(certFile), key: fs.readFileSync(keyFile) } : {}),
    ...(caFile ? { ca: fs.readFileSync(caFile) } : {}),
  });
}

/**
 * Compute reconnect delay with exponential backoff + jitter.
 * @param {number} attempt — zero-based retry counter
 * @param {{base?: number, cap?: number, jitter?: number}} opts
 * @returns {number} delay in ms
 */
export function computeBackoff(attempt, opts = {}) {
  const base = opts.base ?? 1000;
  const cap = opts.cap ?? 30_000;
  const jitter = opts.jitter ?? 0.5; // ±50%
  const exp = nextConnectBackoffMs(attempt, { baseMs: base, maxMs: cap });
  const offset = exp * jitter * (Math.random() * 2 - 1);
  return Math.max(100, Math.round(exp + offset));
}

/**
 * Create a tunnel. Connects, sends heartbeats, reconnects on failure.
 * @param {{url: string, nodeId: string, nodeToken?: string, tls?: () => object, labels?: string[], onEvent: Function, heartbeatMs?: number}} opts
 */
export function createTunnel(opts) {
  const heartbeatMs = opts.heartbeatMs ?? 10_000;
  const metricsIntervalMs = opts.metricsIntervalMs ?? 60_000;
  const connectTimeoutMs = opts.connectTimeoutMs ?? DEFAULT_CONNECT_TIMEOUT_MS;
  const labels = parseRunnerLabels(opts.labels);
  let models = Array.isArray(opts.models) ? opts.models : [];
  let defaultModel = typeof opts.defaultModel === 'string' ? opts.defaultModel : '';
  let ws = null;
  let attempt = 0;
  let closed = false;
  let heartbeatTimer = null;
  let connectTimer = null;
  let lastMetricsAt = 0;
  const closeCtrl = new AbortController();
  const dedupe = createInFlightDedupe();

  function sampleMetricsPayload() {
    if (typeof opts.getMachineMetrics !== 'function') return undefined;
    try {
      const m = opts.getMachineMetrics();
      if (m && typeof m === 'object') {
        lastMetricsAt = Date.now();
        return m;
      }
    } catch { /* best effort */ }
    return undefined;
  }

  function sendIdentity() {
    if (ws?.readyState !== WebSocket.OPEN) return;
    const machine_metrics = sampleMetricsPayload();
    ws.send(JSON.stringify({
      kind: 'identity',
      node_id: opts.nodeId,
      labels,
      // Without it the gateway sends runs and does not wait for claimDispatch.
      confirms_dispatch: true,
      ...(opts.maxConcurrency > 0 ? { max_concurrency: opts.maxConcurrency } : {}),
      ...(opts.weight > 0 ? { weight: opts.weight } : {}),
      ...(models.length > 0 ? { models } : {}),
      ...(defaultModel ? { default_model: defaultModel } : {}),
      ...(machine_metrics ? { machine_metrics } : {}),
    }));
  }

  function connect() {
    if (closed || closeCtrl.signal.aborted) return;
    // The gateway authenticates nodes on the upgrade request (AEGIS_NODE_TOKEN).
    let tls = {};
    try {
      tls = opts.tls?.() ?? {};
    } catch (err) {
      // Mid-renewal the files can be missing: connect fails, and retries.
      opts.onEvent({ kind: 'error', error: `tunnel certificate: ${err.message}` });
    }
    ws = new WebSocket(opts.url, {
      ...tls,
      ...(opts.nodeToken ? { headers: { Authorization: `Bearer ${opts.nodeToken}` } } : {}),
    });
    if (connectTimeoutMs > 0) {
      connectTimer = setTimeout(() => {
        if (ws && ws.readyState === WebSocket.CONNECTING) {
          try { ws.terminate(); } catch {}
        }
      }, connectTimeoutMs);
      if (typeof connectTimer.unref === 'function') connectTimer.unref();
    }

    ws.on('open', () => {
      if (connectTimer) { clearTimeout(connectTimer); connectTimer = null; }
      attempt = 0;
      opts.onEvent({ kind: 'open' });
      // Send identity on open (F17 §8.1: labels let the gateway's PickNodeFor
      // match runnerLabels / isolation:* to this node; models populate the UI).
      void dedupe('identity', () => sendIdentity());
      heartbeatTimer = setInterval(() => {
        if (ws?.readyState === WebSocket.OPEN) {
          const machine_metrics = (Date.now() - lastMetricsAt >= metricsIntervalMs)
            ? sampleMetricsPayload()
            : undefined;
          ws.send(JSON.stringify({
            kind: 'heartbeat',
            ts: Date.now(),
            ...(machine_metrics ? { machine_metrics } : {}),
          }));
        }
      }, heartbeatMs);
    });

    ws.on('message', (data) => {
      try {
        const msg = JSON.parse(data.toString());
        opts.onEvent({ kind: 'message', data: msg });
      } catch {
        // ignore malformed
      }
    });

    ws.on('close', () => {
      if (connectTimer) { clearTimeout(connectTimer); connectTimer = null; }
      if (heartbeatTimer) clearInterval(heartbeatTimer);
      heartbeatTimer = null;
      opts.onEvent({ kind: 'close' });
      if (!closed && !closeCtrl.signal.aborted) {
        const delay = computeBackoff(attempt++);
        abortAwareDelay(delay, closeCtrl.signal)
          .then(() => connect())
          .catch(() => { /* aborted on close */ });
      }
    });

    ws.on('error', (err) => {
      opts.onEvent({ kind: 'error', error: err.message });
    });
  }

  connect();

  return {
    send(payload) {
      if (ws?.readyState === WebSocket.OPEN) {
        ws.send(typeof payload === 'string' ? payload : JSON.stringify(payload));
      }
    },
    updateIdentity(patch = {}) {
      if (Array.isArray(patch.models)) models = patch.models;
      if (typeof patch.defaultModel === 'string') defaultModel = patch.defaultModel;
      void dedupe('identity', () => sendIdentity());
    },
    async close() {
      closed = true;
      closeCtrl.abort();
      if (connectTimer) { clearTimeout(connectTimer); connectTimer = null; }
      if (heartbeatTimer) clearInterval(heartbeatTimer);
      if (ws) ws.close();
    },
  };
}
