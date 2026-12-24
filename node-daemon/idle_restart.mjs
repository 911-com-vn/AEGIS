// node-daemon/idle_restart.mjs — F17-Δ9 #40:
// Idle self-restart policy when daemon is completely idle and RSS exceeds cap.

export function shouldIdleRestart({ activeRuns = 0, idleMs = 0, rssBytes = 0, maxRssBytes = 1024 * 1024 * 1024, minIdleMs = 15 * 60 * 1000 }) {
  return activeRuns === 0 && idleMs >= minIdleMs && rssBytes > maxRssBytes;
}
