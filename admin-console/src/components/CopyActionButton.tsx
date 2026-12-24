import { useState } from 'react';

/**
 * F17-Δ22 #441: Unified 1-click CopyActionButton with transient check feedback.
 */
export function CopyActionButton({
  value,
  label = 'Copy',
  className = '',
}: {
  value: string;
  label?: string;
  className?: string;
}) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      type="button"
      data-slot="copy-action-button"
      title={`Copy ${value}`}
      onClick={(e) => {
        e.stopPropagation();
        void navigator.clipboard?.writeText(value);
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1200);
      }}
      className={`inline-flex items-center rounded border border-border px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-muted hover:text-foreground transition-colors ${className}`}
    >
      {copied ? '✓' : label}
    </button>
  );
}
