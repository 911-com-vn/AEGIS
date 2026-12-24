// admin-console/src/lib/visual_card.ts — F17-Δ10 #100:
// Safe chat visual card validator (rejects executable script tags / handlers).

export function isSafeVisualCardHTML(html: string): boolean {
  const low = html.toLowerCase();
  if (low.includes('<script') || low.includes('javascript:') || /\bon[a-z]+\s*=/.test(low)) {
    return false;
  }
  return true;
}
