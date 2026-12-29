// node-daemon/compaction_prefs.mjs — F17-Δ9 #18:
// How many tokens a conversation may have before it is shortened. Only used for
// engines whose conversation the node keeps; the others know their own limit.

export const DEFAULT_COMPACTION_WINDOWS = Object.freeze({
  deepseek: 100_000,
});

export function resolveCompactWindow(engine, overrides = {}) {
  const key = String(engine ?? '').trim().toLowerCase();
  const custom = Number(overrides?.[key]);
  if (Number.isFinite(custom) && custom >= 8000) return Math.round(custom);
  return DEFAULT_COMPACTION_WINDOWS[key] ?? 120_000;
}
