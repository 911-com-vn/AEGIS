import { useEffect, useState, type ReactNode } from 'react';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';

/**
 * F17-Δ16 #219: Accessible ConfirmDialog replacing window.confirm().
 * Supports optional typed confirmation (`requireConfirmText`) for S4 destructive approvals.
 */
export function ConfirmDialog({
  open,
  title,
  description,
  confirmLabel = 'Confirm',
  cancelLabel = 'Cancel',
  destructive = false,
  requireConfirmText,
  confirmHint,
  confirmDisabled = false,
  children,
  onConfirm,
  onCancel,
}: {
  open: boolean;
  title: string;
  description: string;
  confirmLabel?: string;
  cancelLabel?: string;
  destructive?: boolean;
  requireConfirmText?: string;
  confirmHint?: string;
  confirmDisabled?: boolean;
  children?: ReactNode;
  onConfirm: (typedText?: string) => void;
  onCancel: () => void;
}) {
  const [typed, setTyped] = useState('');

  useEffect(() => {
    if (!open) {
      setTyped('');
      return;
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onCancel();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onCancel]);

  if (!open) return null;

  const trimmed = typed.trim();
  const textMatches = !requireConfirmText || trimmed === requireConfirmText;
  const isDisabled = confirmDisabled || !textMatches;

  return (
    <div
      role="alertdialog"
      aria-modal="true"
      aria-label={title}
      className="fixed inset-0 z-50 bg-black/40 flex items-center justify-center p-4"
      onClick={onCancel}
    >
      <div
        className="w-full max-w-md rounded-xl border border-border bg-background p-5 shadow-lg space-y-3"
        onClick={(e) => e.stopPropagation()}
      >
        <h2 className="text-base font-semibold">{title}</h2>
        <p className="text-sm text-muted-foreground">{description}</p>
        {children}
        {requireConfirmText ? (
          <div className="space-y-1.5 pt-1">
            <label className="block text-xs text-muted-foreground">
              {confirmHint ?? (
                <>
                  Type <code className="rounded bg-muted px-1 py-0.5 text-foreground">{requireConfirmText}</code> to confirm:
                </>
              )}
            </label>
            <Input
              autoFocus
              aria-label="Confirmation text"
              value={typed}
              onChange={(e) => setTyped(e.target.value)}
              placeholder={requireConfirmText}
              className="font-mono text-xs"
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !isDisabled) onConfirm(trimmed);
              }}
            />
          </div>
        ) : null}
        <div className="flex justify-end gap-2 pt-2">
          <Button variant="ghost" size="sm" onClick={onCancel}>
            {cancelLabel}
          </Button>
          <Button
            variant={destructive ? 'destructive' : 'default'}
            size="sm"
            disabled={isDisabled}
            onClick={() => onConfirm(requireConfirmText ? trimmed : undefined)}
          >
            {confirmLabel}
          </Button>
        </div>
      </div>
    </div>
  );
}
