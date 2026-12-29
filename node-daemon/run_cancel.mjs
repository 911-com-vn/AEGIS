// node-daemon/run_cancel.mjs - stop a live run when the gateway cancels it.
//
// The gateway publishes aegis.v1.<ws>.run.cancel with the run id as payload
// (internal/router/approve.go). Every node receives it; the node holding the
// run stops it. The registry is the single record of "was this run cancelled",
// so every engine path and the retry loop consult the same answer.

const RUN_ID = /^[A-Za-z0-9_-]{1,128}$/;

/**
 * @param {{ttlMs?: number, maxEarly?: number, now?: () => number, log?: (m: string) => void}} [opts]
 */
export function createRunCancelRegistry(opts = {}) {
  const ttlMs = opts.ttlMs ?? 10 * 60_000;
  const maxEarly = opts.maxEarly ?? 2_000;
  const now = opts.now ?? Date.now;
  const log = opts.log ?? (() => {});
  const active = new Map();
  // Dispatch and cancel travel on different gateway connections, so a cancel
  // can arrive first. Remember it, or that run would start after being stopped.
  const early = new Map();

  const pruneEarly = () => {
    const cutoff = now() - ttlMs;
    for (const [id, at] of early) {
      if (at > cutoff && early.size <= maxEarly) break; // insertion order = age
      early.delete(id);
    }
  };

  const stop = (entry) => {
    if (!entry.stopper) return;
    Promise.resolve()
      .then(entry.stopper)
      .catch((err) => log(`aegis-node: stopping run ${entry.runId} failed: ${err?.message ?? err}`));
  };

  return {
    /** Track a run from the moment its dispatch is accepted. */
    begin(runId) {
      pruneEarly();
      const controller = new AbortController();
      const entry = { runId, controller, stopper: null, interrupter: null, interrupted: false };
      active.set(runId, entry);
      if (early.delete(runId)) controller.abort();
      return {
        get cancelled() { return controller.signal.aborted; },
        signal: controller.signal,
        /** Set how to stop what is running now; runs at once if already cancelled. */
        onStop(fn) {
          entry.stopper = fn;
          if (controller.signal.aborted) stop(entry);
        },
        /** An interrupt stopped the agent, so its exit is not a success. */
        get interrupted() { return entry.interrupted; },
        /**
         * Set how to interrupt what is running now; null when nothing can be.
         * fn returns whether the agent was reached.
         */
        onInterrupt(fn) { entry.interrupter = fn; },
        /** The run reached a terminal event. */
        end() {
          if (active.get(runId) === entry) active.delete(runId);
        },
      };
    },
    /** Whether this node still works on a run. */
    holds: (runId) => active.has(runId),
    /** @returns {'stopping'|'already'|'unknown'|'invalid'} */
    cancel(runId) {
      if (typeof runId !== 'string' || !RUN_ID.test(runId)) return 'invalid';
      const entry = active.get(runId);
      if (!entry) {
        early.set(runId, now());
        pruneEarly();
        return 'unknown';
      }
      if (entry.controller.signal.aborted) return 'already';
      entry.controller.abort();
      stop(entry);
      return 'stopping';
    },
    /**
     * Ask the agent of a run to stop, as Ctrl-C does.
     * 'unknown' means that this node does not hold the run.
     * @returns {Promise<'interrupted'|'not_interruptible'|'unknown'>}
     */
    async interrupt(runId) {
      const entry = active.get(runId);
      if (!entry) return 'unknown';
      if (!entry.interrupter || entry.controller.signal.aborted) return 'not_interruptible';
      const before = entry.interrupted;
      // Set first: the agent may exit before the interrupter returns.
      entry.interrupted = true;
      try {
        if (await entry.interrupter()) return 'interrupted';
      } catch (err) {
        log(`aegis-node: interrupting run ${runId} failed: ${err?.message ?? err}`);
      }
      entry.interrupted = before;
      return 'not_interruptible';
    },
  };
}
