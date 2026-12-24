// node-daemon/executors/subagent_tracker.mjs — F17-Δ5 #8 + F17-Δ7 #6:
// Subagent-aware idle state, token/cost rollup, and agy done-vs-Stop grace.

export const ANTIGRAVITY_PARENT_WAKE_GRACE_MS = 2000;

export function shouldDeferDoneForSubagent({ engine, activeBackgroundCount, elapsedSinceDoneMs = 0 }) {
  if (activeBackgroundCount <= 0) return { defer: false, retryAfterMs: 0 };
  if (String(engine ?? '').toLowerCase() === 'agy' || String(engine ?? '').toLowerCase() === 'antigravity') {
    const remaining = Math.max(0, ANTIGRAVITY_PARENT_WAKE_GRACE_MS - elapsedSinceDoneMs);
    return { defer: remaining > 0, retryAfterMs: remaining };
  }
  return { defer: true, retryAfterMs: 0 };
}

export function createSubagentTracker(parentRunId) {
  let mainBusy = false;
  const activeBg = new Set(); // subagent ids or background shell ids
  const usage = {
    parentRunId,
    inputTokens: 0,
    outputTokens: 0,
    costUsd: 0,
    bySubagent: {},
  };

  return {
    setMainBusy(busy) {
      mainBusy = Boolean(busy);
    },
    startBackground(id) {
      if (id) activeBg.add(String(id));
    },
    finishBackground(id) {
      if (id) activeBg.delete(String(id));
    },
    recordUsage(sourceId, { inputTokens = 0, outputTokens = 0, costUsd = 0 } = {}) {
      const key = String(sourceId || 'main');
      const prev = usage.bySubagent[key] || { inputTokens: 0, outputTokens: 0, costUsd: 0 };
      const inp = Number(inputTokens) || 0;
      const out = Number(outputTokens) || 0;
      const cost = Number(costUsd) || 0;
      prev.inputTokens += inp;
      prev.outputTokens += out;
      prev.costUsd += cost;
      usage.bySubagent[key] = prev;
      usage.inputTokens += inp;
      usage.outputTokens += out;
      usage.costUsd += cost;
    },
    isIdle() {
      return !mainBusy && activeBg.size === 0;
    },
    activeCount() {
      return (mainBusy ? 1 : 0) + activeBg.size;
    },
    activeBackgroundIds() {
      return [...activeBg];
    },
    rollup() {
      return {
        parentRunId: usage.parentRunId,
        inputTokens: usage.inputTokens,
        outputTokens: usage.outputTokens,
        costUsd: Number(usage.costUsd.toFixed(6)),
        bySubagent: { ...usage.bySubagent },
      };
    },
  };
}
