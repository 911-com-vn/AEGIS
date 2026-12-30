import { useEffect, useMemo, useRef, useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { cancelledMessage, cancelRun, dispatchRun, listRuns, searchRuns } from '~/api/runs';
import { listNodes } from '~/api/nodes';
import { listWorkspaces } from '~/api/workspaces';
import { validateAttachments } from '~/api/system';
import { useLocale } from '~/hooks/useLocale';
import { t } from '~/i18n/messages';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { EmptyState } from '~/components/EmptyState';
import { PaginationBar } from '~/components/PaginationBar';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { MenuItemBlockedReason } from '~/components/MenuItemBlockedReason';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { emitToast } from '~/components/ToastHost';
import { DelayedLoadingStatus } from '~/components/DelayedLoadingStatus';
import { loadRecentInputs, pushRecentInput } from '~/lib/recent_input';
import {
  createRetainedViewStore,
  findTypeAheadIndex,
  loadDraftPrompt,
  saveDraftPrompt,
} from '~/lib/ui_ux_wave_b';
import { feedbackModeForDuration } from '~/lib/ui_feedback';
import { clampRect, fitDimensionsForAgent } from '~/lib/image_redact';
import { formatSearchCountStatus, preserveDraftOnHarnessSwitch } from '~/lib/wave_o_ui';
import { computeWrappedSummary } from '~/lib/wave_p_ui';
import type { RunStatus, RunSummary } from '~/api/types';

const retainedRunsFilter = createRetainedViewStore<{ search: string; statusFilter: string }>();

function AttentionDot({ status }: { status: RunStatus }) {
  if (status !== 'FAILED' && status !== 'ERROR' && status !== 'ORPHANED') return null;
  const tone = status === 'ORPHANED' ? 'bg-amber-500' : 'bg-destructive';
  return (
    <span
      aria-hidden="true"
      data-slot="attention-dot"
      className={`inline-block h-2 w-2 rounded-full ${tone}`}
    />
  );
}

function StatusBadge({ status }: { status: RunStatus }) {
  switch (status) {
    case 'PENDING':
    case 'QUEUED':
      return <Badge variant="secondary" className="whitespace-nowrap">{status}</Badge>;
    case 'RUNNING':
      return <Badge variant="warning" className="whitespace-nowrap">{status}</Badge>;
    case 'DONE':
      return <Badge variant="success" className="whitespace-nowrap">{status}</Badge>;
    case 'FAILED':
      return <Badge variant="destructive" className="whitespace-nowrap">FAILED</Badge>;
    case 'ERROR':
      return <Badge variant="destructive" className="whitespace-nowrap">ERROR</Badge>;
    case 'CANCELLED':
      return <Badge variant="outline" className="whitespace-nowrap">CANCELLED</Badge>;
    case 'ORPHANED':
      return <Badge variant="warning" className="whitespace-nowrap">ORPHANED</Badge>;
    default:
      return <Badge variant="outline" className="whitespace-nowrap">{status}</Badge>;
  }
}

const SAMPLE_PROMPT =
  'Inspect /app/workspaces: read cmd/gatewayd/main.go and internal/router/http_router.go. Respond in Vietnamese with: (1) main /api/v1 route groups, (2) how auth & audit middleware work, and (3) 3 concrete security/reliability improvements.';

function formatRunCost(usd?: number): string {
  if (typeof usd !== 'number' || !Number.isFinite(usd) || usd <= 0) return '—';
  return usd < 0.01 ? `$${usd.toFixed(4)}` : `$${usd.toFixed(3)}`;
}

function formatRunDuration(ms?: number): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return '—';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const totalSec = Math.round(ms / 1000);
  if (totalSec < 60) return `${totalSec}s`;
  const min = Math.floor(totalSec / 60);
  const sec = totalSec % 60;
  return `${min}m ${sec}s`;
}

