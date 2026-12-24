// node-daemon/stall_stack.mjs — F17-Δ9 #37:
// Capture bounded stack metadata when the main loop stalls.

export function buildStallStackReport({ lagMs, label = 'main_loop', err = new Error('stall_capture') }) {
  const frames = String(err?.stack ?? '')
    .split('\n')
    .slice(1, 16)
    .map((l) => l.trim());
  return { ts: new Date().toISOString(), label, lagMs: Math.round(lagMs), frames };
}
