import { useQuery } from '@tanstack/react-query';
import { listNodes } from '~/api/nodes';
import { getNodeMetrics } from '~/api/system';
import { isNoNode, selectActiveNode } from '~/api/node-selection';
import { Badge } from '~/components/ui/badge';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { HostRuntimeBadge } from '~/components/HostRuntimeBadge';
import { RadialProgress } from '~/components/RadialProgress';
import { CopyActionButton } from '~/components/CopyActionButton';
import { Sparkline } from '~/components/Sparkline';
import { RailPage } from '~/components/RailPage';
import type { NodeStatus } from '~/api/types';

function NodeStatusBadge({ status }: { status: NodeStatus }) {
  if (status === 'active') return <Badge variant="success">{status}</Badge>;
  if (status === 'standby') return <Badge variant="warning">{status}</Badge>;
  return <Badge variant="destructive">{status}</Badge>;
}

function ageOf(iso: string): string {
  const ms = Date.now() - new Date(iso).getTime();
  if (ms < 0) return '—';
  const s = Math.floor(ms / 1000);
  if (s < 60) return `${s}s ago`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ago`;
  return `${Math.floor(h / 24)}d ago`;
}

export default function Nodes() {
  const { data, isLoading, error } = useQuery({
    queryKey: ['nodes'],
    queryFn: listNodes,
    staleTime: 0,
    refetchInterval: 10_000,
  });
  const metricsQuery = useQuery({
    queryKey: ['system', 'node-metrics'],
    queryFn: () => getNodeMetrics(100),
    staleTime: 10_000,
    refetchInterval: 15_000,
    retry: false,
  });
  if (isLoading) return <p className="text-muted-foreground">Loading nodes…</p>;
  if (error) return <QueryErrorBanner resource="nodes" error={error} />;
  const items = data?.items ?? [];
  const metricsByNode = new Map<string, number[]>();
  for (const m of metricsQuery.data?.items ?? []) {
    const val = typeof m.cpu_pct === 'number' ? m.cpu_pct : (m.ram_used_pct ?? 0);
    const list = metricsByNode.get(m.node_id) ?? [];
    list.push(val);
    metricsByNode.set(m.node_id, list);
  }
  // F-learnings Task 5: healthy-first active selection; the NO_NODE sentinel
  // is never persisted and only ever used for display.
  // Allow 45s freshness window (10s heartbeat + 10s poll + jitter).
  const active = selectActiveNode(items, { now: new Date(), freshnessMs: 45_000 });
  return (
    <RailPage title="Nodes">
      {isNoNode(active) ? (
        <p className="mb-3 rounded-md border border-destructive/40 bg-destructive/10 p-2 text-sm text-destructive">
          No healthy node available - runs will queue until a node heartbeats.
        </p>
      ) : (
        <p className="mb-3 text-sm text-muted-foreground">
          Active node: <code className="text-foreground">{(active as (typeof items)[number]).id}</code>
        </p>
      )}
      <div className="rounded-md border border-border overflow-x-auto">
        <table className="w-full text-sm">
          <thead className="bg-muted/50 text-left">
            <tr>
              <th className="px-3 py-2">ID</th>
              <th className="px-3 py-2">Status</th>
              <th className="px-3 py-2">Runtime</th>
              <th className="px-3 py-2">Models</th>
              <th className="px-3 py-2">Region</th>
              <th className="px-3 py-2">Active runs</th>
              <th className="px-3 py-2">Last heartbeat</th>
            </tr>
          </thead>
          <tbody>
            {items.map((n) => {
              const labels = (n as { labels?: string[] }).labels ?? [];
              const isLocalOnly =
                !labels.some((l) => l.toLowerCase() === 'docker' || l.toLowerCase() === 'remote');
              const metricSeries = metricsByNode.get(n.id);
              const sparkValues =
                metricSeries && metricSeries.length >= 2
                  ? [...metricSeries].reverse().slice(-12)
                  : [0, n.active_runs, Math.max(0, n.active_runs), n.active_runs];
              return (
                <tr key={n.id} className={"border-t" + (!isNoNode(active) && n.id === (active as (typeof items)[number]).id ? " bg-muted/40" : "")}>
                  <td className="px-3 py-2">
                    <span className="inline-flex items-center gap-1.5">
                      <code>{n.id}</code>
                      <CopyActionButton value={n.id} />
                    </span>
                  </td>
                  <td className="px-3 py-2"><NodeStatusBadge status={n.status} /></td>
                  <td className="px-3 py-2">
                    <span className="inline-flex items-center gap-1">
                      <HostRuntimeBadge labels={labels} />
                      {isLocalOnly ? (
                        <span className="text-[10px] text-muted-foreground" title="Runs directly on local host">
                          local-only
                        </span>
                      ) : null}
                    </span>
                  </td>
                  <td className="px-3 py-2 text-xs" title={n.default_model ? `Default: ${n.default_model}` : undefined}>
                    {n.models?.length ?? 0}
                  </td>
                  <td className="px-3 py-2">{n.region}</td>
                  <td className="px-3 py-2">
                    <span className="inline-flex items-center gap-2">
                      <RadialProgress value={n.active_runs} max={10} />
                      <Sparkline values={sparkValues} label={`${n.id} load`} />
                    </span>
                  </td>
                  <td className="px-3 py-2 text-muted-foreground text-xs">{ageOf(n.last_heartbeat_at)}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </RailPage>
  );
}
