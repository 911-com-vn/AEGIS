import { useDeferredValue, useEffect, useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { listKnowledgeRecords, type KnowledgeRecordItem } from '~/api/knowledge';
import { listWorkspaces } from '~/api/workspaces';
import { MemoryReviewPanel } from '~/components/MemoryReviewPanel';
import { FactoryMemoryPanel } from '~/components/FactoryMemoryPanel';
import { PlaybooksPanel } from '~/components/PlaybooksPanel';
import { TaskSessionsPanel } from '~/components/TaskSessionsPanel';
import { EmptyState } from '~/components/EmptyState';
import { PaginationBar } from '~/components/PaginationBar';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';

const VAULTS = ['all', 'wiki', 'skill', 'chat', 'codegraph'] as const;

export default function Knowledge() {
  const [search, setSearch] = useState('');
  const deferredSearch = useDeferredValue(search);
  const [vault, setVault] = useState<string>('all');
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [selected, setSelected] = useState<KnowledgeRecordItem | null>(null);
  const [memoryWs, setMemoryWs] = useState('ws_default');

  const wsQuery = useQuery({
    queryKey: ['workspaces'],
    queryFn: listWorkspaces,
    staleTime: 60_000,
    retry: false,
  });
  const workspaces = wsQuery.data?.items ?? [];

  const query = useQuery({
    queryKey: ['knowledge-records', vault, deferredSearch],
    queryFn: () => listKnowledgeRecords({ vault, q: deferredSearch.trim() || undefined, limit: 100 }),
    staleTime: 15_000,
  });

  const items = query.data?.items ?? [];

  useEffect(() => {
    setPage(1);
  }, [vault, deferredSearch, pageSize]);

  const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
  const safePage = Math.min(Math.max(1, page), totalPages);
  const pagedItems = useMemo(() => {
    const start = (safePage - 1) * pageSize;
    return items.slice(start, start + pageSize);
  }, [items, safePage, pageSize]);

  return (
    <div className="w-full space-y-5">
      <div className="flex items-start justify-between gap-3 flex-wrap">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="font-mono text-2xl font-semibold tracking-tight">
              Knowledge Browser (F10)
            </h1>
            <Badge variant="outline" className="tabular-nums whitespace-nowrap">
              {items.length} records
            </Badge>
          </div>
          <p className="text-sm text-muted-foreground">
            Search workspace wiki, skills, chat memory, and codegraph grounding records.
          </p>
        </div>
        <Button size="sm" variant="outline" onClick={() => void query.refetch()}>
          Refresh
        </Button>
      </div>

      <div className="flex flex-wrap items-end gap-3 rounded-lg border border-border bg-card p-3">
        <div className="flex-1 min-w-[220px] space-y-1">
          <label htmlFor="knowledge-search" className="text-xs font-medium text-muted-foreground">
            Search
          </label>
          <Input
            id="knowledge-search"
            aria-label="Search knowledge records"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search body or source…"
            className="h-9 text-xs"
          />
        </div>
        <div className="space-y-1">
          <label htmlFor="knowledge-vault" className="text-xs font-medium text-muted-foreground">
            Vault
          </label>
          <select
            id="knowledge-vault"
            aria-label="Filter vault"
            value={vault}
            onChange={(e) => setVault(e.target.value)}
            className="block h-9 rounded-md border border-border bg-background px-2.5 text-xs text-foreground"
          >
            {VAULTS.map((v) => (
              <option key={v} value={v}>
                {v === 'all' ? 'All vaults' : v}
              </option>
            ))}
          </select>
        </div>
        {search || vault !== 'all' ? (
          <Button
            type="button"
            size="sm"
            variant="ghost"
            className="h-9 text-xs"
            onClick={() => {
              setSearch('');
              setVault('all');
            }}
          >
            Clear filters
          </Button>
        ) : null}
      </div>

      {query.error ? (
        <QueryErrorBanner resource="knowledge" error={query.error} />
      ) : query.isLoading ? (
        <p className="text-sm text-muted-foreground">Loading knowledge records…</p>
      ) : items.length === 0 ? (
        <EmptyState
          message="No knowledge records found."
          hint="Configure AEGIS_EMBED_URL / AEGIS_EMBED_MODEL to populate grounding records."
        />
      ) : (
        <div className="space-y-3">
          <div className="rounded-lg border border-border bg-card overflow-x-auto">
            <table className="w-full text-xs border-collapse">
              <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
                <tr>
                  <th scope="col" className="px-3 py-2.5 font-medium">ID</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Vault</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Workspace</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Content</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Source</th>
                  <th scope="col" className="px-3 py-2.5 font-medium text-right">Confidence</th>
                </tr>
              </thead>
              <tbody>
                {pagedItems.map((it) => {
                  const isSelected = selected?.id === it.id;
                  return (
                    <tr
                      key={it.id}
                      tabIndex={0}
                      className={`border-t border-border/45 hover:bg-accent/50 transition-colors duration-150 cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset ${isSelected ? 'bg-accent/40' : ''}`}
                      onClick={() => setSelected(it)}
                      onKeyDown={(e) => {
                        if (e.nativeEvent.isComposing || e.keyCode === 229) return;
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault();
                          setSelected(it);
                        }
                      }}
                    >
                      <td className="px-3 py-2.5 font-mono tabular-nums whitespace-nowrap">{it.id}</td>
                      <td className="px-3 py-2.5">
                        <Badge variant="outline" className="whitespace-nowrap">{it.vault}</Badge>
                      </td>
                      <td className="px-3 py-2.5 font-mono whitespace-nowrap">{it.workspace_id}</td>
                      <td className="px-3 py-2.5 max-w-md truncate">{it.body}</td>
                      <td className="px-3 py-2.5 font-mono text-muted-foreground whitespace-nowrap">{it.source || '—'}</td>
                      <td className="px-3 py-2.5 text-right font-mono tabular-nums whitespace-nowrap">{it.confidence.toFixed(2)}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          <PaginationBar
            total={items.length}
            page={safePage}
            pageSize={pageSize}
            onPageChange={setPage}
            onPageSizeChange={setPageSize}
            locale="en"
            ariaLabel="Knowledge records pagination"
          />
        </div>
      )}

      {selected ? (
        <aside className="rounded-lg border border-border bg-card p-4 space-y-2 text-xs">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div className="flex items-center gap-2 font-mono font-semibold">
              <span>Record #{selected.id}</span>
              <Badge variant="outline" className="whitespace-nowrap">{selected.vault}</Badge>
            </div>
            <Button size="sm" variant="ghost" onClick={() => setSelected(null)}>
              Close
            </Button>
          </div>
          <div className="text-muted-foreground tabular-nums">
            Workspace: <code className="font-mono">{selected.workspace_id}</code> · Source: <code className="font-mono">{selected.source || '—'}</code> · Tokens: {selected.token_count} · Confidence: {selected.confidence.toFixed(2)}
          </div>
          <pre className="whitespace-pre-wrap rounded-md border border-border bg-muted/20 p-3 font-mono text-xs max-h-64 overflow-auto">
            {selected.body}
          </pre>
        </aside>
      ) : null}

      <div className="flex items-center justify-between gap-2 flex-wrap border-t border-border pt-4">
        <h2 className="font-mono text-sm font-semibold">Workspace Memory Control Plane</h2>
        <select
          aria-label="Select memory workspace"
          className="h-9 rounded-md border border-border bg-background px-2.5 text-xs font-mono text-foreground"
          value={memoryWs}
          onChange={(e) => setMemoryWs(e.target.value)}
        >
          {workspaces.length > 0 ? (
            workspaces.map((w) => (
              <option key={w.id} value={w.id}>
                {w.display_name} ({w.id})
              </option>
            ))
          ) : (
            <option value="ws_default">ws_default</option>
          )}
        </select>
      </div>

      <PlaybooksPanel key={memoryWs} space={{ workspaceId: memoryWs }} />

      <FactoryMemoryPanel workspaceId={memoryWs} />

      <TaskSessionsPanel workspaceId={memoryWs} />

      <MemoryReviewPanel />
    </div>
  );
}
