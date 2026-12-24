// node-daemon/ack_batch.mjs — F17-Δ6 #31: Batched Relay ACKs
// (adapted from Orca `provider-relay-ack-batch.ts`).
// One shared timer per node connection (1000ms cadence, 25ms coalesce window,
// bounded batch size) instead of one timer/RPC per active run.

export const RELAY_ACK_CADENCE_MS = 1000;
export const RELAY_ACK_BATCH_WINDOW_MS = 25;
export const RELAY_ACKS_MAX = 64;

export function createAckBatcher({
  sendBatch,
  cadenceMs = RELAY_ACK_CADENCE_MS,
  batchWindowMs = RELAY_ACK_BATCH_WINDOW_MS,
  maxBatch = RELAY_ACKS_MAX,
} = {}) {
  const due = new Set();
  const queued = [];
  let cadenceTimer = null;
  let flushTimer = null;

  function schedule(fn) {
    due.add(fn);
    if (!cadenceTimer) {
      cadenceTimer = setTimeout(() => {
        cadenceTimer = null;
        const tasks = [...due];
        due.clear();
        for (const t of tasks) t();
      }, cadenceMs);
      if (typeof cadenceTimer.unref === 'function') cadenceTimer.unref();
    }
    return () => {
      due.delete(fn);
      if (due.size === 0 && cadenceTimer) {
        clearTimeout(cadenceTimer);
        cadenceTimer = null;
      }
    };
  }

  async function flush() {
    flushTimer = null;
    if (queued.length === 0) return;
    const all = queued.splice(0, queued.length);
    for (let i = 0; i < all.length; i += maxBatch) {
      const slice = all.slice(i, i + maxBatch);
      try {
        const res = await sendBatch(slice.map((s) => s.payload));
        for (const s of slice) s.resolve(res);
      } catch (err) {
        for (const s of slice) s.reject(err);
      }
    }
  }

  function ack(payload) {
    return new Promise((resolve, reject) => {
      queued.push({ payload, resolve, reject });
      if (!flushTimer) {
        flushTimer = setTimeout(() => { void flush(); }, batchWindowMs);
        if (typeof flushTimer.unref === 'function') flushTimer.unref();
      }
    });
  }

  return { schedule, ack, flush, pendingCount: () => queued.length };
}
