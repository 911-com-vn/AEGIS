// node-daemon/event_loop_probe.mjs — F17-Δ7 #36:
// Lightweight event-loop lag probe & stall summary.

export function createEventLoopDelayProbe({ warnThresholdMs = 250, now = Date.now } = {}) {
  let maxLagMs = 0;
  let stallCount = 0;
  let lastTick = now();

  return {
    sample(expectedIntervalMs = 100) {
      const t = now();
      const lagMs = Math.max(0, t - lastTick - expectedIntervalMs);
      lastTick = t;
      if (lagMs > maxLagMs) maxLagMs = lagMs;
      const stalled = lagMs >= warnThresholdMs;
      if (stalled) stallCount += 1;
      return { lagMs, stalled, maxLagMs, stallCount };
    },
    summary() {
      return { maxLagMs, stallCount, warnThresholdMs };
    },
  };
}
