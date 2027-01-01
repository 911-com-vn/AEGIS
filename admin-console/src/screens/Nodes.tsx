import { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { listNodes, markNodeOffline, setNodeActive } from '~/api/nodes';
import { bumpNodeFence } from '~/api/ops_extras';
import { getNodeMetrics, type NodeMetricRecord } from '~/api/system';
import { isNoNode, selectActiveNode } from '~/api/node-selection';
import { useLocale } from '~/hooks/useLocale';
import { t } from '~/i18n/messages';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { EmptyState } from '~/components/EmptyState';
import { PaginationBar } from '~/components/PaginationBar';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { HostRuntimeBadge } from '~/components/HostRuntimeBadge';
import { CopyActionButton } from '~/components/CopyActionButton';
import { Sparkline } from '~/components/Sparkline';
import { RailPage } from '~/components/RailPage';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { NodeCertRevocationsPanel } from '~/components/NodeCertRevocationsPanel';
import { NodeProbesPanel } from '~/components/NodeProbesPanel';
import { BurstStatusCard } from '~/components/BurstStatusCard';
import { emitToast } from '~/components/ToastHost';
import type { NodeInfo, NodeStatus } from '~/api/types';

function NodeStatusBadge({ status }: { status: NodeStatus }) {
  if (status === 'active') return <Badge variant="success" className="whitespace-nowrap">{status}</Badge>;
  if (status === 'standby') return <Badge variant="warning" className="whitespace-nowrap">{status}</Badge>;
  return <Badge variant="destructive" className="whitespace-nowrap">{status}</Badge>;
}

function ageOf(iso: string): string {
  const ms = Date.now() - new Date(iso).getTime();
  if (Number.isNaN(ms) || ms < 0) return '—';
  const s = Math.floor(ms / 1000);
  if (s < 60) return `${s}s ago`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ago`;
  return `${Math.floor(h / 24)}d ago`;
}

function formatBytes(bytes?: number): string {
  if (typeof bytes !== 'number' || bytes < 0) return '—';
  if (bytes >= 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024 * 1024)).toFixed(1)} GB`;
  if (bytes >= 1024 * 1024) return `${Math.round(bytes / (1024 * 1024))} MB`;
  return `${Math.round(bytes / 1024)} KB`;
}

export default function Nodes() {
  const locale = useLocale();
  const qc = useQueryClient();
  const { data, isLoading, isFetching, error, dataUpdatedAt, refetch } = useQuery({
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

  const [search, setSearch] = useState('');
  const [statusFilter, setStatusFilter] = useState<'all' | NodeStatus>('all');
  const [runtimeFilter, setRuntimeFilter] = useState<'all' | 'docker' | 'host'>('all');
  const [engineFilter, setEngineFilter] = useState('all');
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [offlineTarget, setOfflineTarget] = useState<NodeInfo | null>(null);
  const [revokePrefillNode, setRevokePrefillNode] = useState<string | undefined>(undefined);

  const toggleActiveMut = useMutation({
    mutationFn: ({ id, active }: { id: string; active: boolean }) => setNodeActive(id, active),
    onSuccess: (updated) => {
      void qc.invalidateQueries({ queryKey: ['nodes'] });
      emitToast(`${updated.id} → ${updated.status}`, 'success');
    },
    onError: (e: unknown) => {
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    },
  });

  const offlineMut = useMutation({
    mutationFn: (id: string) => markNodeOffline(id),
    onSuccess: (updated) => {
      setOfflineTarget(null);
      setSelectedId(null);
      void qc.invalidateQueries({ queryKey: ['nodes'] });
      emitToast(`${updated.id} → offline`, 'success');
    },
    onError: (e: unknown) => {
      setOfflineTarget(null);
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    },
  });

  const fenceMut = useMutation({
    mutationFn: (id: string) => bumpNodeFence(id),
    onSuccess: (res) => {
      emitToast(`${res.node_id} fence token → #${res.fence_token}`, 'success');
    },
    onError: (e: unknown) => {
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    },
  });

  const items = data?.items ?? [];

  const metricsByNode = useMemo(() => {
    const map = new Map<string, NodeMetricRecord[]>();
    for (const m of metricsQuery.data?.items ?? []) {
      const list = map.get(m.node_id) ?? [];
      list.push(m);
      map.set(m.node_id, list);
    }
    return map;
  }, [metricsQuery.data]);

  const engines = useMemo(() => {
    const set = new Set<string>();
    for (const n of items) {
      for (const lbl of n.labels ?? []) {
        if (lbl.startsWith('engine:')) set.add(lbl.slice('engine:'.length));
      }
    }
    return Array.from(set).sort();
  }, [items]);

  const counts = useMemo(() => {
    let activeCount = 0;
    let standbyCount = 0;
    let offlineCount = 0;
    for (const n of items) {
      if (n.status === 'active') activeCount += 1;
      else if (n.status === 'standby') standbyCount += 1;
      else offlineCount += 1;
    }
    return { activeCount, standbyCount, offlineCount };
  }, [items]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return items.filter((n) => {
      if (statusFilter !== 'all' && n.status !== statusFilter) return false;
      const labels = (n.labels ?? []).map((l) => l.toLowerCase());
      const isDocker = labels.includes('docker');
      if (runtimeFilter === 'docker' && !isDocker) return false;
      if (runtimeFilter === 'host' && isDocker) return false;
      if (engineFilter !== 'all' && !labels.includes(`engine:${engineFilter.toLowerCase()}`)) return false;
      if (!q) return true;
      const hay = [
        n.id,
        n.region,
        n.default_model ?? '',
        ...(n.labels ?? []),
        ...(n.models ?? []).map((m) => `${m.id} ${m.name}`),
      ]
        .join(' ')
        .toLowerCase();
      return hay.includes(q);
    });
  }, [items, search, statusFilter, runtimeFilter, engineFilter]);

  useEffect(() => {
    setPage(1);
  }, [search, statusFilter, runtimeFilter, engineFilter, pageSize]);

  const totalPages = Math.max(1, Math.ceil(filtered.length / pageSize));
  const safePage = Math.min(page, totalPages);
  const pageStart = (safePage - 1) * pageSize;
  const pagedNodes = filtered.slice(pageStart, pageStart + pageSize);

  const selected = selectedId ? items.find((n) => n.id === selectedId) ?? null : null;

  if (isLoading) return <p className="text-muted-foreground">{t(locale, 'nodes.loading')}</p>;
  if (error) return <QueryErrorBanner resource="nodes" error={error} />;

  const active = selectActiveNode(items, { now: new Date(), freshnessMs: 45_000 });
  const lastUpdated = dataUpdatedAt ? new Date(dataUpdatedAt).toLocaleTimeString() : '—';

  return (
    <RailPage title={t(locale, 'nodes.title')}>
      <div className="mb-3 flex items-center justify-between gap-2 flex-wrap">
        <div className="flex items-center gap-2 flex-wrap text-xs">
          <Badge variant="success" className="whitespace-nowrap tabular-nums">active: {counts.activeCount}</Badge>
          <Badge variant="warning" className="whitespace-nowrap tabular-nums">standby: {counts.standbyCount}</Badge>
          <Badge variant="destructive" className="whitespace-nowrap tabular-nums">offline: {counts.offlineCount}</Badge>
          <span className="text-muted-foreground tabular-nums">Updated {lastUpdated}</span>
        </div>
        <Button size="sm" variant="outline" disabled={isFetching} onClick={() => void refetch()}>
          {t(locale, 'nodes.refresh')}
        </Button>
      </div>

      {isNoNode(active) ? (
        <p className="mb-3 rounded-md border border-destructive/40 bg-destructive/10 p-2 text-sm text-destructive">
          {t(locale, 'nodes.no_healthy')}
        </p>
      ) : (
        <p className="mb-3 text-sm text-muted-foreground">
          {t(locale, 'nodes.active_node')}:{' '}
          <code className="text-foreground">{(active as NodeInfo).id}</code>
        </p>
      )}

      <div className="mb-4 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-card p-3">
        <div className="flex flex-wrap items-center gap-2">
          <Input
            aria-label={t(locale, 'nodes.search')}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t(locale, 'nodes.search')}
            className="h-8 w-56 text-xs"
          />
          <select
            aria-label="Filter node status"
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value as 'all' | NodeStatus)}
          >
            <option value="all">{t(locale, 'nodes.filter.all_status')}</option>
            <option value="active">active</option>
            <option value="standby">standby</option>
            <option value="offline">offline</option>
          </select>
          <select
            aria-label="Filter node runtime"
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            value={runtimeFilter}
            onChange={(e) => setRuntimeFilter(e.target.value as 'all' | 'docker' | 'host')}
          >
            <option value="all">{t(locale, 'nodes.filter.all_runtime')}</option>
            <option value="docker">docker</option>
            <option value="host">host</option>
          </select>
          {engines.length > 0 ? (
            <select
              aria-label="Filter node engine"
              className="h-8 rounded-md border border-border bg-background px-2 text-xs"
              value={engineFilter}
              onChange={(e) => setEngineFilter(e.target.value)}
            >
              <option value="all">{t(locale, 'nodes.filter.all_engine')}</option>
              {engines.map((eng) => (
                <option key={eng} value={eng}>
                  engine:{eng}
                </option>
              ))}
            </select>
          ) : null}
        </div>
        <span className="text-xs text-muted-foreground tabular-nums">
          {filtered.length} / {items.length}
        </span>
      </div>

      {items.length === 0 ? (
        <EmptyState message={t(locale, 'nodes.empty')} hint={t(locale, 'nodes.empty_hint')} />
      ) : filtered.length === 0 ? (
        <EmptyState message={t(locale, 'nodes.empty')} />
      ) : (
        <div className="rounded-lg border border-border bg-card overflow-x-auto">
          <table className="w-full text-sm border-collapse">
            <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
              <tr>
                <th scope="col" className="px-3 py-2.5 font-medium">ID</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Status</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Runtime</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Models</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Region</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Active runs</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Load</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Last heartbeat</th>
                <th scope="col" className="px-3 py-2.5 font-medium text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {pagedNodes.map((n) => {
                const labels = n.labels ?? [];
                const isLocalOnly = !labels.some(
                  (l) => l.toLowerCase() === 'docker' || l.toLowerCase() === 'remote',
                );
                const metricSeries = (metricsByNode.get(n.id) ?? []).map((m) =>
                  typeof m.cpu_pct === 'number' ? m.cpu_pct : (m.ram_used_pct ?? 0),
                );
                const hasRealSeries = metricSeries.length >= 2;
                const sparkValues = hasRealSeries ? [...metricSeries].reverse().slice(-12) : [];
                const isSelectedActive = !isNoNode(active) && n.id === (active as NodeInfo).id;
                return (
                  <tr
                    key={n.id}
                    className={'border-t border-border/45 transition-colors duration-150 hover:bg-accent/50' + (isSelectedActive ? ' bg-muted/40' : '')}
                  >
                    <td className="px-3 py-2">
                      <span className="inline-flex items-center gap-1.5">
                        <code>{n.id}</code>
                        <CopyActionButton value={n.id} />
                      </span>
                    </td>
                    <td className="px-3 py-2">
                      <NodeStatusBadge status={n.status} />
                    </td>
                    <td className="px-3 py-2">
                      <span className="inline-flex items-center gap-1">
                        <HostRuntimeBadge labels={labels} />
                        {isLocalOnly ? (
                          <span className="text-xs text-muted-foreground whitespace-nowrap" title="Runs directly on local host">
                            local-only
                          </span>
                        ) : null}
                      </span>
                    </td>
                    <td
                      className="px-3 py-2 text-xs tabular-nums"
                      title={n.default_model ? `Default: ${n.default_model}` : undefined}
                    >
                      {n.models?.length ?? 0}
                    </td>
                    <td className="px-3 py-2">{n.region}</td>
                    <td className="px-3 py-2 font-mono text-xs tabular-nums">{n.active_runs}</td>
                    <td className="px-3 py-2">
                      {hasRealSeries ? (
                        <Sparkline values={sparkValues} label={`${n.id} load`} />
                      ) : (
                        <span className="text-xs text-muted-foreground">—</span>
                      )}
                    </td>
                    <td className="px-3 py-2 text-muted-foreground text-xs tabular-nums">
                      {ageOf(n.last_heartbeat_at)}
                    </td>
                    <td className="px-3 py-2 text-right">
                      <div className="inline-flex items-center gap-1">
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={() => setSelectedId(n.id)}
                        >
                          {t(locale, 'nodes.action.details')}
                        </Button>
                        {n.status === 'active' ? (
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            disabled={toggleActiveMut.isPending}
                            onClick={() => toggleActiveMut.mutate({ id: n.id, active: false })}
                          >
                            {t(locale, 'nodes.action.standby')}
                          </Button>
                        ) : n.status === 'standby' ? (
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            disabled={toggleActiveMut.isPending}
                            onClick={() => toggleActiveMut.mutate({ id: n.id, active: true })}
                          >
                            {t(locale, 'nodes.action.activate')}
                          </Button>
                        ) : null}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {filtered.length > 0 ? (
        <div className="mt-3">
          <PaginationBar
            total={filtered.length}
            page={safePage}
            pageSize={pageSize}
            onPageChange={setPage}
            onPageSizeChange={(nextSize) => {
              setPageSize(nextSize);
              setPage(1);
            }}
            locale={locale}
          />
        </div>
      ) : null}

      {selected ? (
        <aside
          aria-label={`Node details for ${selected.id}`}
          className="fixed inset-y-0 right-0 z-40 w-full max-w-md border-l border-border bg-background p-5 shadow-xl overflow-y-auto space-y-4"
        >
          <div className="flex items-start justify-between gap-2">
            <div>
              <h2 className="text-lg font-semibold font-mono">{selected.id}</h2>
              <div className="mt-1 flex items-center gap-2">
                <NodeStatusBadge status={selected.status} />
                <span className="text-xs text-muted-foreground tabular-nums">
                  {ageOf(selected.last_heartbeat_at)}
                </span>
              </div>
            </div>
            <Button size="sm" variant="ghost" onClick={() => setSelectedId(null)}>
              {t(locale, 'nodes.action.close')}
            </Button>
          </div>

          <div className="flex flex-wrap gap-2">
            {selected.status === 'active' ? (
              <Button
                size="sm"
                variant="outline"
                disabled={toggleActiveMut.isPending}
                onClick={() => toggleActiveMut.mutate({ id: selected.id, active: false })}
              >
                {t(locale, 'nodes.action.standby')}
              </Button>
            ) : (
              <Button
                size="sm"
                variant="outline"
                disabled={toggleActiveMut.isPending}
                onClick={() => toggleActiveMut.mutate({ id: selected.id, active: true })}
              >
                {t(locale, 'nodes.action.activate')}
              </Button>
            )}
            <Button
              size="sm"
              variant="outline"
              disabled={fenceMut.isPending}
              onClick={() => fenceMut.mutate(selected.id)}
            >
              {t(locale, 'nodes.action.bump_fence')}
            </Button>
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                setRevokePrefillNode(selected.id);
                setSelectedId(null);
                document.getElementById('node-cert-revocations')?.scrollIntoView({ behavior: 'smooth' });
              }}
            >
              Revoke cert…
            </Button>
            <Button
              size="sm"
              variant="destructive"
              disabled={offlineMut.isPending}
              onClick={() => setOfflineTarget(selected)}
            >
              {t(locale, 'nodes.action.offline')}
            </Button>
            <Link
              to={`/admin/runs?node=${encodeURIComponent(selected.id)}`}
              className="inline-flex h-8 items-center rounded-md border border-border px-3 text-xs hover:bg-muted"
            >
              {t(locale, 'nodes.action.view_runs')}
            </Link>
          </div>

          <section className="space-y-1.5 text-xs">
            <h3 className="font-semibold text-sm">Labels</h3>
            <div className="flex flex-wrap gap-1">
              {(selected.labels ?? []).length > 0 ? (
                (selected.labels ?? []).map((lbl) => (
                  <Badge key={lbl} variant="outline" className="font-mono text-xs whitespace-nowrap">
                    {lbl}
                  </Badge>
                ))
              ) : (
                <span className="text-muted-foreground">—</span>
              )}
            </div>
          </section>

          <section className="space-y-1.5 text-xs">
            <h3 className="font-semibold text-sm tabular-nums">
              Models ({selected.models?.length ?? 0})
            </h3>
            {selected.default_model ? (
              <p className="text-muted-foreground">
                Default: <code className="text-foreground">{selected.default_model}</code>
              </p>
            ) : null}
            {(selected.models ?? []).length > 0 ? (
              <ul className="space-y-1 rounded-md border border-border p-2 max-h-48 overflow-y-auto">
                {(selected.models ?? []).map((m) => (
                  <li key={m.id} className="flex justify-between gap-2 font-mono">
                    <span className="truncate">{m.id}</span>
                    <span className="text-muted-foreground truncate">{m.name}</span>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="text-muted-foreground">—</p>
            )}
          </section>

          <section className="space-y-1.5 text-xs">
            <h3 className="font-semibold text-sm">Workspaces</h3>
            <div className="flex flex-wrap gap-1">
              {(selected.workspaces ?? []).length > 0 ? (
                (selected.workspaces ?? []).map((ws) => (
                  <Badge key={ws} variant="secondary" className="font-mono text-xs whitespace-nowrap">
                    {ws}
                  </Badge>
                ))
              ) : (
                <span className="text-muted-foreground">all / unspecified</span>
              )}
            </div>
          </section>

          <section className="space-y-1.5 text-xs">
            <h3 className="font-semibold text-sm">Host metrics (latest)</h3>
            {(() => {
              const latest = (metricsByNode.get(selected.id) ?? [])[0];
              if (!latest) return <p className="text-muted-foreground">—</p>;
              return (
                <dl className="grid grid-cols-2 gap-2 rounded-md border border-border p-3">
                  <div>
                    <dt className="text-muted-foreground">CPU</dt>
                    <dd className="font-mono tabular-nums">
                      {typeof latest.cpu_pct === 'number' ? `${latest.cpu_pct.toFixed(1)}%` : '—'}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-muted-foreground">RAM</dt>
                    <dd className="font-mono tabular-nums">
                      {typeof latest.ram_used_pct === 'number'
                        ? `${latest.ram_used_pct.toFixed(1)}%`
                        : '—'}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-muted-foreground">Disk free</dt>
                    <dd className="font-mono tabular-nums">{formatBytes(latest.disk_free_bytes)}</dd>
                  </div>
                  <div>
                    <dt className="text-muted-foreground">Recorded</dt>
                    <dd className="font-mono tabular-nums">
                      {latest.recorded_at ? ageOf(latest.recorded_at) : '—'}
                    </dd>
                  </div>
                </dl>
              );
            })()}
          </section>
        </aside>
      ) : null}

      <BurstStatusCard />

      <NodeProbesPanel />

      <NodeCertRevocationsPanel prefillNodeId={revokePrefillNode} />

      <ConfirmDialog
        open={offlineTarget !== null}
        title={t(locale, 'nodes.dialog.offline.title')}
        description={
          offlineTarget
            ? `${offlineTarget.id}: ${t(locale, 'nodes.dialog.offline.desc')}`
            : ''
        }
        confirmLabel={t(locale, 'nodes.action.offline')}
        cancelLabel={t(locale, 'nodes.action.close')}
        destructive
        onConfirm={() => {
          if (offlineTarget) offlineMut.mutate(offlineTarget.id);
        }}
        onCancel={() => setOfflineTarget(null)}
      />
    </RailPage>
  );
}
