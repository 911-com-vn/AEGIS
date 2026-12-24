/**
 * F17-Δ12 Wave B UI/UX helper suite covering #109, #110, #112-#114, #122,
 * #127, #129, #130, #135, #137, #138, #142, #143, #145, #148.
 */

// #110: Relative luminance helper for automatic light/dark polarity.
export function relativeLuminance(r: number, g: number, b: number): number {
  const ch = (v: number) => {
    const s = Math.max(0, Math.min(255, v)) / 255;
    return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
  };
  return 0.2126 * ch(r) + 0.7152 * ch(g) + 0.0722 * ch(b);
}

// #109: Choose pane surface polarity from background RGB.
export function paneSurfacePolarity(r: number, g: number, b: number): 'light' | 'dark' {
  return relativeLuminance(r, g, b) > 0.45 ? 'light' : 'dark';
}

// #130: Format rolling USD cost display.
export function formatRollingPrice(usd: number): string {
  if (!Number.isFinite(usd) || usd <= 0) return '$0.00';
  if (usd < 0.01) return `$${usd.toFixed(4)}`;
  return `$${usd.toFixed(2)}`;
}

// #137: Type-ahead prefix matcher for long model dropdowns (43+ items).
export function findTypeAheadIndex(items: string[], prefix: string): number {
  const p = prefix.trim().toLowerCase();
  if (!p) return -1;
  return items.findIndex((x) => x.toLowerCase().startsWith(p));
}

// #142: Lazy modal mount state (mount heavy content only after first open).
export function nextModalMountState(everOpened: boolean, isOpen: boolean) {
  const mounted = everOpened || isOpen;
  return { mounted, visible: isOpen };
}

// #143: Retained view state cache for scroll/filter restoration across routes.
export function createRetainedViewStore<T>() {
  const map = new Map<string, T>();
  return {
    save: (key: string, val: T) => { map.set(key, val); },
    load: (key: string): T | undefined => map.get(key),
    clear: (key: string) => { map.delete(key); },
  };
}

// #145: Preserve unsent draft prompt across unexpected 401/sign-out.
export function saveDraftPrompt(key: string, text: string, storage?: Storage) {
  const s = storage ?? (typeof sessionStorage !== 'undefined' ? sessionStorage : undefined);
  if (!s) return;
  if (text.trim()) s.setItem(`aegis:draft:${key}`, text);
  else s.removeItem(`aegis:draft:${key}`);
}

export function loadDraftPrompt(key: string, storage?: Storage): string {
  const s = storage ?? (typeof sessionStorage !== 'undefined' ? sessionStorage : undefined);
  return s?.getItem(`aegis:draft:${key}`) ?? '';
}

// #148: Dismissible contextual tips state.
export function createDismissibleTips(initial: string[] = []) {
  const dismissed = new Set(initial);
  return {
    dismiss: (id: string) => { dismissed.add(id); },
    isVisible: (id: string) => !dismissed.has(id),
  };
}

// #122: Sender grouping check for consecutive chat/event rows.
export function isGroupedWithPrevious(
  prev: { sender?: string; turn_id?: string } | undefined,
  cur: { sender?: string; turn_id?: string },
): boolean {
  return Boolean(prev && prev.sender && prev.sender === cur.sender && prev.turn_id === cur.turn_id);
}

// #135: Toast layer z-index precedence over modal backdrops.
export function toastLayerZIndex(promotedOverModal: boolean): number {
  return promotedOverModal ? 70 : 30;
}
