// admin-console/src/lib/recent_input.ts — F17-Δ16 #235:
// Keeps last 20 submitted prompts per scope (workspace/engine) for Up-arrow recall.

const MAX_RECENT = 20;

function keyFor(scope: string): string {
  return `aegis.recent_input.${scope || 'default'}`;
}

export function loadRecentInputs(scope: string): string[] {
  try {
    const raw = window.localStorage.getItem(keyFor(scope));
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed.filter((v): v is string => typeof v === 'string') : [];
  } catch {
    return [];
  }
}

export function pushRecentInput(scope: string, text: string): string[] {
  const trimmed = text.trim();
  if (!trimmed) return loadRecentInputs(scope);
  const existing = loadRecentInputs(scope).filter((v) => v !== trimmed);
  const next = [trimmed, ...existing].slice(0, MAX_RECENT);
  try {
    window.localStorage.setItem(keyFor(scope), JSON.stringify(next));
  } catch {
    // ignore storage errors
  }
  return next;
}
