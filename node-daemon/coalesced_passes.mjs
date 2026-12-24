// node-daemon/coalesced_passes.mjs — F17-Δ13 #154:
// Collapse overlapping async reconcile/reload triggers into one trailing pass.

export function createCoalescedPass(runFn) {
  let running = false;
  let rerun = false;

  async function trigger() {
    if (running) {
      rerun = true;
      return;
    }
    running = true;
    try {
      do {
        rerun = false;
        await runFn();
      } while (rerun);
    } finally {
      running = false;
    }
  }

  return { trigger, isRunning: () => running };
}
