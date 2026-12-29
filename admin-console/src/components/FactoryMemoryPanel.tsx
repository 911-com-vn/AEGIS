import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createMemory,
  curateMemoriesLRU,
  type MemoryEntry,
  listMemories,
  listMemoryBindings,
  patchMemory,
  upsertMemoryBinding,
} from '~/api/memory';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { emitToast } from '~/components/ToastHost';

const shared = (m: MemoryEntry) => m.scope_kind === 'workspace' || m.scope_kind === 'factory';

/**
 * Wave Mem-1: Multi-Tier Factory & Agent Shared Memory Pool (Provenance +
 * Locked/User-Saved LRU Protection) & Pluggable Memory Provider Bindings.
 */
export function FactoryMemoryPanel({ workspaceId }: { workspaceId: string }) {
  const qc = useQueryClient();
  const wsId = workspaceId.trim();
  const [scopeFilter, setScopeFilter] = useState('');
  const [searchInput, setSearchInput] = useState('');
  const [debouncedQ, setDebouncedQ] = useState('');
  const [includeArchived, setIncludeArchived] = useState(false);

  const [newScopeKind, setNewScopeKind] = useState<'workspace' | 'factory' | 'agent' | 'user'>('factory');
  const [newScopeId, setNewScopeId] = useState('fac_core_backend');
  const [newKind, setNewKind] = useState<'fact' | 'rule' | 'lesson' | 'playbook' | 'decision' | 'profile'>('rule');
  const [newTitle, setNewTitle] = useState('');
  const [newContent, setNewContent] = useState('');
  const [newLocked, setNewLocked] = useState(false);

  const [bindTargetKind, setBindTargetKind] = useState<'workspace' | 'factory' | 'agent'>('workspace');
  const [bindTargetId, setBindTargetId] = useState(wsId || 'ws_default');
  const [bindProvider, setBindProvider] = useState('postgres_builtin');
  const [bindAutoHydrate, setBindAutoHydrate] = useState(true);
  const [bindAutoCapture, setBindAutoCapture] = useState(false);

  useEffect(() => {
    if (bindTargetKind === 'workspace' && wsId) {
      setBindTargetId(wsId);
    }
  }, [wsId, bindTargetKind]);

  useEffect(() => {
    const timer = window.setTimeout(() => setDebouncedQ(searchInput.trim()), 200);
    return () => window.clearTimeout(timer);
  }, [searchInput]);

  const memoriesQuery = useQuery({
    queryKey: ['memory-pool', wsId, scopeFilter, debouncedQ, includeArchived],
    queryFn: () =>
      listMemories(wsId, {
        scope_kind: scopeFilter || undefined,
        q: debouncedQ || undefined,
        include_archived: includeArchived,
      }),
    enabled: wsId.length > 0,
    retry: false,
  });

  const bindingsQuery = useQuery({
    queryKey: ['memory-bindings', wsId],
    queryFn: () => listMemoryBindings(wsId),
    enabled: wsId.length > 0,
    retry: false,
  });

  const createMut = useMutation({
    mutationFn: () =>
      createMemory(wsId, {
        scope_kind: newScopeKind,
        scope_id: newScopeKind === 'user' ? '' : newScopeId.trim() || wsId,
        kind: newKind === 'profile' && newScopeKind !== 'user' ? 'fact' : newKind,
        title: newTitle.trim(),
        content: newContent.trim(),
        locked: newLocked,
      }),
    onSuccess: () => {
      setNewTitle('');
      setNewContent('');
      setNewLocked(false);
      void qc.invalidateQueries({ queryKey: ['memory-pool', wsId] });
      emitToast('Saved new memory entry.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const patchMut = useMutation({
    mutationFn: ({ id, ...patch }: { id: string; locked?: boolean; archived?: boolean; approved?: boolean }) =>
      patchMemory(wsId, id, patch),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['memory-pool', wsId] });
      emitToast('Updated memory entry.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const curateMut = useMutation({
    mutationFn: () => curateMemoriesLRU(wsId, { max_active: 50 }),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ['memory-pool', wsId] });
      emitToast(`LRU curation done: kept ${res.kept_count}, archived ${res.archived_count}.`, 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const bindMut = useMutation({
    mutationFn: () =>
      upsertMemoryBinding(wsId, {
        target_kind: bindTargetKind,
        target_id: bindTargetId.trim() || wsId,
        provider_key: bindProvider,
        auto_hydrate: bindAutoHydrate,
        auto_capture: bindAutoCapture,
      }),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ['memory-bindings', wsId] });
      emitToast(`Saved memory provider binding: ${res.binding.provider_key}.`, 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const memories = memoriesQuery.data?.memories ?? [];
  const bindings = bindingsQuery.data?.bindings ?? [];

  return (
    <section
      className="rounded-md border border-border p-4 space-y-5"
      data-testid="factory-memory-panel"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-lg font-semibold">Factory & Agent Memory Pool (Mem-1)</h2>
          <p className="text-xs text-muted-foreground">
            Workspace and factory entries reach agents once an admin approved them. Entries marked “only me” are used in runs you start, and nobody else sees them.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Badge variant="outline" className="font-mono">{wsId || '—'}</Badge>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!wsId || curateMut.isPending}
            onClick={() => curateMut.mutate()}
          >
            Run LRU Curation
          </Button>
        </div>
      </div>

      {/* Add Memory Form */}
      <div className="rounded border border-border bg-muted/10 p-3 space-y-2 text-xs">
        <div className="font-semibold">Add Memory Entry</div>
        <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
          <select
            aria-label="Memory scope kind"
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            value={newScopeKind}
            onChange={(e) => setNewScopeKind(e.target.value as 'workspace' | 'factory' | 'agent' | 'user')}
          >
            <option value="workspace">workspace</option>
            <option value="factory">factory</option>
            <option value="agent">agent</option>
            <option value="user">only me</option>
          </select>
          <Input
            aria-label="Memory scope ID"
            className="h-8 text-xs font-mono"
            placeholder="fac_... or agt_..."
            value={newScopeKind === 'user' ? '' : newScopeId}
            disabled={newScopeKind === 'user'}
            onChange={(e) => setNewScopeId(e.target.value)}
          />
          <select
            aria-label="Memory entry kind"
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            value={newKind}
            onChange={(e) =>
              setNewKind(e.target.value as 'fact' | 'rule' | 'lesson' | 'playbook' | 'decision' | 'profile')
            }
          >
            <option value="rule">rule</option>
            <option value="playbook">playbook</option>
            <option value="lesson">lesson</option>
            <option value="fact">fact</option>
            <option value="decision">decision</option>
            {newScopeKind === 'user' ? <option value="profile">profile</option> : null}
          </select>
          <Input
            aria-label="Memory title"
            className="h-8 text-xs"
            placeholder="Short title..."
            value={newTitle}
            onChange={(e) => setNewTitle(e.target.value)}
          />
        </div>
        <div className="flex flex-wrap gap-2 items-center">
          <Input
            aria-label="Memory content"
            className="h-8 flex-1 text-xs"
            placeholder="Rule, playbook, or learned lesson to persist..."
            value={newContent}
            onChange={(e) => setNewContent(e.target.value)}
          />
          <label className="flex items-center gap-1">
            <input
              type="checkbox"
              checked={newLocked}
              onChange={(e) => setNewLocked(e.target.checked)}
            />
            Lock (LRU protected)
          </label>
          <Button
            type="button"
            size="sm"
            disabled={!wsId || !newContent.trim() || createMut.isPending}
            onClick={() => createMut.mutate()}
          >
            Save Memory
          </Button>
        </div>
      </div>

      {/* Filters & Memory List */}
      <div className="space-y-2">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <select
            aria-label="Filter memory scope"
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            value={scopeFilter}
            onChange={(e) => setScopeFilter(e.target.value)}
          >
            <option value="">All scopes</option>
            <option value="workspace">workspace</option>
            <option value="factory">factory</option>
            <option value="agent">agent</option>
            <option value="user">only me</option>
          </select>
          <Input
            aria-label="Search memory pool"
            className="h-8 max-w-xs text-xs"
            placeholder="Search title or content..."
            value={searchInput}
            onChange={(e) => setSearchInput(e.target.value)}
          />
          <label className="flex items-center gap-1.5 text-muted-foreground">
            <input
              type="checkbox"
              checked={includeArchived}
              onChange={(e) => setIncludeArchived(e.target.checked)}
            />
            Include archived
          </label>
        </div>

        {memoriesQuery.error ? (
          <QueryErrorBanner resource="memory pool" error={memoriesQuery.error} />
        ) : memoriesQuery.isLoading ? (
          <p className="text-xs text-muted-foreground">Loading memory pool…</p>
        ) : memories.length === 0 ? (
          <p className="text-xs text-muted-foreground">No memory entries found in {wsId}.</p>
        ) : (
          <div className="space-y-1.5">
            {memories.map((m) => (
              <div
                key={m.id}
                className="rounded border border-border p-2.5 text-xs space-y-1 bg-card"
              >
                <div className="flex items-center justify-between gap-2 flex-wrap">
                  <div className="flex items-center gap-1.5 flex-wrap">
                    <Badge variant="secondary">{m.scope_kind}:{m.scope_id}</Badge>
                    <Badge variant="outline">{m.kind}</Badge>
                    {m.locked ? <Badge variant="default">locked</Badge> : null}
                    {m.user_saved ? <Badge variant="success">user_saved</Badge> : null}
                    {shared(m) && !m.archived ? (
                      <Badge variant={m.approved_by ? 'success' : 'warning'}>
                        {m.approved_by ? 'agents use it' : 'waits for an admin'}
                      </Badge>
                    ) : null}
                    {m.retire_proposed ? <Badge variant="warning">unused for long: archive or keep?</Badge> : null}
                    {m.archived ? <Badge variant="warning">archived</Badge> : null}
                    <span className="font-semibold">{m.title || m.id}</span>
                  </div>
                  <div className="flex items-center gap-2">
                    <span className="text-[11px] text-muted-foreground">uses: {m.use_count}</span>
                    {shared(m) && !m.archived ? (
                      <button
                        type="button"
                        disabled={patchMut.isPending}
                        className="underline text-primary disabled:opacity-50"
                        onClick={() => patchMut.mutate({ id: m.id, approved: !m.approved_by })}
                      >
                        {m.approved_by ? 'Stop using' : 'Approve'}
                      </button>
                    ) : null}
                    {m.retire_proposed ? (
                      <button
                        type="button"
                        disabled={patchMut.isPending}
                        className="underline text-primary disabled:opacity-50"
                        onClick={() => patchMut.mutate({ id: m.id, archived: false })}
                      >
                        Keep
                      </button>
                    ) : null}
                    <button
                      type="button"
                      disabled={patchMut.isPending}
                      className="underline text-primary disabled:opacity-50"
                      onClick={() => patchMut.mutate({ id: m.id, locked: !m.locked })}
                    >
                      {m.locked ? 'Unlock' : 'Lock'}
                    </button>
                    <button
                      type="button"
                      disabled={patchMut.isPending}
                      className="text-destructive hover:underline disabled:opacity-50"
                      onClick={() => patchMut.mutate({ id: m.id, archived: !m.archived })}
                    >
                      {m.archived ? 'Restore' : 'Archive'}
                    </button>
                  </div>
                </div>
                <p className="text-muted-foreground">{m.content}</p>
                {m.provenance && (m.provenance.work_item_id || m.provenance.run_id) ? (
                  <div className="text-[11px] font-mono text-muted-foreground">
                    Provenance: {m.provenance.work_item_id || '—'} · {m.provenance.run_id || '—'} · {m.provenance.stage || '—'}
                  </div>
                ) : null}
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Memory Provider Bindings */}
      <div className="border-t border-border pt-3 space-y-2 text-xs">
        <div className="font-semibold">Memory Provider Bindings (PaperClip Control Plane)</div>
        {bindingsQuery.error ? (
          <QueryErrorBanner resource="memory bindings" error={bindingsQuery.error} />
        ) : null}
        <div className="flex flex-wrap gap-2 items-end">
          <div className="space-y-1">
            <Label htmlFor="mem-bind-target-kind" className="text-[11px]">Target Kind</Label>
            <select
              id="mem-bind-target-kind"
              aria-label="Binding target kind"
              className="h-8 rounded-md border border-border bg-background px-2 text-xs"
              value={bindTargetKind}
              onChange={(e) => setBindTargetKind(e.target.value as 'workspace' | 'factory' | 'agent')}
            >
              <option value="workspace">workspace</option>
              <option value="factory">factory</option>
              <option value="agent">agent</option>
            </select>
          </div>
          <div className="space-y-1">
            <Label htmlFor="mem-bind-target-id" className="text-[11px]">Target ID</Label>
            <Input
              id="mem-bind-target-id"
              aria-label="Binding target ID"
              className="h-8 w-40 text-xs font-mono"
              value={bindTargetId}
              onChange={(e) => setBindTargetId(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <Label htmlFor="mem-bind-provider" className="text-[11px]">Provider</Label>
            <select
              id="mem-bind-provider"
              aria-label="Binding provider key"
              className="h-8 rounded-md border border-border bg-background px-2 text-xs font-mono"
              value={bindProvider}
              onChange={(e) => setBindProvider(e.target.value)}
            >
              <option value="postgres_builtin">postgres_builtin</option>
              <option value="local_markdown">local_markdown</option>
              <option value="mcp_mem0">mcp_mem0</option>
              <option value="mcp_cognee">mcp_cognee</option>
              <option value="mcp_zep">mcp_zep</option>
            </select>
          </div>
          <label className="flex items-center gap-1 h-8">
            <input
              type="checkbox"
              checked={bindAutoHydrate}
              onChange={(e) => setBindAutoHydrate(e.target.checked)}
            />
            auto_hydrate
          </label>
          <label className="flex items-center gap-1 h-8">
            <input
              type="checkbox"
              checked={bindAutoCapture}
              onChange={(e) => setBindAutoCapture(e.target.checked)}
            />
            auto_capture
          </label>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!wsId || bindMut.isPending}
            onClick={() => bindMut.mutate()}
          >
            Save Binding
          </Button>
        </div>
        {bindings.length > 0 ? (
          <div className="flex flex-wrap gap-1.5">
            {bindings.map((b) => (
              <Badge key={b.id} variant="outline" className="font-mono">
                {b.target_kind}:{b.target_id} → {b.provider_key}
                {!b.auto_hydrate ? ' (hydrate off)' : ''}
              </Badge>
            ))}
          </div>
        ) : null}
      </div>
    </section>
  );
}
