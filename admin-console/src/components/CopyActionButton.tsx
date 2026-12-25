import { useEffect, useRef, useState } from 'react';
import { createInlineSuccessState } from '~/lib/wave_f_primitives';
import { emitToast } from '~/components/ToastHost';

/**
 * F17-Δ22 #441 & F17-Δ16 #237: Unified 1-click CopyActionButton with transient check feedback.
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
  const successRef = useRef(createInlineSuccessState(1200));
  useEffect(() => () => successRef.current.dispose(), []);
  return (
    <button
      type="button"
      data-slot="copy-action-button"
      title={`Copy ${value}`}
      onClick={(e) => {
        e.stopPropagation();
        void navigator.clipboard?.writeText(value);
        successRef.current.trigger(setCopied);
        emitToast(`Copied ${value}`, 'success');
      }}
      className={`inline-flex items-center rounded border border-border px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-muted hover:text-foreground transition-colors ${className}`}
    >
      {copied ? '✓' : label}
    </button>
  );
}
