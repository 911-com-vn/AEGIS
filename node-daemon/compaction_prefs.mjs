// node-daemon/compaction_prefs.mjs — F17-Δ9 #18:
// Per-user/engine context compaction window preferences.

export const DEFAULT_COMPACTION_WINDOWS = Object.freeze({
  claude: 180_000,
  codex: 160_000,
  agy: 180_000,
  opencode: 120_000,
});

export function resolveCompactWindow(engine, overrides = {}) {
  const key = String(engine ?? '').trim().toLowerCase();
  const custom = Number(overrides?.[key]);
  if (Number.isFinite(custom) && custom >= 8000) return Math.round(custom);
  return DEFAULT_COMPACTION_WINDOWS[key] ?? 120_000;
}