const READONLY_CAPABLE_ENGINES = new Set(['claude', 'codex']);
const ENGINE_LABEL_ENGINES = new Set(['claude', 'codex', 'agy', 'opencode']);
const STATUS_TABS = ['ALL', 'PENDING', 'QUEUED', 'RUNNING', 'DONE', 'ERROR', 'FAILED', 'CANCELLED', 'ORPHANED'];

async function readImageDimensions(file: File): Promise<{ width: number; height: number } | null> {
  if (typeof URL === 'undefined' || typeof URL.createObjectURL !== 'function' || typeof Image === 'undefined') {
    return null;
  }
  const url = URL.createObjectURL(file);
  try {
    return await new Promise<{ width: number; height: number } | null>((resolve) => {
      const img = new Image();
      img.onload = () => resolve(img.naturalWidth > 0 && img.naturalHeight > 0 ? { width: img.naturalWidth, height: img.naturalHeight } : null);
      img.onerror = () => resolve(null);
      img.src = url;
    });
  } finally {
    URL.revokeObjectURL(url);
  }
}

export default function Runs() {
  const locale = useLocale();
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const qc = useQueryClient();

  const { data, isLoading, isFetching, error, refetch } = useQuery({
    queryKey: ['runs'],
    queryFn: listRuns,
    refetchInterval: 10_000,
  });
  const { data: nodesData } = useQuery({
    queryKey: ['nodes'],
    queryFn: listNodes,
    refetchInterval: 15_000,
  });
  const { data: workspacesData } = useQuery({
    queryKey: ['workspaces'],
    queryFn: listWorkspaces,
    staleTime: 30_000,
  });

  const retained = retainedRunsFilter.load('runs:filter');
  const paramWs = searchParams.get('workspace') ?? '';
  const paramNode = searchParams.get('node') ?? '';
  const paramQ = searchParams.get('q') ?? '';
  const paramStatus = searchParams.get('status') ?? '';

  const [workspaceId, setWorkspaceId] = useState(paramWs || 'ws_default');
  const [engine, setEngine] = useState('claude');
  const [model, setModel] = useState('');
  const [customModel, setCustomModel] = useState(false);
  const [profile, setProfile] = useState('readonly');
  const [budgetUsd, setBudgetUsd] = useState('1.5');
  const [sessionId, setSessionId] = useState('');
  const [taskId, setTaskId] = useState('');
  const [extraLabels, setExtraLabels] = useState(paramNode ? '' : '');
  const [prompt, setPrompt] = useState(() => loadDraftPrompt('runs:prompt'));
  const [formError, setFormError] = useState<string | null>(null);
  const [search, setSearch] = useState(() => paramQ || paramNode || retained?.search || '');
  const [statusFilter, setStatusFilter] = useState<string>(() => paramStatus || retained?.statusFilter || 'ALL');
  const [wsFilter, setWsFilter] = useState<string>(paramWs || 'all');
  const [laneFilter, setLaneFilter] = useState<string>('all');
  const [serverMatches, setServerMatches] = useState<RunSummary[] | null>(null);
  const [cancelTargetId, setCancelTargetId] = useState<string | null>(null);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);

  useEffect(() => {
    setPage(1);
  }, [search, statusFilter, wsFilter, laneFilter, serverMatches, pageSize]);

  useEffect(() => {
    if (paramWs) {
      setWorkspaceId(paramWs);
      setWsFilter(paramWs);
    }
    if (paramNode) {
      setSearch(paramNode);
    } else if (paramQ) {
      setSearch(paramQ);
    }
    if (paramStatus) {
      setStatusFilter(paramStatus.toUpperCase());
    }
  }, [paramWs, paramNode, paramQ, paramStatus]);

  const cancelMut = useMutation({
    mutationFn: (runId: string) => cancelRun(runId),
    onSuccess: (res) => {
      setCancelTargetId(null);
      void qc.invalidateQueries({ queryKey: ['runs'] });
      void qc.invalidateQueries({ queryKey: ['run', res.run_id] });
      if (res.cancelled) {
        emitToast(cancelledMessage(res), 'success');
      } else {
        emitToast(`Run ${res.run_id} is already ${res.status}`, 'default');
      }
    },
    onError: (e: unknown) => {
      setCancelTargetId(null);
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    },
  });

  const [attachmentMeta, setAttachmentMeta] = useState<{
    name: string;
    size_bytes: number;
    mime_type: string;
    fitted?: { width: number; height: number };
  } | null>(null);
  const [dispatchElapsedMs, setDispatchElapsedMs] = useState(0);
  const searchRef = useRef<HTMLInputElement | null>(null);
  const [searchEl, setSearchEl] = useState<HTMLInputElement | null>(null);
  const suppressSlashRef = useRef(false);
  const modelTypeAheadRef = useRef('');

  useEffect(() => {
    saveDraftPrompt('runs:prompt', prompt);
  }, [prompt]);

  useEffect(() => {
    retainedRunsFilter.save('runs:filter', { search, statusFilter });
  }, [search, statusFilter]);

  useEffect(() => {
    let resetTimer: number | null = null;
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey || e.repeat) return;
      const el = e.target as HTMLElement | null;
      const tag = el?.tagName?.toUpperCase();
      const ceAttr = el?.getAttribute?.('contenteditable');
      const isEditable =
        tag === 'INPUT' ||
        tag === 'TEXTAREA' ||
        tag === 'SELECT' ||
        Boolean(el?.isContentEditable) ||
        ceAttr === 'true' ||
        ceAttr === '' ||
        Boolean(el?.closest?.('[contenteditable="true"], [contenteditable=""]'));
      if (isEditable) return;
      if (e.key !== '/') return;
      e.preventDefault();
      e.stopPropagation();
      suppressSlashRef.current = true;
      if (resetTimer !== null) window.clearTimeout(resetTimer);
      resetTimer = window.setTimeout(() => {
        suppressSlashRef.current = false;
      }, 100);
      searchRef.current?.focus();
    };
    const onKeyUp = (e: KeyboardEvent) => {
      if (e.key === '/') {
        suppressSlashRef.current = false;
      }
    };
    window.addEventListener('keydown', onKey, true);
    window.addEventListener('keyup', onKeyUp, true);
    return () => {
      if (resetTimer !== null) window.clearTimeout(resetTimer);
      window.removeEventListener('keydown', onKey, true);
      window.removeEventListener('keyup', onKeyUp, true);
    };
  }, []);

  useEffect(() => {
    if (!searchEl) return;
    const onBeforeInput = (e: Event) => {
      const ie = e as InputEvent;
      if (suppressSlashRef.current && ie.data === '/') {
        e.preventDefault();
      }
    };
    searchEl.addEventListener('beforeinput', onBeforeInput);
    return () => {
      searchEl.removeEventListener('beforeinput', onBeforeInput);
    };
  }, [searchEl]);

  const workspaces = workspacesData?.items ?? [];
  const activeWorkspaces = useMemo(
    () => workspaces.filter((w) => !w.archived),
    [workspaces],
  );
  const selectedWorkspaceObj = workspaces.find((w) => w.id === workspaceId.trim());
  const selectedWorkspaceArchived = Boolean(selectedWorkspaceObj?.archived);

  const matchedNode = (nodesData?.items ?? []).find((n) =>
    (n.labels ?? []).includes(`engine:${engine}`),
  );
  const availableModels = matchedNode?.models ?? [];
  const defaultModel = matchedNode?.default_model ?? '';
  const supportsReadonly = READONLY_CAPABLE_ENGINES.has(engine);

  const create = useMutation({
    mutationFn: (input: Parameters<typeof dispatchRun>[0]) => dispatchRun(input),
    onSuccess: (res) => {
      setFormError(null);
      setPrompt('');
      saveDraftPrompt('runs:prompt', '');
      setAttachmentMeta(null);
      void qc.invalidateQueries({ queryKey: ['runs'] });
      navigate(`/admin/runs/${res.run_id}`);
    },
    onError: (e: unknown) => {
      setFormError(e instanceof Error ? e.message : String(e));
    },
  });

  useEffect(() => {
    if (!create.isPending) {
      setDispatchElapsedMs(0);
      return;
    }
    const start = Date.now();
    const id = window.setInterval(() => setDispatchElapsedMs(Date.now() - start), 150);
    return () => window.clearInterval(id);
  }, [create.isPending]);

  const dispatchMode = feedbackModeForDuration(dispatchElapsedMs);

  async function onAttachImage(file: File | undefined) {
    if (!file) return;
    try {
      await validateAttachments([
        { name: file.name, size_bytes: file.size, mime_type: file.type || 'image/png' },
      ]);
      const dims = await readImageDimensions(file);
      const fitted = dims ? fitDimensionsForAgent(dims.width, dims.height) : undefined;
      const crop = fitted
        ? clampRect({ x: 0, y: 0, width: fitted.width, height: fitted.height }, fitted.width, fitted.height)
        : undefined;
      setAttachmentMeta({
        name: file.name,
        size_bytes: file.size,
        mime_type: file.type || 'image/png',
        ...(crop ? { fitted: { width: crop.width, height: crop.height } } : {}),
      });
      setFormError(null);
    } catch (e) {
      setFormError(e instanceof Error ? e.message : String(e));
    }
  }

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
    const labels: string[] = [];
    if (ENGINE_LABEL_ENGINES.has(engine)) {
      labels.push(`engine:${engine}`);
    }
    for (const part of extraLabels.split(',')) {
      const lbl = part.trim().toLowerCase();
      if (lbl && !labels.includes(lbl)) labels.push(lbl);
    }
    const runnerLabels = labels.length > 0 ? labels : undefined;
    const m = model.trim();
    pushRecentInput(`${workspaceId.trim() || 'ws_default'}:${engine}`, p);
    const ctx: Record<string, unknown> = {
      ...(isOpencode ? { acp_preset: 'opencode', acp_flavor: 'opencode', ...(m ? { model: m } : {}) } : {}),
      ...(attachmentMeta ? { attachments: [attachmentMeta] } : {}),
    };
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
      ...(Object.keys(ctx).length > 0 ? { context: ctx } : {}),
    });
  }

  const allItems = serverMatches ?? (data?.items ?? []);
  const wsOptions = useMemo(() => {
    const set = new Set<string>(allItems.map((r) => r.workspace_id).filter(Boolean));
    for (const w of workspaces) set.add(w.id);
    return Array.from(set).sort();
  }, [allItems, workspaces]);
  const laneOptions = useMemo(
    () => Array.from(new Set(allItems.map((r) => r.lane).filter(Boolean))).sort(),
    [allItems],
  );

  const items = allItems.filter((r) => {
    if (statusFilter !== 'ALL' && r.status !== statusFilter) return false;
    if (wsFilter !== 'all' && r.workspace_id !== wsFilter) return false;
    if (laneFilter !== 'all' && r.lane !== laneFilter) return false;
    const q = search.trim().toLowerCase();
    if (!q) return true;
    return (
      r.id.toLowerCase().includes(q) ||
      r.workspace_id.toLowerCase().includes(q) ||
      (r.prompt_preview ?? '').toLowerCase().includes(q) ||
      (r.engine ?? '').toLowerCase().includes(q) ||
      (r.model ?? '').toLowerCase().includes(q) ||
      (r.node_id ?? '').toLowerCase().includes(q)
    );
  });
  const wrapped = computeWrappedSummary(allItems);
  const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
  const safePage = Math.min(page, totalPages);
  const pageStart = (safePage - 1) * pageSize;
  const pagedItems = items.slice(pageStart, pageStart + pageSize);

  return (
    <div className="w-full space-y-5">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div className="flex items-center gap-2.5 flex-wrap">
          <h1 className="font-mono text-2xl font-semibold tracking-tight">{t(locale, 'runs.title')}</h1>
          <Badge variant="outline" className="tabular-nums whitespace-nowrap">
            {items.length} / {allItems.length}
          </Badge>
        </div>
        <Button size="sm" variant="outline" disabled={isFetching} onClick={() => void refetch()}>
          {t(locale, 'runs.refresh')}
        </Button>
      </div>

      <form
        onSubmit={onSubmit}
        className="rounded-lg border border-border bg-card p-4 space-y-3"
      >
        <div className="flex items-center justify-between flex-wrap gap-2">
          <h2 className="text-sm font-semibold">{t(locale, 'runs.dispatch.title')}</h2>
          <Button
            type="button"
            size="sm"
            variant="ghost"
            onClick={() => setPrompt(SAMPLE_PROMPT)}
          >
            {t(locale, 'runs.dispatch.sample')}
          </Button>
        </div>
        <div className="grid grid-cols-1 md:grid-cols-6 gap-2">
          <div>
            <Label htmlFor="run-ws" className="text-xs">Workspace</Label>
            <Input
              id="run-ws"
              list="runs-workspace-list"
              value={workspaceId}
              onChange={(e) => setWorkspaceId(e.target.value)}
              placeholder="ws_default"
            />
            <datalist id="runs-workspace-list">
              {activeWorkspaces.map((w) => (
                <option key={w.id} value={w.id}>
                  {w.display_name}
                </option>
              ))}
            </datalist>
            {selectedWorkspaceArchived ? (
              <p className="mt-0.5 text-xs text-amber-600 dark:text-amber-400">
                {t(locale, 'runs.dispatch.workspace_archived_warn')}
              </p>
            ) : null}
          </div>
          <div>
            <Label htmlFor="run-engine" className="text-xs">Engine</Label>
            <select
              id="run-engine"
              className="flex h-10 w-full rounded-md border border-border bg-background px-2 text-sm"
              value={engine}
              onChange={(e) => {
                const next = e.target.value;
                setPrompt((prev) => preserveDraftOnHarnessSwitch(prev, engine, next));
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
                onKeyDown={(e) => {
                  if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
                    modelTypeAheadRef.current = (modelTypeAheadRef.current + e.key).slice(-12);
                    const idx = findTypeAheadIndex(
                      availableModels.map((m) => m.name || m.id),
                      modelTypeAheadRef.current,
                    );
                    if (idx >= 0 && availableModels[idx]) {
                      setModel(availableModels[idx].id);
                    }
                  } else if (e.key === 'Backspace') {
                    modelTypeAheadRef.current = '';
                  }
                }}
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
            <p className="mt-0.5 text-xs text-muted-foreground">
              {t(locale, 'runs.dispatch.budget_hint')}
            </p>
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
            <div className="mt-1.5 flex items-center gap-2 flex-wrap text-xs text-muted-foreground">
              <label className="cursor-pointer underline">
                Attach image
                <input
                  type="file"
                  accept="image/*"
                  className="hidden"
                  onChange={(e) => void onAttachImage(e.target.files?.[0])}
                />
              </label>
              <span>{t(locale, 'runs.dispatch.attach_hint')}</span>
              {attachmentMeta ? (
                <span className="text-foreground tabular-nums">
                  {attachmentMeta.name}
                  {attachmentMeta.fitted
                    ? ` (${attachmentMeta.fitted.width}×${attachmentMeta.fitted.height})`
                    : ` (${attachmentMeta.size_bytes} B)`}
                </span>
              ) : null}
            </div>
          </div>
          <div className="space-y-2">
            <div>
              <Label htmlFor="run-labels" className="text-xs">
                {t(locale, 'runs.dispatch.runner_labels')}
              </Label>
              <Input
                id="run-labels"
                value={extraLabels}
                onChange={(e) => setExtraLabels(e.target.value)}
                placeholder="docker,gpu:a100"
              />
            </div>
            <div>
              <Label htmlFor="run-task" className="text-xs">Task ID (optional)</Label>
              <Input
                id="run-task"
                value={taskId}
                onChange={(e) => setTaskId(e.target.value)}
                placeholder="tsk_…"
              />
            </div>
            <Button type="submit" className="w-full min-w-[130px]" disabled={create.isPending}>
              {create.isPending
                ? dispatchMode === 'stage'
                  ? t(locale, 'runs.dispatch.queuing')
                  : t(locale, 'runs.dispatch.working')
                : t(locale, 'runs.dispatch.submit')}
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
        <EmptyState message={t(locale, 'runs.empty')} hint={t(locale, 'runs.empty_hint')} />
      ) : (
        <div className="space-y-3">
          <div className="rounded-lg border border-border bg-card p-3 space-y-2.5">
          <div className="flex items-center gap-2 flex-wrap">
            <Input
              ref={(node) => {
                searchRef.current = node;
                setSearchEl((prev) => (prev === node ? prev : node));
              }}
              value={search}
              onBeforeInput={(e) => {
                const ev = e.nativeEvent as InputEvent;
                if (suppressSlashRef.current && ev.data === '/') {
                  e.preventDefault();
                }
              }}
              onChange={(e) => {
                const val = e.target.value;
                if (suppressSlashRef.current) {
                  suppressSlashRef.current = false;
                  if (val.length === search.length + 1) {
                    let diffIdx = 0;
                    while (diffIdx < search.length && val[diffIdx] === search[diffIdx]) {
                      diffIdx += 1;
                    }
                    if (
                      val[diffIdx] === '/' &&
                      val.slice(0, diffIdx) + val.slice(diffIdx + 1) === search
                    ) {
                      return;
                    }
                  }
                }
                setSearch(val);
                if (!val.trim()) setServerMatches(null);
              }}
              placeholder={t(locale, 'runs.filter.placeholder')}
              aria-label="Filter runs"
              className="h-8 max-w-xs text-xs"
            />
            <select
              aria-label="Filter workspace"
              className="h-8 rounded-md border border-border bg-background px-2 text-xs"
              value={wsFilter}
              onChange={(e) => setWsFilter(e.target.value)}
            >
              <option value="all">{t(locale, 'runs.filter.all_workspaces')}</option>
              {wsOptions.map((ws) => (
                <option key={ws} value={ws}>
                  {ws}
                </option>
              ))}
            </select>
            {laneOptions.length > 0 ? (
              <select
                aria-label="Filter lane"
                className="h-8 rounded-md border border-border bg-background px-2 text-xs"
                value={laneFilter}
                onChange={(e) => setLaneFilter(e.target.value)}
              >
                <option value="all">{t(locale, 'runs.filter.all_lanes')}</option>
                {laneOptions.map((ln) => (
                  <option key={ln} value={ln}>
                    {ln}
                  </option>
                ))}
              </select>
            ) : null}
            {search.trim() ? (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={async () => {
                  try {
                    const res = await searchRuns(search.trim());
                    setServerMatches(res.items);
                  } catch {
                    setServerMatches(null);
                  }
                }}
              >
                {t(locale, 'runs.search_server')}
              </Button>
            ) : null}
            {serverMatches ? (
              <Button type="button" size="sm" variant="ghost" onClick={() => setServerMatches(null)}>
                {t(locale, 'runs.reset_search')}
              </Button>
            ) : null}
          </div>
          <div className="flex items-center gap-1.5 flex-wrap">
            {STATUS_TABS.map((st) => (
              <button
                key={st}
                type="button"
                onClick={() => setStatusFilter(st)}
                className={`rounded-md border px-2 py-1 text-xs transition-colors duration-150 ${
                  statusFilter === st
                    ? 'border-primary bg-muted font-medium'
                    : 'border-border text-muted-foreground hover:bg-muted/50'
                }`}
              >
                {st}
              </button>
            ))}
            <span className="ml-auto text-xs text-muted-foreground tabular-nums">
              {formatSearchCountStatus(items.length, allItems.length)} · {wrapped.done}/{wrapped.total} done
            </span>
          </div>
          </div>
          <div className="rounded-lg border border-border bg-card overflow-x-auto">
            <table className="w-full text-sm border-collapse">
              <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
                <tr>
                  <th scope="col" className="px-3 py-2.5 font-medium">ID</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Workspace</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Status</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Lane</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Engine / Model</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Node</th>
                  <th scope="col" className="px-3 py-2.5 font-medium text-right">Cost</th>
                  <th scope="col" className="px-3 py-2.5 font-medium text-right">Duration</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Prompt</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Created</th>
                  <th scope="col" className="px-3 py-2.5 font-medium text-right">Actions</th>
                </tr>
              </thead>
              <tbody>
                {pagedItems.map((r) => {
                  const isLive = r.status === 'RUNNING' || r.status === 'QUEUED' || r.status === 'PENDING';
                  return (
                    <tr key={r.id} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
                      <td className="px-3 py-2">
                        <Link
                          className="text-primary underline inline-flex items-center gap-1.5"
                          to={`/admin/runs/${r.id}`}
                        >
                          <AttentionDot status={r.status} />
                          <code>{r.id}</code>
                        </Link>
                      </td>
                      <td className="px-3 py-2">{r.workspace_id}</td>
                      <td className="px-3 py-2"><StatusBadge status={r.status} /></td>
                      <td className="px-3 py-2"><Badge variant="outline" className="whitespace-nowrap">{r.lane}</Badge></td>
                      <td className="px-3 py-2 text-xs whitespace-nowrap">
                        {r.engine ? (
                          <div>
                            <div className="font-mono">{r.engine}</div>
                            {r.model ? (
                              <div className="text-xs text-muted-foreground">{r.model}</div>
                            ) : null}
                          </div>
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </td>
                      <td className="px-3 py-2 font-mono text-xs whitespace-nowrap">
                        {r.node_id ? (
                          <Link className="underline" to={`/admin/nodes`}>
                            {r.node_id}
                          </Link>
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </td>
                      <td className="px-3 py-2 text-right font-mono text-xs whitespace-nowrap tabular-nums">
                        {formatRunCost(r.cost_usd)}
                      </td>
                      <td className="px-3 py-2 text-right font-mono text-xs whitespace-nowrap tabular-nums">
                        {formatRunDuration(r.duration_ms)}
                      </td>
                      <td className="px-3 py-2 truncate max-w-md">{r.prompt_preview}</td>
                      <td className="px-3 py-2 text-xs text-muted-foreground tabular-nums">
                        {new Date(r.created_at).toLocaleString()}
                      </td>
                      <td className="px-3 py-2 text-right">
                        {isLive ? (
                          <Button
                            type="button"
                            size="sm"
                            variant="destructive"
                            disabled={cancelMut.isPending && cancelTargetId === r.id}
                            onClick={() => setCancelTargetId(r.id)}
                          >
                            Cancel
                          </Button>
                        ) : (
                          <span className="text-xs text-muted-foreground">—</span>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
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
              ariaLabel={locale === 'vi' ? 'Phân trang danh sách runs' : 'Runs pagination'}
            />
          ) : null}
          <ConfirmDialog
            open={cancelTargetId !== null}
            title="Cancel active run?"
            description={
              cancelTargetId ? `Stop run ${cancelTargetId} immediately via the F7 cancel channel?` : ''
            }
            confirmLabel="Cancel run"
            cancelLabel="Keep running"
            destructive
            onConfirm={() => {
              if (cancelTargetId) cancelMut.mutate(cancelTargetId);
            }}
            onCancel={() => setCancelTargetId(null)}
          />
        </div>
      )}
    </div>
  );
}
