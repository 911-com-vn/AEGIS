import { ErrorReference } from '~/components/ErrorReference';

/**
 * F17-Δ12 #146: Structured agent command failure card with diagnostic tag & retry.
 */
export function AgentCommandFailure({
  command,
  exitCode,
  stderrTail,
  category,
  onRetry,
}: {
  command: string;
  exitCode?: number | null;
  stderrTail?: string;
  category?: string;
  onRetry?: () => void;
}) {
  const code = `exit_${exitCode ?? 'unknown'}`;
  return (
    <div
      data-slot="agent-command-failure"
      className="rounded-xl border border-destructive/40 bg-destructive/5 p-3 space-y-2 text-xs"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="font-mono font-medium truncate">{command}</span>
        <ErrorReference code={code} category={category} />
      </div>
      {stderrTail ? (
        <pre className="max-h-32 overflow-auto rounded bg-muted p-2 font-mono text-[11px] whitespace-pre-wrap">
          {stderrTail}
        </pre>
      ) : null}
      {onRetry ? (
        <button
          type="button"
          onClick={onRetry}
          className="rounded-md border border-border bg-background px-2.5 py-1 hover:bg-muted"
        >
          Retry command
        </button>
      ) : null}
    </div>
  );
}
