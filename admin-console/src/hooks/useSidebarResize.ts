import { useCallback, useState } from 'react';

const STORAGE_KEY = 'aegis.sidebar.width';
export const SIDEBAR_MIN = 180;
export const SIDEBAR_MAX = 360;
export const SIDEBAR_DEFAULT = 224;

export function clampSidebarWidth(px: number): number {
  if (!Number.isFinite(px)) return SIDEBAR_DEFAULT;
  return Math.max(SIDEBAR_MIN, Math.min(SIDEBAR_MAX, Math.round(px)));
}

/**
 * F17-Δ16 #248: Clamped resizable sidebar width persisted in localStorage
 * (adapted from Orca `useSidebarResize.ts`).
 */
export function useSidebarResize() {
  const [width, setWidth] = useState<number>(() => {
    try {
      const saved = Number(window.localStorage.getItem(STORAGE_KEY));
      return saved ? clampSidebarWidth(saved) : SIDEBAR_DEFAULT;
    } catch {
      return SIDEBAR_DEFAULT;
    }
  });

  const startResize = useCallback((startX: number) => {
    const startW = width;
    const onMove = (e: PointerEvent) => {
      const next = clampSidebarWidth(startW + (e.clientX - startX));
      setWidth(next);
      try {
        window.localStorage.setItem(STORAGE_KEY, String(next));
      } catch {
        // ignore storage quota errors
      }
    };
    const onUp = () => {
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
  }, [width]);

  return { width, startResize, setWidth };
}
