import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createMemory,
  curateMemoriesLRU,
  listMemories,
  listMemoryBindings,
  patchMemory,
  upsertMemoryBinding,
} from '~/api/memory';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { emitToast } from '~/components/ToastHost';

/**
 * Wave Mem-1: Multi-Tier Factory & Agent Shared Memory Pool (Provenance +
 * Locked/User-Saved LRU Protection) & Pluggable Memory Provider Bindings.
 */
export function FactoryMemoryPanel() {
  const qc = useQueryClient();
  const [wsId, setWsId] = useState('ws_default');
  const [scopeFilter, setScopeFilter] = useState('');
  const [searchQ, setSearchQ] = useState('');

  const [newScopeKind, setNewScopeKind] = useState<'workspace' | 'factory' | 'agent'>('factory');
  const [newScopeId, setNewScopeId] = useState('fac_core_backend');
  const [newKind, setNewKind] = useState<'fact' | 'rule' | 'lesson' | 'playbook' | 'decision'>('rule');
  const [newTitle, setNewTitle] = useState('');
  const [newContent, setNewContent] = useState('');
  const [newLocked, setNewLocked] = useState(false);

  const [bindTargetKind, setBindTargetKind] = useState<'workspace' | 'factory' | 'agent'>('workspace');
  const [bindTargetId, setBindTargetId] = useState('ws_default');
  const [bindProvider, setBindProvider] = useState('postgres_builtin');

  const memoriesQuery = useQuery({
    queryKey: ['memory-pool', wsId, scopeFilter, searchQ],
    queryFn: () =>
      listMemories(wsId, {
        scope_kind: scopeFilter || undefined,
        q: searchQ.trim() || undefined,
      }),
    retry: false,
  });

  const bindingsQuery = useQuery({
    queryKey: ['memory-bindings', wsId],
    queryFn: () => listMemoryBindings(wsId),
    retry: false,
  });

  const createMut = useMutation({
    mutationFn: () =>
      createMemory(wsId, {
        scope_kind: newScopeKind,
        scope_id: newScopeId.trim() || wsId,
        kind: newKind,
        title: newTitle.trim(),
        content: newContent.trim(),
        locked: newLocked,
      }),
    onSuccess: () => {
      setNewTitle('');
      setNewContent('');
      setNewLocked(false);
      void qc.invalidateQueries({ queryKey: ['memory-pool', wsId] });
      emitToast('Đã lưu bản ghi Memory mới.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const patchMut = useMutation({
    mutationFn: ({ id, locked, archived }: { id: string; locked?: boolean; archived?: boolean }) =>
      patchMemory(wsId, id, { locked, archived }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['memory-pool', wsId] });
      emitToast('Đã cập nhật trạng thái Memory.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const curateMut = useMutation({
    mutationFn: () => curateMemoriesLRU(wsId, { max_active: 50 }),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ['memory-pool', wsId] });
      emitToast(`LRU Curation xong: giữ ${res.kept_count}, lưu trữ ${res.archived_count}.`, 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const bindMut = useMutation({
    mutationFn: () =>
      upsertMemoryBinding(wsId, {
        target_kind: bindTargetKind,
        target_id: bindTargetId.trim() || wsId,
        provider_key: bindProvider,
        auto_hydrate: true,
        auto_capture: false,
      }),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ['memory-bindings', wsId] });
      emitToast(`Đã cấu hình Memory Provider: ${res.binding.provider_key}.`, 'success');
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
            Quản lý bộ nhớ 4 tầng (Workspace / Factory / Agent) có Provenance, bảo vệ bản ghi Locked và cấu hình Provider Binding.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Input
            aria-label="Memory workspace ID"
            className="h-8 w-36 text-xs font-mono"
            value={wsId}
            onChange={(e) => setWsId(e.target.value)}
          />
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={curateMut.isPending}
            onClick={() => curateMut.mutate()}
          >
            Chạy LRU Curation
          </Button>
        </div>
      </div>

      {/* Add Memory Form */}
      <div className="rounded border border-border bg-muted/10 p-3 space-y-2 text-xs">
        <div className="font-semibold">Thêm Memory mới</div>
        <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
          <select
            aria-label="Memory scope kind"
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            value={newScopeKind}
            onChange={(e) => setNewScopeKind(e.target.value as 'workspace' | 'factory' | 'agent')}
          >
            <option value="workspace">workspace</option>
            <option value="factory">factory</option>
            <option value="agent">agent</option>
          </select>
          <Input
            aria-label="Memory scope ID"
            className="h-8 text-xs font-mono"
            placeholder="fac_... hoặc agt_..."
            value={newScopeId}
            onChange={(e) => setNewScopeId(e.target.value)}
          />
          <select
            aria-label="Memory entry kind"
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            value={newKind}
            onChange={(e) =>
              setNewKind(e.target.value as 'fact' | 'rule' | 'lesson' | 'playbook' | 'decision')
            }
          >
            <option value="rule">rule</option>
            <option value="playbook">playbook</option>
            <option value="lesson">lesson</option>
            <option value="fact">fact</option>
            <option value="decision">decision</option>
          </select>
          <Input
            aria-label="Memory title"
            className="h-8 text-xs"
            placeholder="Tiêu đề ngắn..."
            value={newTitle}
            onChange={(e) => setNewTitle(e.target.value)}
          />
        </div>
        <div className="flex flex-wrap gap-2 items-center">
          <Input
            aria-label="Memory content"
            className="h-8 flex-1 text-xs"
            placeholder="Nội dung quy tắc / bài học cần ghi nhớ cho Factory hoặc Agent..."
            value={newContent}
            onChange={(e) => setNewContent(e.target.value)}
          />
          <label className="flex items-center gap-1">
            <input
              type="checkbox"
              checked={newLocked}
              onChange={(e) => setNewLocked(e.target.checked)}
            />
            Lock (bảo vệ khỏi LRU)
          </label>
          <Button
            type="button"
            size="sm"
            disabled={!newContent.trim() || createMut.isPending}
            onClick={() => createMut.mutate()}
          >
            Lưu Memory
          </Button>
        </div>
      </div>

      {/* Filters & Memory List */}
      <div className="space-y-2">
        <div className="flex flex-wrap gap-2">
          <select
            aria-label="Filter memory scope"
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            value={scopeFilter}
            onChange={(e) => setScopeFilter(e.target.value)}
          >
            <option value="">Tất cả tầng</option>
            <option value="workspace">workspace</option>
            <option value="factory">factory</option>
            <option value="agent">agent</option>
          </select>
          <Input
            aria-label="Search memory pool"
            className="h-8 max-w-xs text-xs"
            placeholder="Tìm theo tiêu đề hoặc nội dung..."
            value={searchQ}
            onChange={(e) => setSearchQ(e.target.value)}
          />
        </div>

        {memories.length === 0 ? (
          <p className="text-xs text-muted-foreground">Chưa có bản ghi Memory nào trong {wsId}.</p>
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
                    <span className="font-semibold">{m.title || m.id}</span>
                  </div>
                  <div className="flex items-center gap-2">
                    <span className="text-[11px] text-muted-foreground">uses: {m.use_count}</span>
                    <button
                      type="button"
                      className="underline text-primary"
                      onClick={() => patchMut.mutate({ id: m.id, locked: !m.locked })}
                    >
                      {m.locked ? 'Unlock' : 'Lock'}
                    </button>
                    <button
                      type="button"
                      className="text-destructive hover:underline"
                      onClick={() => patchMut.mutate({ id: m.id, archived: true })}
                    >
                      Archive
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
        <div className="flex flex-wrap gap-2 items-end">
          <div className="space-y-1">
            <Label className="text-[11px]">Target Kind</Label>
            <select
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
            <Label className="text-[11px]">Target ID</Label>
            <Input
              aria-label="Binding target ID"
              className="h-8 w-40 text-xs font-mono"
              value={bindTargetId}
              onChange={(e) => setBindTargetId(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <Label className="text-[11px]">Provider</Label>
            <select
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
          <Button type="button" size="sm" variant="outline" disabled={bindMut.isPending} onClick={() => bindMut.mutate()}>
            Lưu Binding
          </Button>
        </div>
        {bindings.length > 0 ? (
          <div className="flex flex-wrap gap-1.5">
            {bindings.map((b) => (
              <Badge key={b.id} variant="outline" className="font-mono">
                {b.target_kind}:{b.target_id} → {b.provider_key}
              </Badge>
            ))}
          </div>
        ) : null}
      </div>
    </section>
  );
}
