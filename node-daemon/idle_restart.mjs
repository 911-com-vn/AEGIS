// node-daemon/idle_restart.mjs — F17-Δ9 #40 + Cloud Burst Idle Self-Exit:
// Idle self-restart policy when daemon is completely idle and RSS exceeds cap,
// and scale-to-zero idle self-exit for ephemeral cloud burst nodes.

export function shouldIdleRestart({ activeRuns = 0, idleMs = 0, rssBytes = 0, maxRssBytes = 1024 * 1024 * 1024, minIdleMs = 15 * 60 * 1000 }) {
  return activeRuns === 0 && idleMs >= minIdleMs && rssBytes > maxRssBytes;
}

export function shouldBurstIdleExit({ activeRuns = 0, idleMs = 0, maxIdleMs = 0 }) {
  return maxIdleMs > 0 && activeRuns === 0 && idleMs >= maxIdleMs;
}
