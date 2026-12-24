// node-daemon/agy_turn_usage.mjs — F17-Δ13 #197:
// Extract per-turn token usage from agy 1.6.3 ACP `_meta.antigravity.turnUsage`.

export function extractAgyTurnUsage(meta) {
  const u = meta?.antigravity?.turnUsage;
  if (!u || typeof u !== 'object') return null;
  return {
    inputTokens: Number(u.inputTokens ?? u.promptTokens ?? 0) || 0,
    outputTokens: Number(u.outputTokens ?? u.completionTokens ?? 0) || 0,
    costUsd: Number(u.costUsd ?? 0) || 0,
  };
}
