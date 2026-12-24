import { useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { useMutation, useQuery } from '@tanstack/react-query';
import { getRun, runStreamURL, steerRun } from '~/api/runs';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { EventStream } from '~/components/EventStream';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { NativeChatRecoveryBanner } from '~/components/NativeChatRecoveryBanner';
import { DelayedLoadingStatus } from '~/components/DelayedLoadingStatus';
import { FollowUpsPanel } from '~/components/FollowUpsPanel';
import { TasksPanel, type TaskStep } from '~/components/TasksPanel';
import { ReferenceChip } from '~/components/ReferenceChip';
import { AgentCommandFailure } from '~/components/AgentCommandFailure';

function formatStarted(iso?: string): string {
  if (!iso) return '—';
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return '—';
  return new Date(ms).toLocaleString();
}

export default function RunDetail() {
  const { id = '' } = useParams();
  const [steerText, setSteerText] = useState('');
  const [steerStatus, setSteerStatus] = useState<string | null>(null);
  const [taskSteps, setTaskSteps] = useState<TaskStep[]>([]);
  const { data, isLoading, error } = useQuery({
    queryKey: ['run', id],
    queryFn: () => getRun(id),
    refetchInterval: 5_000,
  });
  const steer = useMutation({
    mutationFn: (text: string) => steerRun(id, text),
    onSuccess: () => {
      setSteerText('');
      setSteerStatus('Steering instruction sent.');
    },
    onError: (e: unknown) => {
      setSteerStatus(e instanceof Error ? e.message : String(e));
    },
  });
  return (
    <div className="space-y-4">
      <div>
        <Link to="/admin/runs" className="text-sm text-muted-foreground underline">← Runs</Link>
        <h1 className="text-2xl font-semibold mt-1">Run <code>{id}</code></h1>
      </div>
      {isLoading ? <DelayedLoadingStatus loading label="Loading run…" /> : null}
      {error ? <QueryErrorBanner resource="run" error={error} /> : null}
      {data ? <NativeChatRecoveryBanner status={data.status} runId={id} /> : null}
      {data ? (
        <div className="rounded-md border border-border p-4 text-sm space-y-2">
          <div className="flex flex-wrap gap-2">
            <ReferenceChip kind="run" value={id} />
            <ReferenceChip kind="work_item" value={data.workspace_id || 'ws_default'} />
          </div>
          <div><span className="text-muted-foreground">Status:</span> {data.status}</div>
          <div><span className="text-muted-foreground">Lane:</span> {data.lane || '—'}</div>
          <div><span className="text-muted-foreground">Started:</span> {formatStarted(data.created_at)}</div>
        </div>
      ) : null}
      {data && data.status === 'ERROR' ? (
        <AgentCommandFailure
          command={`run:${id}`}
          category="RUN_FAILED"
          stderrTail="Run terminated with ERROR status. Inspect the event stream below for the last diagnostic line."
        />
      ) : null}
      <form
        className="flex gap-2 items-center"
        onSubmit={(e) => {
          e.preventDefault();
          const t = steerText.trim();
          if (t) steer.mutate(t);
        }}
      >
        <Input
          value={steerText}
          onChange={(e) => setSteerText(e.target.value)}
          placeholder="Steer active ACP run mid-turn…"
        />
        <Button type="submit" size="sm" variant="outline" disabled={steer.isPending || !steerText.trim()}>
          {steer.isPending ? 'Sending…' : 'Steer'}
        </Button>
      </form>
      {steerStatus ? <p className="text-xs text-muted-foreground">{steerStatus}</p> : null}
      <FollowUpsPanel runId={id} />
      <TasksPanel steps={taskSteps} />
      <div>
        <h2 className="text-sm font-semibold mb-2">Event stream</h2>
        <EventStream
          url={runStreamURL(id)}
          onEvent={(ev) => {
            if (Array.isArray(ev.steps)) {
              setTaskSteps(ev.steps as TaskStep[]);
            }
          }}
        />
      </div>
    </div>
  );
}
