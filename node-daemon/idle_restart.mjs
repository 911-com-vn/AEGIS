// node-daemon/idle_restart.mjs — F17-Δ9 #40 + Cloud Burst Idle Self-Exit:
// Idle self-restart policy when daemon is completely idle and RSS exceeds cap,
// and scale-to-zero idle self-exit for ephemeral cloud burst nodes.

export function shouldIdleRestart({ activeRuns = 0, idleMs = 0, rssBytes = 0, maxRssBytes = 1024 * 1024 * 1024, minIdleMs = 15 * 60 * 1000 }) {
  return activeRuns === 0 && idleMs >= minIdleMs && rssBytes > maxRssBytes;
}

export function shouldBurstIdleExit({ activeRuns = 0, idleMs = 0, maxIdleMs = 0 }) {
  return maxIdleMs > 0 && activeRuns === 0 && idleMs >= maxIdleMs;
}

// [911-687][M2.1] Pre-destroy guard: when an optional commitOracle(repoDir) is
// supplied (e.g. checkVmCommitsOnRemotes), idle exit refuses destructive
// teardown while unpushed commits or dirty files exist. Fail-closed: an oracle
// error or a malformed verdict retains. Without a guard behaviour is unchanged.
export async function evaluateBurstIdleExit({ activeRuns = 0, idleMs = 0, maxIdleMs = 0, commitOracle = null, repoDir = '' } = {}) {
  if (!shouldBurstIdleExit({ activeRuns, idleMs, maxIdleMs })) {
    return { exit: false, action: 'none', oracle: null, reason: 'not_idle' };
  }
  if (typeof commitOracle !== 'function') {
    return { exit: true, action: 'destroy', oracle: null, reason: 'idle_no_oracle' };
  }
  let oracle;
  try {
    oracle = await commitOracle(repoDir);
  } catch (err) {
    oracle = { safeToDestroy: false, action: 'stop_and_retain', reason: `oracle_error: ${String(err && err.message ? err.message : err).slice(0, 200)}` };
  }
  if (!oracle || oracle.safeToDestroy !== true) {
    return { exit: false, action: 'stop_and_retain', oracle, reason: (oracle && oracle.reason) || 'oracle_not_safe' };
  }
  return { exit: true, action: 'destroy', oracle, reason: oracle.reason || 'idle_clean' };
}
