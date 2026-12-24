import { useState } from 'react';

/**
 * F17-Δ11 #140: Error reference badge with 1-click copy.
 */
export function ErrorReference({ code, category }: { code: string; category?: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      type="button"
      data-slot="error-reference"
      title="Copy error reference"
      onClick={() => {
        void navigator.clipboard?.writeText(code);
        setCopied(true);
        setTimeout(() => setCopied(false), 1200);
      }}
      className="inline-flex items-center gap-1.5 rounded border border-border bg-muted px-2 py-0.5 font-mono text-[11px] hover:bg-accent"
    >
      {category ? <span className="text-muted-foreground">[{category}]</span> : null}
      <span>{code}</span>
      <span className="text-muted-foreground">{copied ? 'Copied' : 'Copy'}</span>
    </button>
  );
}
