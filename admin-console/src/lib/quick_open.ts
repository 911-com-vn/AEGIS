// admin-console/src/lib/quick_open.ts — F17-Δ10 #99 + F17-Δ16 #201:
// Composed command filter: subsequence fuzzy score + keyword aliases + recency boost.

export function fuzzyScore(query: string, candidate: string): number {
  const q = query.trim().toLowerCase();
  const c = candidate.toLowerCase();
  if (!q) return 1;
  let qi = 0;
  let score = 0;
  let streak = 0;
  for (let i = 0; i < c.length && qi < q.length; i += 1) {
    if (c[i] === q[qi]) {
      qi += 1;
      streak += 1;
      score += 1 + streak;
    } else {
      streak = 0;
    }
  }
  return qi === q.length ? score : 0;
}

export interface CommandCandidate {
  to: string;
  label: string;
  category?: 'screen' | 'action' | 'node' | 'run';
  aliases?: string[];
}

export function composedCommandScore(
  query: string,
  item: CommandCandidate,
  recentPaths: string[] = [],
): number {
  const q = query.trim().toLowerCase();
  const recencyIdx = recentPaths.indexOf(item.to);
  const recencyBoost = recencyIdx >= 0 ? Math.max(1, 6 - recencyIdx) : 0;
  if (!q) return 1 + recencyBoost;

  let best = fuzzyScore(q, item.label) * 2;
  for (const alias of item.aliases ?? []) {
    const s = fuzzyScore(q, alias);
    if (s > best) best = s;
  }
  if (best === 0) return 0;
  const catWeight = item.category === 'screen' ? 2 : item.category === 'action' ? 1 : 0;
  return best + catWeight + recencyBoost;
}
