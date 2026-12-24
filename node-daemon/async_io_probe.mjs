// node-daemon/async_io_probe.mjs — F17-Δ18 #251:
// DaemonAsyncIoProbe (adapted from Orca docs/bug-reproductions/daemon-async-io-stall.md).
// Distinguishes an alive event loop from stalled async FS completion delivery.
// Never infers exit, replays input, or restarts healthy daemons automatically.

import fs from 'node:fs/promises';

export function createDaemonAsyncIoProbe({
  targetPath = process.execPath,
  deadlineMs = 5_000,
  successCacheMs = 30_000,
  statFn = fs.stat,
  now = () => Date.now(),
  onTransition = () => {},
} = {}) {
  let state = 'unknown';
  let lastOkAt = 0;
  let inFlight = null;

  async function probe() {
    const t = now();
    if (state === 'healthy' && t - lastOkAt < successCacheMs) {
      return { status: 'healthy', cached: true, elapsedMs: 0 };
    }
    if (!inFlight) {
      inFlight = (async () => {
        try {
          await statFn(targetPath);
        } catch {
          // Completion with an errno still proves async I/O progress.
        }
      })().finally(() => {
        inFlight = null;
      });
    }

    const startedAt = now();
    let timer;
    const timedOut = new Promise((resolve) => {
      timer = setTimeout(() => resolve('timeout'), deadlineMs);
      timer.unref?.();
    });

    const outcome = await Promise.race([
      inFlight.then(() => 'completed'),
      timedOut,
    ]);
    clearTimeout(timer);

    const elapsedMs = Math.max(0, now() - startedAt);
    const prev = state;
    if (outcome === 'completed') {
      state = 'healthy';
      lastOkAt = now();
      if (prev === 'stalled') onTransition('async-io-recovered', { elapsedMs });
      return { status: 'healthy', cached: false, elapsedMs };
    }
    state = 'stalled';
    if (prev !== 'stalled') onTransition('async-io-stalled', { elapsedMs });
    return { status: 'stalled', cached: false, elapsedMs };
  }

  return {
    probe,
    getState: () => state,
  };
}
