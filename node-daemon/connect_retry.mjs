// node-daemon/connect_retry.mjs — F17-Δ9 #30:
// Connection attempt timeout & attach backoff decoupled from turn retries.

export function nextConnectBackoffMs(attempt, { baseMs = 500, maxMs = 30_000 } = {}) {
  const n = Math.max(0, Number(attempt) || 0);
  return Math.min(maxMs, baseMs * Math.pow(2, n));
}

export const DEFAULT_CONNECT_TIMEOUT_MS = 10_000;
