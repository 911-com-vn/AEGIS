// node-daemon/lifecycle_gate.mjs — F17-Δ13 #186:
// Block new dispatches while daemon shutdown/upgrade is in progress.

export function createLifecycleGate() {
  let state = 'accepting'; // accepting | draining | stopped
  return {
    state: () => state,
    canAccept: () => state === 'accepting',
    beginDrain() { state = 'draining'; },
    markStopped() { state = 'stopped'; },
    resume() { state = 'accepting'; },
  };
}
