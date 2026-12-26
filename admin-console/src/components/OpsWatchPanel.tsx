import { useMemo } from 'react';
import { useQuery } from '@tanstack/react-query';
import { listRuns } from '~/api/runs';
import { getInterventions, type OpsStatus } from '~/api/system';
import { Badge } from '~/components/ui/badge';

export function OpsWatchPanel({ ops }: { ops?: OpsStatus }) {
  const runsQuery = useQuery({
    queryKey: ['runs'],
    queryFn: listRuns,
    staleTime: 10_000,
    retry: false,
  });
  const interventionsQuery = useQuery({
    queryKey: ['system-interventions'],
    queryFn: () => getInterventions(),
    staleTime: 15_000,
    retry: false,
  });

  const queueBuckets = useMemo(() => {
    const counts = new Map<string, { workspace: string; lane: string; live: number; queued: number }>();
    for (const r of runsQuery.data?.items ?? []) {
      const isLive = r.status === 'RUNNING';
      const isQueued = r.status === 'QUEUED' || r.status === 'PENDING';
      if (!isLive && !isQueued) continue;
      const key = `${r.workspace_id || 'ws_default'}|${r.lane || 'default'}`;
      const cur = counts.get(key) ?? {
        workspace: r.workspace_id || 'ws_default',
        lane: r.lane || 'default',
        live: 0,
        queued: 0,
      };
      if (isLive) cur.live += 1;
      if (isQueued) cur.queued += 1;
      counts.set(key, cur);
    }
    return Array.from(counts.values()).sort((a, b) => (b.live + b.queued) - (a.live + a.queued));
  }, [runsQuery.data]);

  const usedPct = Math.round(ops?.quota_groups?.most_constrained?.UsedPercent ?? 0);
  const nearBudgetCap = usedPct >= 80;

  return (
    <section className="max-w-[720px] rounded-xl border border-border bg-card p-4 space-y-3">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div>
          <h3 className="text-[15px] font-semibold">Budget Watch (F6) &amp; Fair-Share Queue (F9)</h3>
          <p className="text-xs text-muted-foreground">
            Warns at ≥80% quota utilization and summarizes live active/queued runs per workspace &amp; lane.
          </p>
        </div>
        <Badge variant={nearBudgetCap ? 'destructive' : usedPct > 0 ? 'secondary' : 'outline'}>
          quota: {usedPct}%{nearBudgetCap ? ' (≥80% warning)' : ''}
        </Badge>
      </div>
      {nearBudgetCap ? (
        <div
          role="alert"
          className="rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive"
        >
          Budget / quota watch alert: most constrained window has reached {usedPct}% (≥80% threshold).
        </div>
      ) : null}
      {queueBuckets.length === 0 ? (
        <p className="text-xs text-muted-foreground">No active or queued runs across workspaces.</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead className="bg-muted/50 text-left">
              <tr>
                <th className="px-2 py-1.5">Workspace</th>
                <th className="px-2 py-1.5">Lane</th>
                <th className="px-2 py-1.5 text-right">Running</th>
                <th className="px-2 py-1.5 text-right">Queued/Pending</th>
              </tr>
            </thead>
            <tbody>
              {queueBuckets.map((b) => (
                <tr key={`${b.workspace}|${b.lane}`} className="border-t">
                  <td className="px-2 py-1.5 font-mono">{b.workspace}</td>
                  <td className="px-2 py-1.5">{b.lane}</td>
                  <td className="px-2 py-1.5 text-right font-mono">{b.live}</td>
                  <td className="px-2 py-1.5 text-right font-mono">{b.queued}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <div className="border-t border-border pt-3 space-y-2">
        <div className="flex items-center justify-between gap-2 flex-wrap">
          <h4 className="text-xs font-semibold">Human Interventions (F12 D4)</h4>
          <Badge variant="outline">
            total: {interventionsQuery.data?.total ?? 0}
          </Badge>
        </div>
        {interventionsQuery.error ? (
          <p className="text-xs text-muted-foreground">
            Interventions unavailable ({interventionsQuery.error instanceof Error ? interventionsQuery.error.message : 'admin access required'}).
          </p>
        ) : (interventionsQuery.data?.items?.length ?? 0) === 0 ? (
          <p className="text-xs text-muted-foreground">No human interventions recorded yet.</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-xs">
              <thead className="bg-muted/50 text-left">
                <tr>
                  <th className="px-2 py-1">Workspace</th>
                  <th className="px-2 py-1">Lane</th>
                  <th className="px-2 py-1">Kind</th>
                  <th className="px-2 py-1 text-right">Count</th>
                </tr>
              </thead>
              <tbody>
                {interventionsQuery.data!.items.map((row, idx) => (
                  <tr key={`${row.workspace_id}|${row.lane}|${row.kind}|${idx}`} className="border-t">
                    <td className="px-2 py-1 font-mono">{row.workspace_id || '—'}</td>
                    <td className="px-2 py-1">{row.lane || '—'}</td>
                    <td className="px-2 py-1">
                      <Badge variant="secondary">{row.kind}</Badge>
                    </td>
                    <td className="px-2 py-1 text-right font-mono">{row.count}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </section>
  );
}
