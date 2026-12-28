import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { listTaskSessions, rotateTaskSession } from '~/api/memory';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { emitToast } from '~/components/ToastHost';

/**
 * Wave Mem-2: Persistent agent_task_sessions with Adapter-Aware Compaction
 * Rotation advice and 1-click Force Rotate.
 */
export function TaskSessionsPanel({ workspaceId }: { workspaceId: string }) {
  const qc = useQueryClient();
  const wsId = workspaceId.trim();

  const query = useQuery({
    queryKey: ['agent-task-sessions', wsId],
    queryFn: () => listTaskSessions(wsId),
    enabled: wsId.length > 0,
    retry: false,
  });

  const rotateMut = useMutation({
    mutationFn: (sessionId: string) => rotateTaskSession(wsId, sessionId),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ['agent-task-sessions', wsId] });
      emitToast(`Rotated session ${res.session.id} (${res.session.adapter_type}).`, 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const sessions = query.data?.sessions ?? [];

  return (
    <section
      className="rounded-md border border-border p-4 space-y-3"
      data-testid="task-sessions-panel"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-lg font-semibold">Agent Task Sessions & Adapter Rotation (Mem-2)</h2>
          <p className="text-xs text-muted-foreground">
            Track persistent (Agent, Adapter, Task) sessions with adapter-aware compaction advice and 1-click rotation.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Badge variant="outline" className="font-mono">{wsId || '—'}</Badge>
          <Button size="sm" variant="outline" disabled={!wsId} onClick={() => void query.refetch()}>
            Refresh
          </Button>
        </div>
      </div>

      {query.error ? (
        <QueryErrorBanner resource="task sessions" error={query.error} />
      ) : query.isLoading ? (
        <p className="text-xs text-muted-foreground">Loading task sessions…</p>
      ) : sessions.length === 0 ? (
        <p className="text-xs text-muted-foreground">No active Agent Task Sessions in {wsId}.</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead>
              <tr className="border-b border-border text-left text-muted-foreground">
                <th className="py-1.5 pr-3">Agent</th>
                <th className="py-1.5 pr-3">Adapter</th>
                <th className="py-1.5 pr-3">Task Key</th>
                <th className="py-1.5 pr-3">Runs</th>
                <th className="py-1.5 pr-3">Input Tokens</th>
                <th className="py-1.5 pr-3">Compaction Advice</th>
                <th className="py-1.5 text-right">Action</th>
              </tr>
            </thead>
            <tbody>
              {sessions.map((s) => (
                <tr key={s.id} className="border-b border-border/60">
                  <td className="py-1.5 pr-3 font-mono">{s.agent_id}</td>
                  <td className="py-1.5 pr-3">
                    <Badge variant="outline" className="font-mono">{s.adapter_type}</Badge>
                  </td>
                  <td className="py-1.5 pr-3 font-mono">{s.task_key}</td>
                  <td className="py-1.5 pr-3 font-mono">{s.run_count}</td>
                  <td className="py-1.5 pr-3 font-mono">
                    {s.cumulative_input_tokens.toLocaleString()}
                  </td>
                  <td className="py-1.5 pr-3">
                    <Badge variant={s.rotation_advice.should_rotate ? 'destructive' : 'secondary'}>
                      {s.rotation_advice.should_rotate
                        ? `Rotate: ${s.rotation_advice.reason}`
                        : s.rotation_advice.reason}
                    </Badge>
                  </td>
                  <td className="py-1.5 text-right">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={rotateMut.isPending}
                      onClick={() => rotateMut.mutate(s.id)}
                    >
                      Rotate Session
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
