import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { listKnowledgeRecords, type KnowledgeRecordItem } from '~/api/knowledge';
import { listWorkspaces } from '~/api/workspaces';
import { MemoryReviewPanel } from '~/components/MemoryReviewPanel';
import { FactoryMemoryPanel } from '~/components/FactoryMemoryPanel';
import { PlaybooksPanel } from '~/components/PlaybooksPanel';
import { TaskSessionsPanel } from '~/components/TaskSessionsPanel';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';

const VAULTS = ['all', 'wiki', 'skill', 'chat', 'codegraph'] as const;

export default function Knowledge() {
  const [search, setSearch] = useState('');
  const [vault, setVault] = useState<string>('all');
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
    queryKey: ['knowledge-records', vault, search],
    queryFn: () => listKnowledgeRecords({ vault, q: search.trim() || undefined, limit: 100 }),
    staleTime: 15_000,
  });

  const items = query.data?.items ?? [];

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div>
          <h1 className="text-2xl font-semibold">Knowledge Browser (F10)</h1>
          <p className="text-sm text-muted-foreground">
            Search workspace wiki, skills, chat memory, and codegraph grounding records.
          </p>
        </div>
        <Button size="sm" variant="outline" onClick={() => void query.refetch()}>
          Refresh
        </Button>
      </div>

      <div className="flex items-center gap-2 flex-wrap">
        <Input
          aria-label="Search knowledge records"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Search body or source…"
          className="h-9 max-w-sm text-xs"
        />
        <select
          aria-label="Filter vault"
          value={vault}
          onChange={(e) => setVault(e.target.value)}
          className="h-9 rounded-md border border-border bg-background px-2 text-xs"
        >
          {VAULTS.map((v) => (
            <option key={v} value={v}>
              {v === 'all' ? 'All vaults' : v}
            </option>
          ))}
        </select>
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
              {items.map((it) => (
                <tr
                  key={it.id}
                  className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150 cursor-pointer"
                  onClick={() => setSelected(it)}
                >
                  <td className="px-3 py-2 font-mono">{it.id}</td>
                  <td className="px-3 py-2"><Badge variant="outline">{it.vault}</Badge></td>
                  <td className="px-3 py-2 font-mono">{it.workspace_id}</td>
                  <td className="px-3 py-2 max-w-md truncate">{it.body}</td>
                  <td className="px-3 py-2 font-mono text-muted-foreground">{it.source || '—'}</td>
                  <td className="px-3 py-2 text-right font-mono">{it.confidence.toFixed(2)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {selected ? (
        <aside className="rounded-md border border-border bg-card p-4 space-y-2 text-xs">
          <div className="flex items-center justify-between">
            <div className="font-semibold">
              Record #{selected.id} <Badge variant="outline">{selected.vault}</Badge>
            </div>
            <Button size="sm" variant="ghost" onClick={() => setSelected(null)}>
              Close
            </Button>
          </div>
          <div className="text-muted-foreground">
            Workspace: <code>{selected.workspace_id}</code> · Source: <code>{selected.source || '—'}</code> · Tokens: {selected.token_count} · Confidence: {selected.confidence.toFixed(2)}
          </div>
          <pre className="whitespace-pre-wrap rounded border border-border bg-muted/20 p-3 font-mono text-[11px] max-h-64 overflow-auto">
            {selected.body}
          </pre>
        </aside>
      ) : null}

      <div className="flex items-center justify-between gap-2 flex-wrap border-t border-border pt-4">
        <div className="text-sm font-semibold">Workspace Memory Control Plane</div>
        <select
          aria-label="Select memory workspace"
          className="h-8 rounded-md border border-border bg-background px-2 text-xs font-mono"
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
