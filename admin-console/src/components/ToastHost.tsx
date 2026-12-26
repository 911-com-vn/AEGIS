import { useState } from 'react';
import { toastLayerZIndex } from '~/lib/ui_ux_wave_b';

export interface ToastItem {
  id: string;
  message: string;
  tone?: 'default' | 'success' | 'error';
}

type ToastListener = (toast: ToastItem) => void;
const toastListeners = new Set<ToastListener>();

export function emitToast(message: string, tone: ToastItem['tone'] = 'default') {
  const item: ToastItem = {
    id: `toast-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
    message,
    tone,
  };
  for (const fn of toastListeners) fn(item);
}

export function subscribeToasts(fn: ToastListener): () => void {
  toastListeners.add(fn);
  return () => {
    toastListeners.delete(fn);
  };
}

/**
 * F17-Δ22 #462 & F17-Δ12 #135: Compact stacking ToastHost (up to 4 items, pauses dismiss on hover, z-index precedence).
 */
export function ToastHost({
  items,
  onDismiss,
  promotedOverModal = false,
}: {
  items: ToastItem[];
  onDismiss: (id: string) => void;
  promotedOverModal?: boolean;
}) {
  const [hovered, setHovered] = useState(false);
  if (items.length === 0) return null;
  const visible = items.slice(-4);
  const zIndex = toastLayerZIndex(promotedOverModal);
  return (
    <div
      data-slot="toast-host"
      data-paused={hovered ? 'true' : 'false'}
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      style={{ zIndex }}
      className="fixed bottom-10 left-1/2 -translate-x-1/2 flex flex-col gap-1.5 items-center pointer-events-none"
    >
      {visible.map((t) => (
        <div
          key={t.id}
          role="status"
          className={`pointer-events-auto rounded-lg border px-3 py-1.5 text-xs shadow-md flex items-center gap-2 ${
            t.tone === 'error'
              ? 'border-destructive/40 bg-background text-destructive'
              : 'border-border bg-background text-foreground'
          }`}
        >
          <span>{t.message}</span>
          <button
            type="button"
            className="text-muted-foreground hover:text-foreground"
            aria-label="Dismiss notification"
            onClick={() => onDismiss(t.id)}
          >
            ×
          </button>
        </div>
      ))}
    </div>
  );
}
