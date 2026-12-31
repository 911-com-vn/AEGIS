import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { cancelFollowup, enqueueFollowup, listFollowups } from '~/api/runs';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';

/**
 * F17-Δ22 #478: Live FIFO Follow-up queue panel backed by
 * GET/POST/DELETE /api/v1/runs/:id/followups.
 */
export function followUpsRefetchInterval(isTerminal?: boolean): number | false {
  return isTerminal ? false : 10_000;
}

export function FollowUpsPanel({ runId, isTerminal = false }: { runId: string; isTerminal?: boolean }) {
  const qc = useQueryClient();
  const [text, setText] = useState('');
  const [busyMode, setBusyMode] = useState<'queue' | 'steer' | 'interrupt'>('queue');
  const query = useQuery({
    queryKey: ['followups', runId],
    queryFn: () => listFollowups(runId),
    enabled: Boolean(runId),
    refetchInterval: followUpsRefetchInterval(isTerminal),
    retry: false,
  });
  const add = useMutation({
    mutationFn: () => enqueueFollowup(runId, text.trim(), busyMode),
    onSuccess: () => {
      setText('');
      void qc.invalidateQueries({ queryKey: ['followups', runId] });
    },
  });
  const remove = useMutation({
    mutationFn: (itemId: string) => cancelFollowup(runId, itemId),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['followups', runId] }),
  });

  const items = query.data?.items ?? [];
  return (
    <section
      data-slot="followups-panel"
      className="rounded-md border border-border p-3 space-y-2 bg-muted/15"
    >
      <div className="flex items-center justify-between">
        <h2 className="text-xs font-semibold">Follow-up Queue ({items.length})</h2>
        <select
          aria-label="Busy message mode"
          value={busyMode}
          onChange={(e) => setBusyMode(e.target.value as 'queue' | 'steer' | 'interrupt')}
          className="rounded border border-border bg-background px-2 py-0.5 text-xs"
        >
          <option value="queue">queue</option>
          <option value="steer">steer</option>
          <option value="interrupt">interrupt</option>
        </select>
      </div>
      <form
        className="flex gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          if (text.trim()) add.mutate();
        }}
      >
        <Input
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder="Queue follow-up instruction…"
          className="h-8 text-xs"
        />
        <Button type="submit" size="sm" variant="outline" disabled={add.isPending || !text.trim()}>
          {add.isPending ? 'Adding…' : 'Queue'}
        </Button>
      </form>
      {items.length > 0 ? (
        <ul className="space-y-1 text-xs">
          {items.map((item, idx) => (
            <li key={item.id} className="flex items-center justify-between gap-2 rounded border border-border bg-background px-2 py-1">
              <span className="truncate">
                <span className="font-mono text-muted-foreground mr-1.5">#{idx + 1}</span>
                {item.text}
              </span>
              <button
                type="button"
                className="text-muted-foreground hover:text-destructive shrink-0"
                onClick={() => remove.mutate(item.id)}
              >
                Remove
              </button>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-xs text-muted-foreground">No queued follow-ups.</p>
      )}
    </section>
  );
}
