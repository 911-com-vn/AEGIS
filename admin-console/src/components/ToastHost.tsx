import { useState } from 'react';

export interface ToastItem {
  id: string;
  message: string;
  tone?: 'default' | 'success' | 'error';
}

/**
 * F17-Δ22 #462: Compact stacking ToastHost (up to 4 items, pauses dismiss on hover).
 */
export function ToastHost({
  items,
  onDismiss,
}: {
  items: ToastItem[];
  onDismiss: (id: string) => void;
}) {
  const [hovered, setHovered] = useState(false);
  if (items.length === 0) return null;
  const visible = items.slice(-4);
  return (
    <div
      data-slot="toast-host"
      data-paused={hovered ? 'true' : 'false'}
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      className="fixed bottom-10 left-1/2 -translate-x-1/2 z-50 flex flex-col gap-1.5 items-center pointer-events-none"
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
