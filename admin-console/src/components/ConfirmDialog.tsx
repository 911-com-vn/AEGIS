import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';

const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

function getFocusableElements(container: HTMLElement | null): HTMLElement[] {
  if (!container) return [];
  return Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (el) => !el.hasAttribute('disabled') && el.getAttribute('aria-hidden') !== 'true',
  );
}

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
  const panelRef = useRef<HTMLDivElement>(null);
  const confirmInputRef = useRef<HTMLInputElement>(null);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const wasOpenRef = useRef(false);

  useEffect(() => {
    const wasOpen = wasOpenRef.current;
    wasOpenRef.current = open;
    if (!open) {
      setTyped('');
      if (wasOpen) {
        if (previousFocusRef.current?.isConnected) {
          previousFocusRef.current.focus();
        }
        previousFocusRef.current = null;
      }
      return;
    }
    if (!wasOpen) {
      previousFocusRef.current = document.activeElement as HTMLElement | null;
      if (confirmInputRef.current) {
        confirmInputRef.current.focus();
      } else {
        const focusables = getFocusableElements(panelRef.current);
        if (focusables.length > 0) {
          focusables[0].focus();
        } else {
          panelRef.current?.focus();
        }
      }
    }
  }, [open]);

  useEffect(() => {
    return () => {
      if (wasOpenRef.current && previousFocusRef.current?.isConnected) {
        previousFocusRef.current.focus();
        previousFocusRef.current = null;
        wasOpenRef.current = false;
      }
    };
  }, []);

  useEffect(() => {
    if (!open) return;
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
      onKeyDown={(e) => {
        if (e.key !== 'Tab') return;
        const focusables = getFocusableElements(panelRef.current);
        e.preventDefault();
        if (focusables.length === 0) {
          panelRef.current?.focus();
        } else if (focusables.length === 1) {
          focusables[0].focus();
        } else {
          const active = document.activeElement as HTMLElement | null;
          const idx = active ? focusables.indexOf(active) : -1;
          if (e.shiftKey) {
            const prev = idx <= 0 ? focusables[focusables.length - 1] : focusables[idx - 1];
            prev.focus();
          } else {
            const next = idx === -1 || idx >= focusables.length - 1 ? focusables[0] : focusables[idx + 1];
            next.focus();
          }
        }
      }}
    >
      <div
        ref={panelRef}
        tabIndex={-1}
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
              ref={confirmInputRef}
              aria-label="Confirmation text"
              value={typed}
              onChange={(e) => setTyped(e.target.value)}
              placeholder={requireConfirmText}
              className="font-mono text-xs"
              onKeyDown={(e) => {
                if (e.nativeEvent.isComposing || e.keyCode === 229) return;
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
