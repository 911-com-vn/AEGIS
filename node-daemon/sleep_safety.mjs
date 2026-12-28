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
