// node-daemon/sleep_safety.mjs — Idle sleep safety qualification (Paperclip Wave 7 #9).
export function evaluateSleepQualification({
  activeRuns = 0,
  pendingOutbox = 0,
  activeLeases = 0,
  cleanupPending = false,
} = {}) {
  const blockers = [];
  if (activeRuns > 0) blockers.push('active_runs');
  if (pendingOutbox > 0) blockers.push('pending_outbox');
  if (activeLeases > 0) blockers.push('active_leases');
  if (cleanupPending) blockers.push('cleanup_pending');
  return { safeToSleep: blockers.length === 0, blockers };
}

// 911-688: OS sleep jump detection for the worker-thread watchdog. While the
// process is suspended the wall clock keeps running; on platforms whose
// monotonic clock stops during suspend, a wall-clock gap would otherwise look
// like a main-thread stall.
export const DEFAULT_SLEEP_JUMP_MS = 1_000;

export function isSleepJump({ wallDeltaMs = 0, monoDeltaMs = 0, thresholdMs = DEFAULT_SLEEP_JUMP_MS } = {}) {
  return wallDeltaMs - monoDeltaMs >= thresholdMs;
}
