import { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { listWorkspaces, registerWorkspace } from '~/api/workspaces';
import { listOrgConnections } from '~/api/workspace';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { EmptyState } from '~/components/EmptyState';
import { PaginationBar } from '~/components/PaginationBar';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { WorkspaceDetailDrawer } from '~/components/WorkspaceDetailDrawer';
import { emitToast } from '~/components/ToastHost';
import { slugifyWorkspaceId } from '~/lib/wave_p_ui';
import { useLocale } from '~/hooks/useLocale';
import { t } from '~/i18n/messages';
import type { LLMMode } from '~/api/types';

const RE_WS = /^ws_[a-z0-9_]+$/;
const FALLBACK_DATASOURCES = ['pg-main'];

type ArchiveFilter = 'active' | 'archived' | 'all';

function LLMModeBadge({ mode }: { mode?: LLMMode }) {
  const m = mode ?? 'hybrid';
  if (m === 'sovereign') return <Badge variant="success">{m}</Badge>;
  if (m === 'hybrid') return <Badge variant="warning">{m}</Badge>;
  return <Badge variant="secondary">{m}</Badge>;
}

export default function Workspaces() {
  const locale = useLocale();
  const qc = useQueryClient();
  const { data, isLoading, isFetching, error: loadError, refetch } = useQuery({
    queryKey: ['workspaces'],
    queryFn: listWorkspaces,
  });

  const orgConnsQuery = useQuery({
    queryKey: ['org-connections'],
    queryFn: listOrgConnections,
    staleTime: 60_000,
    retry: false,
  });

  const [archiveFilter, setArchiveFilter] = useState<ArchiveFilter>('active');
  const [modeFilter, setModeFilter] = useState<LLMMode | 'all'>('all');
  const [dsFilter, setDsFilter] = useState('');
  const [searchText, setSearchText] = useState('');
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [detailId, setDetailId] = useState<string | null>(null);

  const [form, setForm] = useState<{
    id: string;
    display_name: string;
    datasource_id: string;
    llm_mode: LLMMode;
    description: string;
  }>({
    id: '',
    display_name: '',
    datasource_id: 'pg-main',
    llm_mode: 'hybrid',
    description: '',
  });
  const [idEdited, setIdEdited] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const register = useMutation({
    mutationFn: (input: Parameters<typeof registerWorkspace>[0]) => registerWorkspace(input),
    onSuccess: (res) => {
      emitToast(`Registered workspace ${res.id}`, 'success');
      void qc.invalidateQueries({ queryKey: ['workspaces'] });
      setForm({ id: '', display_name: '', datasource_id: 'pg-main', llm_mode: 'hybrid', description: '' });
      setIdEdited(false);
      setError(null);
    },
    onError: (e: unknown) => {
      const msg = e instanceof Error ? e.message : String(e);
      setError(msg);
      emitToast(msg, 'error');
    },
  });

  const allItems = data?.items ?? [];

  const datasources = useMemo(() => {
    const s = new Set<string>(FALLBACK_DATASOURCES);
    for (const c of orgConnsQuery.data?.items ?? []) {
      if (c.display_name) s.add(c.id);
    }
    for (const w of allItems) {
      if (w.datasource_id) s.add(w.datasource_id);
    }
    return Array.from(s).sort();
  }, [orgConnsQuery.data, allItems]);

  const counts = useMemo(() => ({
    active: allItems.filter((w) => !w.archived).length,
    archived: allItems.filter((w) => Boolean(w.archived)).length,
    all: allItems.length,
  }), [allItems]);

  const items = useMemo(() => {
    const needle = searchText.trim().toLowerCase();
    return allItems.filter((w) => {
      if (archiveFilter === 'active' && w.archived) return false;
      if (archiveFilter === 'archived' && !w.archived) return false;
      const mode = w.llm_mode ?? 'hybrid';
      if (modeFilter !== 'all' && mode !== modeFilter) return false;
      if (dsFilter && w.datasource_id !== dsFilter) return false;
      if (!needle) return true;
      return [w.id, w.display_name, w.datasource_id, w.description ?? '']
        .join(' ')
        .toLowerCase()
        .includes(needle);
    });
  }, [allItems, archiveFilter, modeFilter, dsFilter, searchText]);

  useEffect(() => {
    setPage(1);
  }, [archiveFilter, modeFilter, dsFilter, searchText, pageSize]);

  const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
  const safePage = Math.min(page, totalPages);
  const pageStart = (safePage - 1) * pageSize;
  const pagedItems = items.slice(pageStart, pageStart + pageSize);

  function submit() {
    const id = form.id.trim();
    const display_name = form.display_name.trim();
    if (!id || !display_name) {
      setError('id and display_name are required');
      return;
    }
    if (!RE_WS.test(id)) {
      setError('Workspace ID must match ^ws_[a-z0-9_]+$ (use underscores, not hyphens)');
      return;
    }
    register.mutate({
      id,
      display_name,
      datasource_id: form.datasource_id.trim() || 'pg-main',
      llm_mode: form.llm_mode,
      description: form.description.trim(),
    });
  }

  if (isLoading) return <p className="text-muted-foreground">{t(locale, 'workspaces.loading')}</p>;
  if (loadError) return <QueryErrorBanner resource="workspaces" error={loadError} />;

  const detailWorkspace = detailId ? allItems.find((w) => w.id === detailId) ?? null : null;

  return (
    <div className="w-full space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2.5 flex-wrap">
          <h1 className="font-mono text-2xl font-semibold tracking-tight">{t(locale, 'workspaces.title')}</h1>
          <Badge variant="outline" className="tabular-nums whitespace-nowrap">{counts.all}</Badge>
          {data?.storage ? <Badge variant="outline" className="whitespace-nowrap">{data.storage}</Badge> : null}
        </div>
        <Button size="sm" variant="outline" disabled={isFetching} onClick={() => void refetch()}>
          {t(locale, 'workspaces.action.refresh')}
        </Button>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-card p-3">
        <div className="flex flex-wrap items-center gap-1 rounded-lg border border-border bg-muted/60 p-1" role="tablist" aria-label="Workspace archive filter">
          {([
            ['active', t(locale, 'workspaces.filter.active'), counts.active],
            ['archived', t(locale, 'workspaces.filter.archived'), counts.archived],
            ['all', t(locale, 'workspaces.filter.all'), counts.all],
          ] as const).map(([val, label, cnt]) => (
            <button
              key={val}
              type="button"
              role="tab"
              aria-selected={archiveFilter === val}
              onClick={() => setArchiveFilter(val)}
              className={`rounded-md px-2.5 py-1 text-xs transition-colors whitespace-nowrap tabular-nums ${
                archiveFilter === val
                  ? 'bg-background font-medium text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              {label} ({cnt})
            </button>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <select
            aria-label="Filter by LLM mode"
            value={modeFilter}
            onChange={(e) => setModeFilter(e.target.value as LLMMode | 'all')}
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
          >
            <option value="all">{t(locale, 'workspaces.filter.mode_all')}</option>
            <option value="sovereign">sovereign</option>
            <option value="hybrid">hybrid</option>
            <option value="cloud">cloud</option>
          </select>
          <select
            aria-label="Filter by DataSource"
            value={dsFilter}
            onChange={(e) => setDsFilter(e.target.value)}
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
          >
            <option value="">{t(locale, 'workspaces.filter.ds_all')}</option>
            {datasources.map((d) => (
              <option key={d} value={d}>
                {d}
              </option>
            ))}
          </select>
          <Input
            aria-label="Search workspaces"
            value={searchText}
            onChange={(e) => setSearchText(e.target.value)}
            placeholder={t(locale, 'workspaces.filter.search')}
            className="h-8 w-52 text-xs"
          />
        </div>
      </div>

      {items.length === 0 ? (
        <EmptyState
          message={
            allItems.length === 0
              ? t(locale, 'workspaces.empty')
              : t(locale, 'workspaces.empty_filtered')
          }
          hint={t(locale, 'workspaces.empty_hint')}
        />
      ) : (
        <div className="rounded-lg border border-border overflow-x-auto bg-card">
          <table className="w-full text-sm border-collapse">
            <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
              <tr>
                <th scope="col" className="px-3 py-2.5 font-medium">ID</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Display name</th>
                <th scope="col" className="px-3 py-2.5 font-medium">LLM mode</th>
                <th scope="col" className="px-3 py-2.5 font-medium">DataSource</th>
                <th scope="col" className="px-3 py-2.5 font-medium text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {pagedItems.map((w) => (
                <tr key={w.id} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
                  <td className="px-3 py-2 space-x-1.5">
                    <button
                      type="button"
                      className="font-mono text-xs underline hover:text-primary"
                      onClick={() => setDetailId(w.id)}
                    >
                      {w.id}
                    </button>
                    {w.archived ? <Badge variant="destructive">archived</Badge> : null}
                  </td>
                  <td className="px-3 py-2 text-xs">
                    <div className="font-medium">{w.display_name}</div>
                    {w.description ? <div className="text-muted-foreground">{w.description}</div> : null}
                  </td>
                  <td className="px-3 py-2">
                    <LLMModeBadge mode={w.llm_mode} />
                  </td>
                  <td className="px-3 py-2">
                    <Badge variant="outline" className="font-mono text-xs">
                      {w.datasource_id}
                    </Badge>
                  </td>
                  <td className="px-3 py-2 text-right space-x-2 whitespace-nowrap">
                    <Button size="sm" variant="ghost" onClick={() => setDetailId(w.id)}>
                      {t(locale, 'workspaces.action.details')}
                    </Button>
                    <Link
                      className="text-xs text-primary underline"
                      to={`/admin/workspaces/${encodeURIComponent(w.id)}/apps`}
                    >
                      {t(locale, 'workspaces.action.apps')}
                    </Link>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {items.length > 0 ? (
        <PaginationBar
          total={items.length}
          page={safePage}
          pageSize={pageSize}
          onPageChange={setPage}
          onPageSizeChange={(nextSize) => {
            setPageSize(nextSize);
            setPage(1);
          }}
          locale={locale}
        />
      ) : null}

      <div className="rounded-lg border border-border p-4 space-y-3 max-w-lg bg-card">
        <h2 className="text-sm font-semibold">{t(locale, 'workspaces.action.register')}</h2>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div className="space-y-1">
            <Label htmlFor="ws-name">Display name</Label>
            <Input
              id="ws-name"
              value={form.display_name}
              onChange={(e) => {
                const display_name = e.target.value;
                setForm((f) => ({
                  ...f,
                  display_name,
                  ...(idEdited ? {} : { id: slugifyWorkspaceId(display_name) }),
                }));
              }}
              placeholder="Super App"
            />
          </div>
          <div className="space-y-1">
            <Label htmlFor="ws-id">Workspace ID (ws_...)</Label>
            <Input
              id="ws-id"
              value={form.id}
              onChange={(e) => {
                setIdEdited(true);
                setForm((f) => ({ ...f, id: e.target.value }));
              }}
              placeholder="ws_super_app"
              className="font-mono text-xs"
            />
          </div>
          <div className="space-y-1">
            <Label htmlFor="ws-mode">LLM mode (§0.5)</Label>
            <select
              id="ws-mode"
              className="flex h-10 w-full rounded-md border border-border bg-background px-3 text-sm"
              value={form.llm_mode}
              onChange={(e) => setForm((f) => ({ ...f, llm_mode: e.target.value as LLMMode }))}
            >
              <option value="sovereign">sovereign (self-host VPC)</option>
              <option value="hybrid">hybrid (redacted cloud)</option>
              <option value="cloud">cloud (direct)</option>
            </select>
          </div>
          <div className="space-y-1">
            <Label htmlFor="ws-ds">DataSource</Label>
            <Input
              id="ws-ds"
              list="aegis-ws-ds-list"
              value={form.datasource_id}
              onChange={(e) => setForm((f) => ({ ...f, datasource_id: e.target.value }))}
              placeholder="pg-main"
              className="font-mono text-xs"
            />
            <datalist id="aegis-ws-ds-list">
              {datasources.map((d) => (
                <option key={d} value={d} />
              ))}
            </datalist>
          </div>
        </div>
        <div className="space-y-1">
          <Label htmlFor="ws-desc">Description (optional)</Label>
          <Input
            id="ws-desc"
            value={form.description}
            onChange={(e) => setForm((f) => ({ ...f, description: e.target.value }))}
            placeholder="Team workspace for..."
          />
        </div>
        {form.id && !RE_WS.test(form.id.trim()) ? (
          <p className="text-xs text-destructive">
            ID must match <code>^ws_[a-z0-9_]+$</code>
          </p>
        ) : null}
        {error ? <p className="text-sm text-destructive">{error}</p> : null}
        <Button disabled={register.isPending} onClick={submit}>
          {t(locale, 'workspaces.action.register')}
        </Button>
      </div>

      <WorkspaceDetailDrawer
        workspace={detailWorkspace}
        datasources={datasources}
        locale={locale}
        onClose={() => setDetailId(null)}
      />
    </div>
  );
}
