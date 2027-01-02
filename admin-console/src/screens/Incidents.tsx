import { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ackIncident,
  listIncidents,
  resolveIncident,
  type IncidentRecord,
  type RootCauseLayer,
} from '~/api/incidents';
import { Button } from '~/components/ui/button';

const LAYER_STYLES: Record<RootCauseLayer, string> = {
  infra: 'bg-red-500/15 text-red-300 border-red-500/40',
  provider: 'bg-amber-500/15 text-amber-300 border-amber-500/40',
  policy: 'bg-purple-500/15 text-purple-300 border-purple-500/40',
  code: 'bg-sky-500/15 text-sky-300 border-sky-500/40',
  unknown: 'bg-zinc-500/15 text-zinc-300 border-zinc-500/40',
};

function fmtTime(iso?: string | null): string {
  if (!iso) return '—';
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString();
}

export default function Incidents() {
  const qc = useQueryClient();
  const [statusFilter, setStatusFilter] = useState<string>('');
  const [layerFilter, setLayerFilter] = useState<string>('');
  const [selectedId, setSelectedId] = useState<string | null>(null);

  const { data, isLoading, error, refetch, isFetching } = useQuery({
    queryKey: ['incidents', statusFilter, layerFilter],
    queryFn: () =>
      listIncidents({
        status: statusFilter || undefined,
        root_cause_layer: layerFilter || undefined,
        limit: 100,
      }),
    refetchInterval: 15_000,
  });

  const items = data?.items ?? [];

  const counts = useMemo(() => {
    let openCritical = 0;
    let openWarn = 0;
    let acked = 0;
    let resolved = 0;
    for (const it of items) {
      if (it.status === 'resolved') resolved++;
      else if (it.status === 'acked') acked++;
      else if (it.severity === 'critical') openCritical++;
      else openWarn++;
    }
    return { openCritical, openWarn, acked, resolved };
  }, [items]);

  const selected: IncidentRecord | null = useMemo(() => {
    if (!items.length) return null;
    if (selectedId) {
      const hit = items.find((i) => i.id === selectedId);
      if (hit) return hit;
    }
    return items[0];
  }, [items, selectedId]);

  const ackMut = useMutation({
    mutationFn: (id: string) => ackIncident(id),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['incidents'] }),
  });

  const resolveMut = useMutation({
    mutationFn: (id: string) => resolveIncident(id),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['incidents'] }),
  });

  return (
    <div className="p-6 space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Incidents &amp; Root-Cause Timeline</h1>
          <p className="text-xs text-muted-foreground mt-0.5">
            Correlated fleet anomalies, node drops, provider quota storms, and causal evidence chains.
          </p>
        </div>
        <Button variant="outline" size="sm" onClick={() => refetch()} disabled={isFetching}>
          {isFetching ? 'Refreshing…' : 'Refresh'}
        </Button>
      </div>

      {/* KPI cards */}
      <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
        <div className="rounded-lg border border-border bg-card p-4">
          <div className="text-[11px] uppercase tracking-wider text-muted-foreground">Open Critical</div>
          <div className="text-2xl font-semibold mt-1 text-red-400">{counts.openCritical}</div>
        </div>
        <div className="rounded-lg border border-border bg-card p-4">
          <div className="text-[11px] uppercase tracking-wider text-muted-foreground">Open Warnings</div>
          <div className="text-2xl font-semibold mt-1 text-amber-400">{counts.openWarn}</div>
        </div>
        <div className="rounded-lg border border-border bg-card p-4">
          <div className="text-[11px] uppercase tracking-wider text-muted-foreground">Acknowledged</div>
          <div className="text-2xl font-semibold mt-1">{counts.acked}</div>
        </div>
        <div className="rounded-lg border border-border bg-card p-4">
          <div className="text-[11px] uppercase tracking-wider text-muted-foreground">Resolved</div>
          <div className="text-2xl font-semibold mt-1 text-emerald-400">{counts.resolved}</div>
        </div>
      </div>

      {/* Filters */}
      <div className="flex flex-wrap items-center gap-2 text-xs">
        {(['', 'open', 'acked', 'resolved'] as const).map((st) => (
          <button
            key={st || 'all'}
            type="button"
            onClick={() => setStatusFilter(st)}
            className={`px-3 py-1.5 rounded-md border transition-colors ${
              statusFilter === st
                ? 'bg-primary text-primary-foreground border-primary'
                : 'border-border bg-card hover:bg-muted'
            }`}
          >
            {st ? st.toUpperCase() : 'ALL STATUS'}
          </button>
        ))}
        <select
          aria-label="Filter by root cause layer"
          value={layerFilter}
          onChange={(e) => setLayerFilter(e.target.value)}
          className="ml-auto rounded-md border border-border bg-card px-2.5 py-1.5 text-xs"
        >
          <option value="">All Root-Cause Layers</option>
          <option value="infra">INFRA</option>
          <option value="provider">PROVIDER</option>
          <option value="policy">POLICY</option>
          <option value="code">CODE</option>
          <option value="unknown">UNKNOWN</option>
        </select>
      </div>

      {error ? (
        <div className="rounded-lg border border-destructive/50 bg-destructive/10 p-4 text-sm text-destructive">
          Failed to load incidents: {error instanceof Error ? error.message : String(error)}
        </div>
      ) : null}

      <div className="grid grid-cols-1 lg:grid-cols-12 gap-4">
        {/* Incident list */}
        <div className="lg:col-span-7 rounded-lg border border-border bg-card overflow-hidden">
          {isLoading ? (
            <div className="p-6 text-sm text-muted-foreground">Loading incidents…</div>
          ) : items.length === 0 ? (
            <div className="p-8 text-center text-sm text-muted-foreground">
              No incidents match the current filter. Fleet is healthy.
            </div>
          ) : (
            <ul className="divide-y divide-border">
              {items.map((inc) => {
                const isSel = selected?.id === inc.id;
                return (
                  <li
                    key={inc.id}
                    onClick={() => setSelectedId(inc.id)}
                    className={`p-3.5 cursor-pointer transition-colors ${
                      isSel ? 'bg-muted/60' : 'hover:bg-muted/30'
                    }`}
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="space-y-1 min-w-0">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span
                            className={`text-[10px] font-semibold uppercase px-1.5 py-0.5 rounded border ${
                              inc.severity === 'critical'
                                ? 'bg-red-500/20 text-red-300 border-red-500/50'
                                : 'bg-amber-500/20 text-amber-300 border-amber-500/50'
                            }`}
                          >
                            {inc.severity}
                          </span>
                          <span
                            className={`text-[10px] font-semibold uppercase px-1.5 py-0.5 rounded border ${
                              LAYER_STYLES[inc.root_cause_layer] ?? LAYER_STYLES.unknown
                            }`}
                          >
                            {inc.root_cause_layer}
                          </span>
                          <span className="text-[10px] uppercase px-1.5 py-0.5 rounded bg-muted text-muted-foreground">
                            {inc.status}
                          </span>
                        </div>
                        <div className="text-sm font-medium truncate">{inc.title}</div>
                        <div className="text-xs text-muted-foreground line-clamp-2">
                          {inc.root_cause_summary}
                        </div>
                      </div>
                      <div className="text-right shrink-0 text-[11px] text-muted-foreground">
                        <div>×{inc.occurrence_count}</div>
                        <div>{fmtTime(inc.last_seen_at)}</div>
                      </div>
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </div>

        {/* Causal Timeline Inspector */}
        <div className="lg:col-span-5 rounded-lg border border-border bg-card p-4 space-y-4">
          {!selected ? (
            <div className="text-sm text-muted-foreground py-8 text-center">
              Select an incident to inspect its root-cause evidence chain.
            </div>
          ) : (
            <>
              <div className="flex items-start justify-between gap-2">
                <div>
                  <h2 className="text-base font-semibold">{selected.title}</h2>
                  <div className="text-xs text-muted-foreground mt-0.5">
                    ID: <code>{selected.id}</code> · Confidence: {Math.round(selected.confidence * 100)}%
                  </div>
                </div>
                <div className="flex gap-1.5 shrink-0">
                  {selected.status === 'open' ? (
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => ackMut.mutate(selected.id)}
                      disabled={ackMut.isPending}
                    >
                      Ack
                    </Button>
                  ) : null}
                  {selected.status !== 'resolved' ? (
                    <Button
                      size="sm"
                      onClick={() => resolveMut.mutate(selected.id)}
                      disabled={resolveMut.isPending}
                    >
                      Resolve
                    </Button>
                  ) : null}
                </div>
              </div>

              <div className="rounded-md bg-muted/40 border border-border p-3 text-xs space-y-1.5">
                <div>
                  <span className="font-semibold">Root Cause: </span>
                  {selected.root_cause_summary}
                </div>
                {selected.suggested_action ? (
                  <div>
                    <span className="font-semibold">Suggested Action: </span>
                    {selected.suggested_action}
                  </div>
                ) : null}
                <div className="flex flex-wrap gap-3 pt-1 text-muted-foreground">
                  {selected.node_id ? (
                    <Link to="/admin/nodes" className="underline hover:text-foreground">
                      Node: {selected.node_id}
                    </Link>
                  ) : null}
                  {selected.run_id ? (
                    <Link
                      to={`/admin/runs/${encodeURIComponent(selected.run_id)}`}
                      className="underline hover:text-foreground"
                    >
                      Run: {selected.run_id}
                    </Link>
                  ) : null}
                </div>
              </div>

              <div>
                <h3 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground mb-2">
                  Causal Evidence Timeline ({selected.evidence?.length ?? 0})
                </h3>
                <ol className="space-y-2 border-l border-border pl-3 ml-1">
                  {(selected.evidence ?? []).map((ev, idx) => (
                    <li key={idx} className="text-xs space-y-0.5">
                      <div className="flex items-center gap-2 text-[11px] text-muted-foreground">
                        <span>{fmtTime(ev.timestamp)}</span>
                        <span className="font-mono px-1 rounded bg-muted">{ev.source}</span>
                      </div>
                      <div>{ev.summary}</div>
                    </li>
                  ))}
                </ol>
              </div>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
