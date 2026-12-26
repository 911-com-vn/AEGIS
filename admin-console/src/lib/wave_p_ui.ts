// admin-console/src/lib/wave_p_ui.ts — F17-Δ26 Wave P UI P2/P3 helpers (#403..#500).

export function slugifyWorkspaceName(raw: string): string {
  return raw
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 48) || 'workspace';
}

/**
 * Generates a canonical capability-compatible workspace ID matching ^ws_[a-z0-9_]+$
 * (fixing the legacy `ws-` hyphen bug that failed capability token validation).
 */
export function slugifyWorkspaceId(raw: string): string {
  const slug = raw
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '')
    .slice(0, 48);
  return slug ? `ws_${slug}` : '';
}

export function interpolateTemplateChips(template: string, vars: Record<string, string>): string {
  return template.replace(/\{\{\s*([a-zA-Z0-9_]+)\s*\}\}/g, (_m, k) => vars[k] ?? `{{${k}}}`);
}

export function smartTruncateTabTitle(title: string, maxChars = 22): string {
  if (title.length <= maxChars) return title;
  const head = Math.ceil((maxChars - 1) / 2);
  const tail = maxChars - 1 - head;
  return `${title.slice(0, head)}…${title.slice(title.length - tail)}`;
}

export function billingWordingFor(mode: 'quota' | 'payg'): string {
  return mode === 'quota' ? 'Included subscription quota' : 'Pay-as-you-go usage billing';
}

export function computeWrappedSummary(runs: Array<{ status: string; model?: string }>) {
  const byModel: Record<string, number> = {};
  let done = 0;
  for (const r of runs) {
    if (r.status === 'DONE') done += 1;
    if (r.model) byModel[r.model] = (byModel[r.model] ?? 0) + 1;
  }
  const topModel = Object.entries(byModel).sort((a, b) => b[1] - a[1])[0]?.[0] ?? '—';
  return { total: runs.length, done, topModel };
}

export function pruneExpiredTyping(entries: Array<{ user: string; atMs: number }>, nowMs: number, ttlMs = 5_000) {
  return entries.filter((e) => nowMs - e.atMs <= ttlMs);
}
