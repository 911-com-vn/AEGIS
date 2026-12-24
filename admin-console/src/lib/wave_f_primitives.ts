// admin-console/src/lib/wave_f_primitives.ts — F17-Δ16 LIB_READY helpers:
// #206 menu pointer highlight sync, #207 focus guard, #215 portal container ref,
// #216 sliding tab index calc, #220 field error format, #237 inline success,
// #238 mounted guard, #247 link/file reference extraction.

export function syncMenuActiveIndex(current: number, count: number, delta: number): number {
  if (count <= 0) return -1;
  if (current < 0) return delta >= 0 ? 0 : count - 1;
  return (current + delta + count) % count;
}

export function shouldPreserveMenuFocus(activeTagName?: string): boolean {
  const tag = (activeTagName ?? '').toUpperCase();
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT';
}

export function slidingTabOffset(activeIndex: number, widths: number[]): { left: number; width: number } {
  let left = 0;
  for (let i = 0; i < activeIndex && i < widths.length; i += 1) {
    left += widths[i];
  }
  return { left, width: widths[activeIndex] ?? 0 };
}

export interface DetectedRef {
  kind: 'url' | 'file';
  value: string;
}

export function extractLinkAndFileRefs(text: string): DetectedRef[] {
  const refs: DetectedRef[] = [];
  const urlRe = /https?:\/\/[^\s)>"']+/g;
  const fileRe = /(?:^|\s)((?:[A-Za-z]:\\|\.{0,2}\/)?[A-Za-z0-9_.-]+(?:[\\/][A-Za-z0-9_.-]+)+\.[A-Za-z0-9]{1,8})(?::\d+)?/g;
  for (const m of text.matchAll(urlRe)) {
    refs.push({ kind: 'url', value: m[0] });
  }
  for (const m of text.matchAll(fileRe)) {
    refs.push({ kind: 'file', value: m[1] });
  }
  return refs;
}

export function formatFieldError(message?: string | null): string | null {
  if (!message) return null;
  const trimmed = message.trim();
  return trimmed.length > 0 ? trimmed : null;
}

export function createInlineSuccessState(durationMs = 1500) {
  let timer: ReturnType<typeof setTimeout> | null = null;
  let active = false;
  return {
    trigger(onChange: (v: boolean) => void) {
      active = true;
      onChange(true);
      if (timer) clearTimeout(timer);
      timer = setTimeout(() => {
        active = false;
        onChange(false);
      }, durationMs);
    },
    isActive: () => active,
    dispose() {
      if (timer) clearTimeout(timer);
      timer = null;
    },
  };
}
