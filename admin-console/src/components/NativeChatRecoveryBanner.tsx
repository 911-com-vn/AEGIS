import { Link } from 'react-router-dom';
import { Button } from '~/components/ui/button';

/**
 * F17-Δ16 #241: Recovery banner shown on orphaned/failed runs with explicit
 * next action (adapted from Orca `native-chat-recovery`).
 */
export function NativeChatRecoveryBanner({
  status,
  runId,
  onRetry,
}: {
  status: string;
  runId: string;
  onRetry?: () => void;
}) {
  const normalized = status.toUpperCase();
  if (normalized !== 'ORPHANED' && normalized !== 'ERROR' && normalized !== 'FAILED') {
    return null;
  }
  return (
    <div
      role="status"
      data-slot="chat-recovery-banner"
      className="rounded-lg border border-border bg-muted/60 px-4 py-3 flex items-center justify-between gap-3 flex-wrap"
    >
      <div className="text-sm">
        <span className="font-medium">Session interrupted ({normalized})</span>{' '}
        <span className="text-muted-foreground">
          — run <code>{runId}</code> stopped before completion. Dispatch a follow-up run or inspect events below.
        </span>
      </div>
      <div className="flex items-center gap-2 shrink-0">
        {onRetry ? (
          <Button size="sm" variant="outline" onClick={onRetry}>
            Retry
          </Button>
        ) : null}
        <Button size="sm" variant="ghost" asChild>
          <Link to="/admin/runs">New run</Link>
        </Button>
      </div>
    </div>
  );
}
