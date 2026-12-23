// node-daemon/tunnel.mjs — Outbound WSS tunnel to Gateway (arch §11.1)
//
// Reconnect with exponential backoff + jitter (per arch §11.1).
// Heartbeats: 10s (3 missed = run.orphaned per arch §11.1).
// Gateway URL provided by AEGIS_GATEWAY_WSS_URL env or --gateway-url flag.

import WebSocket from 'ws';
import { parseRunnerLabels } from './container.mjs';

// F17 §8.1 / W13: runner labels advertised by the node (AEGIS_RUNNER_LABELS),
// e.g. "linux,docker,isolation:gvisor". Parsing lives in container.mjs so it
// is testable without the ws package and mirrors Go's cluster.SanitizeLabels.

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
  const exp = Math.min(cap, base * 2 ** attempt);
  const offset = exp * jitter * (Math.random() * 2 - 1);
  return Math.max(100, Math.round(exp + offset));
}

/**
 * Create a tunnel. Connects, sends heartbeats, reconnects on failure.
 * @param {{url: string, nodeId: string, labels?: string[], onEvent: Function, heartbeatMs?: number}} opts
 */
export function createTunnel(opts) {
  const heartbeatMs = opts.heartbeatMs ?? 10_000;
  const labels = parseRunnerLabels(opts.labels);
  let models = Array.isArray(opts.models) ? opts.models : [];
  let defaultModel = typeof opts.defaultModel === 'string' ? opts.defaultModel : '';
  let ws = null;
  let attempt = 0;
  let closed = false;
  let heartbeatTimer = null;

  function sendIdentity() {
    if (ws?.readyState !== WebSocket.OPEN) return;
    ws.send(JSON.stringify({
      kind: 'identity',
      node_id: opts.nodeId,
      labels,
      ...(models.length > 0 ? { models } : {}),
      ...(defaultModel ? { default_model: defaultModel } : {}),
    }));
  }

  function connect() {
    if (closed) return;
    ws = new WebSocket(opts.url);

    ws.on('open', () => {
      attempt = 0;
      opts.onEvent({ kind: 'open' });
      // Send identity on open (F17 §8.1: labels let the gateway's PickNodeFor
      // match runnerLabels / isolation:* to this node; models populate the UI).
      sendIdentity();
      heartbeatTimer = setInterval(() => {
        if (ws?.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ kind: 'heartbeat', ts: Date.now() }));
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
      if (heartbeatTimer) clearInterval(heartbeatTimer);
      heartbeatTimer = null;
      opts.onEvent({ kind: 'close' });
      if (!closed) {
        const delay = computeBackoff(attempt++);
        setTimeout(connect, delay);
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
      sendIdentity();
    },
    async close() {
      closed = true;
      if (heartbeatTimer) clearInterval(heartbeatTimer);
      if (ws) ws.close();
    },
  };
}
