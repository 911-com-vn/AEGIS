// node-daemon/verify_semaphore.mjs — Dual-Lane Verify Semaphore (Orca/Dify pattern).
//
// Decouples lightweight I/O-bound agent sessions (~100-250 MiB RAM each) from
// heavy CPU/RAM-bound compile+test verify containers (~1.3 GiB RAM, 4 vCPU).
// Allows a single 8 GiB Linux node to run 6-10 concurrent agent sessions while
// strictly capping simultaneous verify containers (e.g. AEGIS_VERIFY_MAX_CONCURRENCY=2).

export const MAX_VERIFY_CONCURRENCY = 16;

/**
 * Parse AEGIS_VERIFY_MAX_CONCURRENCY (0 = unbounded legacy default, 1..16).
 * @param {Record<string, string|undefined>} [env]
 * @returns {number}
 */
export function parseVerifyMaxConcurrency(env = process.env) {
  const raw = Number(env?.AEGIS_VERIFY_MAX_CONCURRENCY);
  if (!Number.isFinite(raw) || raw <= 0) return 0;
  return Math.min(MAX_VERIFY_CONCURRENCY, Math.max(1, Math.floor(raw)));
}

/**
 * Create a FIFO async semaphore with AbortSignal support so cancelled runs
 * immediately leave the verify queue without leaking slots.
 * @param {{ maxConcurrency?: number }} [opts]
 */
export function createVerifySemaphore({ maxConcurrency = 0 } = {}) {
  const limit = Number.isFinite(maxConcurrency) && maxConcurrency > 0 ? Math.floor(maxConcurrency) : 0;
  let active = 0;
  /** @type {Array<{ resolve: Function, reject: Function, enqueuedAt: number, onAbort?: Function, signal?: AbortSignal }>} */
  const waiters = [];

  function releaseOne() {
    active = Math.max(0, active - 1);
    while (waiters.length > 0 && (limit === 0 || active < limit)) {
      const next = waiters.shift();
      if (next.signal && next.onAbort) {
        next.signal.removeEventListener('abort', next.onAbort);
      }
      if (next.signal?.aborted) {
        continue;
      }
      active += 1;
      let released = false;
      next.resolve({
        waitedMs: Math.max(0, Date.now() - next.enqueuedAt),
        active,
        queued: waiters.length,
        release() {
          if (released) return;
          released = true;
          releaseOne();
        },
      });
      return;
    }
  }

  /**
   * Acquire a verify slot. When limit === 0 (disabled), resolves immediately.
   * @param {{ signal?: AbortSignal }} [opts]
   */
  function acquire({ signal } = {}) {
    if (signal?.aborted) {
      return Promise.reject(new Error('verify_queue_cancelled'));
    }
    if (limit === 0 || active < limit) {
      active += 1;
      let released = false;
      return Promise.resolve({
        waitedMs: 0,
        active,
        queued: waiters.length,
        release() {
          if (released) return;
          released = true;
          releaseOne();
        },
      });
    }
    return new Promise((resolve, reject) => {
      const entry = { resolve, reject, enqueuedAt: Date.now(), signal };
      if (signal) {
        entry.onAbort = () => {
          const idx = waiters.indexOf(entry);
          if (idx >= 0) waiters.splice(idx, 1);
          reject(new Error('verify_queue_cancelled'));
        };
        signal.addEventListener('abort', entry.onAbort, { once: true });
      }
      waiters.push(entry);
    });
  }

  const stats = () => ({ maxConcurrency: limit, active, queued: waiters.length });

  return { acquire, stats };
}
