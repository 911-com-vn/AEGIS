// node-daemon/session_freshness.mjs — Warm session Config Freshness guard
// (Paperclip Wave 4 adoption).
//
// Compares the current run's `config_fingerprint` against the fingerprint last
// observed for a warm `session_id`. If runtime-significant config changed (env,
// MCP grants, worker prompt, model/profile), returns `reuse: false` plus safe
// non-sensitive `driftCategories` so the executor starts a fresh session rather
// than resuming stale state.

/**
 * Compare saved vs next config fingerprints.
 * @param {{ fingerprint?: string, categories?: Record<string, string> } | null} saved
 * @param {{ fingerprint?: string, categories?: Record<string, string> } | null} next
 */
export function evaluateSessionFreshness(saved, next) {
  const nextFp = String(next?.fingerprint || '').trim();
  const savedFp = String(saved?.fingerprint || '').trim();
  if (!savedFp || !nextFp) {
    return { reuse: true, driftCategories: [] };
  }
  if (savedFp === nextFp) {
    return { reuse: true, driftCategories: [] };
  }
  const driftCategories = [];
  const savedCats = saved?.categories && typeof saved.categories === 'object' ? saved.categories : {};
  const nextCats = next?.categories && typeof next.categories === 'object' ? next.categories : {};
  const keys = new Set([...Object.keys(savedCats), ...Object.keys(nextCats)]);
  for (const k of [...keys].sort()) {
    if (savedCats[k] !== nextCats[k]) driftCategories.push(k);
  }
  if (driftCategories.length === 0) driftCategories.push('config');
  return { reuse: false, driftCategories };
}

/**
 * In-memory per-session freshness tracker for warm ACP / container sessions.
 */
export function createSessionFreshnessStore() {
  const bySession = new Map();
  return {
    checkAndRecord(sessionId, next) {
      const sid = String(sessionId || '').trim();
      if (!sid) return { reuse: true, driftCategories: [] };
      const saved = bySession.get(sid) ?? null;
      const decision = evaluateSessionFreshness(saved, next);
      if (next?.fingerprint) {
        bySession.set(sid, {
          fingerprint: String(next.fingerprint),
          categories: next.categories ? { ...next.categories } : {},
        });
      }
      return decision;
    },
    clear(sessionId) {
      bySession.delete(String(sessionId || '').trim());
    },
  };
}
