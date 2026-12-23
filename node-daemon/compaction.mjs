// node-daemon/compaction.mjs — Background pre-compaction & cache-expiry
// compaction schedulers (F17-Δ4 #9, adapted from openbot-hub/openbot
// `background-compaction.ts` & `cache-expiry-compaction.ts`).

export const BACKGROUND_COMPACTION_SHARE = 0.65;
export const CACHE_EXPIRY_FIRE_SHARE = 0.9;
export const CACHE_EXPIRY_MIN_TOKENS = 100_000;
export const CACHE_EXPIRY_MIN_TTL_MS = 60 * 60_000;
export const CACHE_EXPIRY_LATE_LIMIT_MS = 60_000;

/**
 * Pure decision: should a session start preparing a background summary now?
 */
export function shouldPrepareCompaction({
  usedTokens,
  compactAtTokens,
  share = BACKGROUND_COMPACTION_SHARE,
}) {
  if (!Number.isFinite(usedTokens) || !Number.isFinite(compactAtTokens) || compactAtTokens <= 0) {
    return false;
  }
  return usedTokens >= compactAtTokens * share && usedTokens < compactAtTokens;
}

/**
 * Schedules compaction shortly before a long-lived prompt cache expires
 * (default: 90% of TTL, only when session >= 100k tokens and TTL >= 60m).
 */
export function createCacheExpiryCompactor({
  usedTokens,
  onCompact,
  enabled = () => true,
  fireShare = CACHE_EXPIRY_FIRE_SHARE,
  minTokens = CACHE_EXPIRY_MIN_TOKENS,
  minTtlMs = CACHE_EXPIRY_MIN_TTL_MS,
  lateLimitMs = CACHE_EXPIRY_LATE_LIMIT_MS,
  delayMsOverride,
  now = () => Date.now(),
  setTimer = setTimeout,
  clearTimer = clearTimeout,
} = {}) {
  const armed = new Map();

  function cancel(sessionId) {
    const entry = armed.get(sessionId);
    if (!entry) return false;
    clearTimer(entry.timer);
    armed.delete(sessionId);
    return true;
  }

  function idle(sessionId, ttlMs) {
    cancel(sessionId);
    if (!enabled() || ttlMs === null || ttlMs === undefined || ttlMs < minTtlMs) return false;
    const delayMs = delayMsOverride ?? Math.round(ttlMs * fireShare);
    const dueAt = now() + delayMs;
    const timer = setTimer(() => {
      armed.delete(sessionId);
      if (!enabled()) return;
      if (now() - dueAt > lateLimitMs) return;
      const tokens = typeof usedTokens === 'function' ? (usedTokens(sessionId) ?? 0) : 0;
      if (tokens < minTokens) return;
      onCompact?.(sessionId);
    }, delayMs);
    if (timer && typeof timer.unref === 'function') timer.unref();
    armed.set(sessionId, { timer, dueAt });
    return true;
  }

  function dispose() {
    for (const entry of armed.values()) clearTimer(entry.timer);
    armed.clear();
  }

  return {
    idle,
    cancel,
    dispose,
    size: () => armed.size,
  };
}
