import { useEffect, useRef, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { dispatchRun, listRuns } from '~/api/runs';
import { listNodes } from '~/api/nodes';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { MenuItemBlockedReason } from '~/components/MenuItemBlockedReason';
import { DelayedLoadingStatus } from '~/components/DelayedLoadingStatus';
import { loadRecentInputs, pushRecentInput } from '~/lib/recent_input';
import type { RunStatus } from '~/api/types';

function StatusBadge({ status }: { status: RunStatus }) {
  switch (status) {
    case 'PENDING':
    case 'QUEUED':
      return <Badge variant="secondary">{status}</Badge>;
    case 'RUNNING':
      return <Badge variant="warning">{status}</Badge>;
    case 'DONE':
      return <Badge variant="success">{status}</Badge>;
    case 'ERROR':
      return <Badge variant="destructive">ERROR</Badge>;
    case 'CANCELLED':
      return <Badge variant="outline">CANCELLED</Badge>;
    default:
      return <Badge variant="outline">{status}</Badge>;
  }
}

const SAMPLE_PROMPT =
  'Inspect /app/workspaces: read cmd/gatewayd/main.go and internal/router/http_router.go. Respond in Vietnamese with: (1) main /api/v1 route groups, (2) how auth & audit middleware work, and (3) 3 concrete security/reliability improvements.';

const READONLY_CAPABLE_ENGINES = new Set(['claude', 'codex']);

export default function Runs() {
  const navigate = useNavigate();
  const qc = useQueryClient();
  const { data, isLoading, error } = useQuery({
    queryKey: ['runs'],
    queryFn: listRuns,
    refetchInterval: 10_000,
  });
  const { data: nodesData } = useQuery({
    queryKey: ['nodes'],
    queryFn: listNodes,
    refetchInterval: 15_000,
  });

  const [workspaceId, setWorkspaceId] = useState('ws_default');
  const [engine, setEngine] = useState('claude');
  const [model, setModel] = useState('');
  const [customModel, setCustomModel] = useState(false);
  const [profile, setProfile] = useState('readonly');
  const [budgetUsd, setBudgetUsd] = useState('1.5');
  const [sessionId, setSessionId] = useState('');
  const [taskId, setTaskId] = useState('');
  const [prompt, setPrompt] = useState('');
  const [formError, setFormError] = useState<string | null>(null);
  const [search, setSearch] = useState('');
  const [statusFilter, setStatusFilter] = useState<string>('ALL');
  const searchRef = useRef<HTMLInputElement>(null);

  // F17-Δ22 #412: Pressing `/` focuses the runs search bar.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const tag = (e.target as HTMLElement | null)?.tagName?.toUpperCase();
      if (e.key === '/' && tag !== 'INPUT' && tag !== 'TEXTAREA' && tag !== 'SELECT') {
        e.preventDefault();
        searchRef.current?.focus();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  const matchedNode = (nodesData?.items ?? []).find((n) =>
    (n.labels ?? []).includes(`engine:${engine}`),
  );
  const availableModels = matchedNode?.models ?? [];
  const defaultModel = matchedNode?.default_model ?? '';
  const supportsReadonly = READONLY_CAPABLE_ENGINES.has(engine);

  const create = useMutation({
    mutationFn: dispatchRun,
    onSuccess: (res) => {
      setFormError(null);
      setPrompt('');
      void qc.invalidateQueries({ queryKey: ['runs'] });
      navigate(`/admin/runs/${res.run_id}`);
    },
    onError: (e: unknown) => {
      setFormError(e instanceof Error ? e.message : String(e));
    },
  });

  function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    const p = prompt.trim();
    if (!p) {
      setFormError('Prompt is required.');
      return;
    }
    const budget = parseFloat(budgetUsd);
    const isOpencode = engine === 'opencode';
    const wireEngine = isOpencode ? 'acp' : engine;
    const runnerLabels =
      engine === 'claude' || engine === 'agy' || engine === 'opencode'
        ? [`engine:${engine}`]
        : undefined;
    const m = model.trim();
    pushRecentInput(`${workspaceId.trim() || 'ws_default'}:${engine}`, p);
    create.mutate({
      workspace_id: workspaceId.trim() || 'ws_default',
      engine: wireEngine,
      prompt: p,
      ...(m ? { model: m } : {}),
      ...(supportsReadonly && profile ? { profile } : {}),
      ...(sessionId.trim() ? { session_id: sessionId.trim() } : {}),
      ...(taskId.trim() ? { task_id: taskId.trim() } : {}),
      ...(Number.isFinite(budget) && budget > 0 ? { budget_usd: budget } : {}),
      ...(runnerLabels ? { runner_labels: runnerLabels } : {}),
      ...(isOpencode
        ? { context: { acp_preset: 'opencode', acp_flavor: 'opencode', ...(m ? { model: m } : {}) } }
        : {}),
    });
  }

  const allItems = data?.items ?? [];
  const items = allItems.filter((r) => {
    if (statusFilter !== 'ALL' && r.status !== statusFilter) return false;
    const q = search.trim().toLowerCase();
    if (!q) return true;
    return (
      r.id.toLowerCase().includes(q) ||
      r.workspace_id.toLowerCase().includes(q) ||
      (r.prompt_preview ?? '').toLowerCase().includes(q)
    );
  });

  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-semibold">Runs</h1>

      <form
        onSubmit={onSubmit}
        className="rounded-md border border-border p-4 space-y-3 bg-muted/20"
      >
        <div className="flex items-center justify-between">
          <h2 className="text-sm font-semibold">Dispatch new run</h2>
          <Button
            type="button"
            size="sm"
            variant="ghost"
            onClick={() => setPrompt(SAMPLE_PROMPT)}
          >
            Fill sample analysis prompt
          </Button>
        </div>
        <div className="grid grid-cols-1 md:grid-cols-6 gap-2">
          <div>
            <Label htmlFor="run-ws" className="text-xs">Workspace</Label>
            <Input
              id="run-ws"
              value={workspaceId}
              onChange={(e) => setWorkspaceId(e.target.value)}
              placeholder="ws_default"
            />
          </div>
          <div>
            <Label htmlFor="run-engine" className="text-xs">Engine</Label>
            <select
              id="run-engine"
              className="flex h-10 w-full rounded-md border border-border bg-background px-2 text-sm"
              value={engine}
              onChange={(e) => {
                const next = e.target.value;
                setEngine(next);
                setModel('');
                setCustomModel(false);
                if (!READONLY_CAPABLE_ENGINES.has(next)) {
                  setProfile('');
                } else if (!profile) {
                  setProfile('readonly');
                }
              }}
            >
              <option value="claude">claude</option>
              <option value="agy">agy</option>
              <option value="opencode">opencode (ACP)</option>
              <option value="codex">codex</option>
              <option value="deepseek">deepseek</option>
              <option value="mock">mock</option>
            </select>
          </div>
          <div>
            <Label htmlFor="run-model" className="text-xs">
              Model {availableModels.length > 0 ? `(${availableModels.length})` : '(optional)'}
            </Label>
            {availableModels.length > 0 && !customModel ? (
              <select
                id="run-model"
                className="flex h-10 w-full rounded-md border border-border bg-background px-2 text-sm"
                value={model}
                onChange={(e) => {
                  if (e.target.value === '__custom__') {
                    setCustomModel(true);
                    setModel('');
                  } else {
                    setModel(e.target.value);
                  }
                }}
              >
                <option value="">
                  {defaultModel ? `default (${defaultModel})` : 'default'}
                </option>
                {availableModels.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.name}
                  </option>
                ))}
                <option value="__custom__">Custom…</option>
              </select>
            ) : (
              <div className="flex gap-1">
                <Input
                  id="run-model"
                  value={model}
                  onChange={(e) => setModel(e.target.value)}
                  placeholder={defaultModel || 'default'}
                />
                {availableModels.length > 0 && (
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => {
                      setCustomModel(false);
                      setModel('');
                    }}
                  >
                    List
                  </Button>
                )}
              </div>
            )}
          </div>
          <div>
            <Label htmlFor="run-profile" className="text-xs">Profile</Label>
            <select
              id="run-profile"
              className="flex h-10 w-full rounded-md border border-border bg-background px-3 text-sm"
              value={supportsReadonly ? profile : ''}
              onChange={(e) => setProfile(e.target.value)}
            >
              <option value="readonly" disabled={!supportsReadonly}>
                {supportsReadonly ? 'readonly' : 'readonly (unsupported)'}
              </option>
              <option value="">unrestricted</option>
            </select>
            <MenuItemBlockedReason
              reason={!supportsReadonly ? 'ACP/Codex node runs unrestricted only.' : undefined}
            />
          </div>
          <div>
            <Label htmlFor="run-budget" className="text-xs">Budget (USD)</Label>
            <Input
              id="run-budget"
              type="number"
              step="0.1"
              min="0.1"
              value={budgetUsd}
              onChange={(e) => setBudgetUsd(e.target.value)}
            />
          </div>
          <div>
            <Label htmlFor="run-session" className="text-xs">Session ID (optional)</Label>
            <Input
              id="run-session"
              value={sessionId}
              onChange={(e) => setSessionId(e.target.value)}
              placeholder="ses_demo_01"
            />
          </div>
        </div>
        <div className="grid grid-cols-1 md:grid-cols-5 gap-2 items-end">
          <div className="md:col-span-4">
            <Label htmlFor="run-prompt" className="text-xs">Prompt</Label>
            <textarea
              id="run-prompt"
              rows={3}
              className="flex w-full rounded-md border border-border bg-background px-3 py-2 text-sm"
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'ArrowUp' && !prompt.trim()) {
                  const recent = loadRecentInputs(`${workspaceId.trim() || 'ws_default'}:${engine}`);
                  if (recent[0]) {
                    e.preventDefault();
                    setPrompt(recent[0]);
                  }
                }
              }}
              placeholder="Describe a multi-step analysis or coding task… (↑ recalls last prompt)"
            />
          </div>
          <div className="space-y-2">
            <div>
              <Label htmlFor="run-task" className="text-xs">Task ID (optional)</Label>
              <Input
                id="run-task"
                value={taskId}
                onChange={(e) => setTaskId(e.target.value)}
                placeholder="tsk_…"
              />
            </div>
            <Button type="submit" className="w-full" disabled={create.isPending}>
              {create.isPending ? 'Dispatching…' : 'Dispatch run'}
            </Button>
          </div>
        </div>
        {formError ? (
          <p role="alert" className="text-sm text-destructive">{formError}</p>
        ) : null}
      </form>

      {isLoading ? (
        <DelayedLoadingStatus loading label="Loading runs…" />
      ) : error ? (
        <QueryErrorBanner resource="runs" error={error} />
      ) : allItems.length === 0 ? (
        <EmptyState message="No runs yet." hint="Use the form above or POST /api/v1/runs to dispatch a run." />
      ) : (
        <div className="space-y-2">
          <div className="flex items-center gap-2 flex-wrap">
            <Input
              ref={searchRef}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Filter runs… (/ to focus)"
              aria-label="Filter runs"
              className="h-8 max-w-xs text-xs"
            />
            {['ALL', 'RUNNING', 'DONE', 'ERROR', 'ORPHANED'].map((st) => (
              <button
                key={st}
                type="button"
                onClick={() => setStatusFilter(st)}
                className={`rounded-md border px-2 py-1 text-[11px] ${
                  statusFilter === st ? 'border-primary bg-muted font-medium' : 'border-border text-muted-foreground hover:bg-muted/50'
                }`}
              >
                {st}
              </button>
            ))}
          </div>
          <div className="rounded-md border border-border overflow-x-auto">
          <table className="w-full text-sm">
            <thead className="bg-muted/50 text-left">
              <tr>
                <th className="px-3 py-2">ID</th>
                <th className="px-3 py-2">Workspace</th>
                <th className="px-3 py-2">Status</th>
                <th className="px-3 py-2">Lane</th>
                <th className="px-3 py-2">Prompt</th>
                <th className="px-3 py-2">Created</th>
              </tr>
            </thead>
            <tbody>
              {items.map((r) => (
                <tr key={r.id} className="border-t hover:bg-muted/30">
                  <td className="px-3 py-2">
                    <Link className="text-primary underline" to={`/admin/runs/${r.id}`}>
                      <code>{r.id}</code>
                    </Link>
                  </td>
                  <td className="px-3 py-2">{r.workspace_id}</td>
                  <td className="px-3 py-2"><StatusBadge status={r.status} /></td>
                  <td className="px-3 py-2"><Badge variant="outline">{r.lane}</Badge></td>
                  <td className="px-3 py-2 truncate max-w-md">{r.prompt_preview}</td>
                  <td className="px-3 py-2 text-xs text-muted-foreground">
                    {new Date(r.created_at).toLocaleString()}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          </div>
        </div>
      )}
    </div>
  );
}
