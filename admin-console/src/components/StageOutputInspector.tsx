import { useState } from 'react';

export interface StageOutputInspectorProps {
  stageName: string;
  output: unknown;
  /** Threshold in bytes above which a LargeDataAlert is shown instead of eager full render (DF-25). */
  largeThresholdBytes?: number;
  onDownloadRaw?: () => void;
}

const DEFAULT_LARGE_THRESHOLD_BYTES = 256 * 1024;
const PREVIEW_CHAR_LIMIT = 4000;

export function StageOutputInspector({
  stageName,
  output,
  largeThresholdBytes = DEFAULT_LARGE_THRESHOLD_BYTES,
  onDownloadRaw,
}: StageOutputInspectorProps) {
  const [expanded, setExpanded] = useState(false);

  let serialized = '';
  try {
    serialized = typeof output === 'string' ? output : JSON.stringify(output ?? null, null, 2);
  } catch {
    serialized = '[unserializable output]';
  }
  const byteSize = new TextEncoder().encode(serialized).length;
  const isLarge = byteSize > largeThresholdBytes;
  const displayText =
    isLarge && !expanded ? `${serialized.slice(0, PREVIEW_CHAR_LIMIT)}\n… [preview truncated]` : serialized;

  return (
    <section
      aria-label={`Stage output inspector: ${stageName}`}
      className="rounded-lg border border-border bg-card p-3 text-xs"
    >
      <div className="flex items-center justify-between gap-2 pb-2">
        <div className="font-medium text-foreground">
          {stageName} <span className="text-muted-foreground">({byteSize.toLocaleString()} B)</span>
        </div>
        <div className="flex items-center gap-2">
          {isLarge && (
            <button
              type="button"
              onClick={() => setExpanded((v) => !v)}
              className="rounded border border-border px-2 py-0.5 text-xs hover:bg-muted"
            >
              {expanded ? 'Show preview' : 'Render full output'}
            </button>
          )}
          {onDownloadRaw && (
            <button
              type="button"
              onClick={onDownloadRaw}
              className="rounded border border-border px-2 py-0.5 text-xs hover:bg-muted"
            >
              Download raw
            </button>
          )}
        </div>
      </div>

      {isLarge && !expanded && (
        <div
          role="alert"
          className="mb-2 rounded border border-amber-500/40 bg-amber-500/10 px-2.5 py-1.5 text-amber-800 dark:text-amber-200"
        >
          Large payload ({Math.round(byteSize / 1024)} KB). Showing the first {PREVIEW_CHAR_LIMIT} characters to keep the console responsive.
        </div>
      )}

      <pre className="max-h-96 overflow-auto rounded bg-muted/50 p-2 font-mono text-[11px] leading-relaxed">
        {displayText}
      </pre>
    </section>
  );
}
