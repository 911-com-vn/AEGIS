import { useEffect, useMemo, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  decideApproval,
  getCurrentPrincipal,
  listApprovalCards,
  listApprovals,
  normalizeApproval,
} from '~/api/approvals';
import { listWorkspaces } from '~/api/workspaces';
import { getOperatorInbox } from '~/api/search_inbox';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { SecuritySurface } from '~/components/SecuritySurface';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { UiBlockClosedRow } from '~/components/UiBlockCard';
import { ApprovalPayloadCard, extractPermissionOptions } from '~/components/ApprovalPayloadCard';
import { ApprovalAutoPoliciesPanel } from '~/components/ApprovalAutoPoliciesPanel';
import { emitToast } from '~/components/ToastHost';
import { useLocale } from '~/hooks/useLocale';
import { t } from '~/i18n/messages';
import type { Approval, ApprovalCard, ApprovalState, RiskClass } from '~/api/types';

type ApprovalFilter = ApprovalState | 'all';
type RiskFilter = RiskClass | 'all';
type ActiveTab = 'queue' | 'policies' | 'inbox';

const RECENT_CLOSED_KEY = 'aegis:approvals:recent_closed';
const FATIGUE_THRESHOLD = 10;
const EXPIRING_SOON_MS = 15 * 60 * 1000;

function readRecentClosed(): Array<{ id: string; decision: string }> {
  try {
    const raw = window.sessionStorage.getItem(RECENT_CLOSED_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (x): x is { id: string; decision: string } =>
        Boolean(x && typeof x.id === 'string' && typeof x.decision === 'string'),
    );
  } catch {
    return [];
  }
}

function writeRecentClosed(items: Array<{ id: string; decision: string }>) {
  try {
    window.sessionStorage.setItem(RECENT_CLOSED_KEY, JSON.stringify(items));
  } catch {
    // ignore storage errors
  }
}

function RiskBadge({ risk }: { risk: Approval['risk_class'] }) {
  if (risk === 'destructive') return <Badge variant="destructive" className="whitespace-nowrap">{risk}</Badge>;
  if (risk === 'write.shared' || risk === 'egress') return <Badge variant="warning" className="whitespace-nowrap">{risk}</Badge>;
  return <Badge variant="secondary" className="whitespace-nowrap">{risk}</Badge>;
}

function StateBadge({ state }: { state: Approval['state'] }) {
  if (state === 'approved') return <Badge variant="success" className="whitespace-nowrap">{state}</Badge>;
  if (state === 'denied') return <Badge variant="destructive" className="whitespace-nowrap">{state}</Badge>;
  if (state === 'expired') return <Badge variant="outline" className="whitespace-nowrap">{state}</Badge>;
  return <Badge variant="warning" className="whitespace-nowrap">{state}</Badge>;
}

function formatTimestamp(iso?: string): string {
  if (!iso || iso.startsWith('0001-01-01')) return '—';
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return '—';
  return new Date(ms).toLocaleString();
}

function formatRelativeAge(iso?: string): { text: string; level: 'normal' | 'warn' | 'high' } {
  if (!iso || iso.startsWith('0001-01-01')) return { text: '—', level: 'normal' };
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return { text: '—', level: 'normal' };
  const diffMs = Math.max(0, Date.now() - ms);
  const mins = Math.floor(diffMs / 60_000);
  if (mins < 60) return { text: `${mins}m`, level: 'normal' };
  const hours = Math.floor(mins / 60);
  if (hours < 4) return { text: `${hours}h ${mins % 60}m`, level: 'warn' };
  return { text: `${hours}h`, level: 'high' };
}

function isExpiringSoon(iso?: string): boolean {
  if (!iso || iso.startsWith('0001-01-01')) return false;
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return false;
  const left = ms - Date.now();
  return left > 0 && left <= EXPIRING_SOON_MS;
}

export default function Approvals() {
  const locale = useLocale();
  const qc = useQueryClient();
  const [searchParams, setSearchParams] = useSearchParams();
  const tabParam = searchParams.get('tab');
  const activeTab: ActiveTab =
    tabParam === 'policies' ? 'policies' : tabParam === 'inbox' ? 'inbox' : 'queue';

  const [stateFilter, setStateFilter] = useState<ApprovalFilter>('pending');
  const [workspaceFilter, setWorkspaceFilter] = useState('');
  const [riskFilter, setRiskFilter] = useState<RiskFilter>('all');
  const [searchText, setSearchText] = useState('');
  const [confirmApprove, setConfirmApprove] = useState<Approval | null>(null);
  const [confirmDeny, setConfirmDeny] = useState<Approval | null>(null);
  const [selectedOptions, setSelectedOptions] = useState<Record<string, string>>({});
  const [reasons, setReasons] = useState<Record<string, string>>({});
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [recentClosed, setRecentClosed] = useState<Array<{ id: string; decision: string }>>(() =>
    readRecentClosed(),
  );

  useEffect(() => {
    writeRecentClosed(recentClosed);
  }, [recentClosed]);

  const { data, isLoading, isFetching, error, dataUpdatedAt, refetch } = useQuery({
    queryKey: ['approvals', stateFilter, workspaceFilter],
    queryFn: () =>
      listApprovals(
        stateFilter === 'all' ? undefined : stateFilter,
        workspaceFilter || undefined,
      ),
    refetchInterval: 15_000,
  });

  const meQuery = useQuery({
    queryKey: ['me'],
    queryFn: getCurrentPrincipal,
    staleTime: 60_000,
    retry: false,
  });

  const workspacesQuery = useQuery({
    queryKey: ['workspaces'],
    queryFn: listWorkspaces,
    staleTime: 60_000,
    retry: false,
  });

  const cardsQuery = useQuery({
    queryKey: ['approval-cards'],
    queryFn: () => listApprovalCards(),
    refetchInterval: 30_000,
    retry: false,
  });

  const inboxQuery = useQuery({
    queryKey: ['operator-inbox'],
    queryFn: getOperatorInbox,
    enabled: activeTab === 'inbox',
    refetchInterval: 15_000,
    retry: false,
  });

  const cardByApprovalId = useMemo(() => {
    const map = new Map<string, ApprovalCard>();
    for (const c of cardsQuery.data?.cards ?? []) {
      map.set(c.approval_id, c);
    }
    return map;
  }, [cardsQuery.data]);

  const decide = useMutation({
    mutationFn: ({
      approval,
      decision,
      reason,
      optionId,
      confirmText,
    }: {
      approval: Approval;
      decision: 'approve' | 'deny';
      reason: string;
      optionId?: string;
      confirmText?: string;
    }) => {
      const opts = {
        ...(optionId ? { optionId } : {}),
        ...(approval.command_hash ? { commandHash: approval.command_hash } : {}),
        ...(approval.nonce ? { nonce: approval.nonce } : {}),
        ...(confirmText ? { confirmText } : {}),
      };
      return decideApproval(
        approval.id,
        decision,
        reason,
        Object.keys(opts).length > 0 ? opts : undefined,
      );
    },
    onSuccess: (_res, vars) => {
      setConfirmApprove(null);
      setConfirmDeny(null);
      setRecentClosed((prev) =>
        [{ id: vars.approval.id, decision: vars.decision }, ...prev.filter((x) => x.id !== vars.approval.id)].slice(0, 8),
      );
      emitToast(`Approval ${vars.approval.id} ${vars.decision}d`, 'success');
      void qc.invalidateQueries({ queryKey: ['approvals'] });
      void qc.invalidateQueries({ queryKey: ['attention'] });
      void qc.invalidateQueries({ queryKey: ['approval-cards'] });
    },
    onError: (err: unknown) => {
      setConfirmApprove(null);
      setConfirmDeny(null);
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const allItems: Approval[] = useMemo(() => {
    const rawItems = data?.items ?? [];
    return rawItems.map((item) => normalizeApproval(item as unknown as Record<string, unknown>));
  }, [data]);

  const taskCounts = useMemo(() => {
    const m = new Map<string, number>();
    for (const a of allItems) {
      if (!a.task_id) continue;
      m.set(a.task_id, (m.get(a.task_id) ?? 0) + 1);
    }
    return m;
  }, [allItems]);

  const fatiguedTasks = useMemo(
    () => Array.from(taskCounts.entries()).filter(([, count]) => count > FATIGUE_THRESHOLD),
    [taskCounts],
  );

  const items: Approval[] = useMemo(() => {
    const needle = searchText.trim().toLowerCase();
    return allItems.filter((a) => {
      if (riskFilter !== 'all' && a.risk_class !== riskFilter) return false;
      if (!needle) return true;
      return [a.id, a.action, a.run_id ?? '', a.task_id ?? '', a.principal_id, a.workspace_id]
        .join(' ')
        .toLowerCase()
        .includes(needle);
    });
  }, [allItems, riskFilter, searchText]);

  const workspaces = useMemo(() => {
    const ids = new Set<string>();
    for (const w of workspacesQuery.data?.items ?? []) {
      if (w.id) ids.add(w.id);
    }
    for (const a of allItems) {
      if (a.workspace_id) ids.add(a.workspace_id);
    }
    return Array.from(ids).sort();
  }, [workspacesQuery.data, allItems]);

  const filterOptions: Array<{ value: ApprovalFilter; label: string }> = [
    { value: 'pending', label: t(locale, 'approvals.filter.pending') },
    { value: 'approved', label: t(locale, 'approvals.filter.approved') },
    { value: 'denied', label: t(locale, 'approvals.filter.denied') },
    { value: 'expired', label: t(locale, 'approvals.filter.expired') },
    { value: 'all', label: t(locale, 'approvals.filter.all') },
  ];

  const switchTab = (tab: ActiveTab) => {
    const next = new URLSearchParams(searchParams);
    if (tab === 'policies' || tab === 'inbox') next.set('tab', tab);
    else next.delete('tab');
    setSearchParams(next, { replace: true });
  };

  const copyHash = async (id: string, hash: string) => {
    try {
      await navigator.clipboard.writeText(hash);
      setCopiedId(id);
      setTimeout(() => setCopiedId((cur) => (cur === id ? null : cur)), 1500);
    } catch {
      emitToast(hash, 'default');
    }
  };

  const headerBar = (
    <div className="space-y-3 mb-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h1 className="text-2xl font-semibold">
          {stateFilter === 'pending' && activeTab === 'queue'
            ? t(locale, 'approvals.title.pending')
            : t(locale, 'approvals.title.all')}
        </h1>
        <div className="flex items-center gap-1.5" role="tablist" aria-label="Approvals view">
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'queue'}
            onClick={() => switchTab('queue')}
            className={`rounded-md border px-3 py-1 text-xs transition-colors duration-150 ${
              activeTab === 'queue'
                ? 'border-primary bg-muted font-medium'
                : 'border-border text-muted-foreground hover:bg-muted/50'
            }`}
          >
            {t(locale, 'approvals.tab.queue')}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'policies'}
            onClick={() => switchTab('policies')}
            className={`rounded-md border px-3 py-1 text-xs transition-colors duration-150 ${
              activeTab === 'policies'
                ? 'border-primary bg-muted font-medium'
                : 'border-border text-muted-foreground hover:bg-muted/50'
            }`}
          >
            {t(locale, 'approvals.tab.policies')}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'inbox'}
            onClick={() => switchTab('inbox')}
            className={`rounded-md border px-3 py-1 text-xs transition-colors duration-150 ${
              activeTab === 'inbox'
                ? 'border-primary bg-muted font-medium'
                : 'border-border text-muted-foreground hover:bg-muted/50'
            }`}
          >
            Operator Inbox
          </button>
        </div>
      </div>

      {activeTab === 'queue' ? (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1.5" role="tablist" aria-label="Approval state filter">
            {filterOptions.map((opt) => (
              <button
                key={opt.value}
                type="button"
                role="tab"
                aria-selected={stateFilter === opt.value}
                onClick={() => setStateFilter(opt.value)}
                className={`rounded-md border px-2.5 py-1 text-xs transition-colors duration-150 ${
                  stateFilter === opt.value
                    ? 'border-primary bg-muted font-medium'
                    : 'border-border text-muted-foreground hover:bg-muted/50'
                }`}
              >
                {opt.label}
              </button>
            ))}
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <select
              aria-label="Filter by workspace"
              value={workspaceFilter}
              onChange={(e) => setWorkspaceFilter(e.target.value)}
              className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            >
              <option value="">{t(locale, 'approvals.filter.workspace_all')}</option>
              {workspaces.map((ws) => (
                <option key={ws} value={ws}>
                  {ws}
                </option>
              ))}
            </select>
            <select
              aria-label="Filter by risk class"
              value={riskFilter}
              onChange={(e) => setRiskFilter(e.target.value as RiskFilter)}
              className="h-8 rounded-md border border-border bg-background px-2 text-xs"
            >
              <option value="all">{t(locale, 'approvals.filter.risk_all')}</option>
              <option value="destructive">destructive</option>
              <option value="write.shared">write.shared</option>
              <option value="egress">egress</option>
              <option value="write.local">write.local</option>
            </select>
            <Input
              aria-label="Search approvals"
              value={searchText}
              onChange={(e) => setSearchText(e.target.value)}
              placeholder={t(locale, 'approvals.filter.search')}
              className="h-8 w-48 text-xs"
            />
            <Button
              size="sm"
              variant="outline"
              className="h-8 text-xs"
              disabled={isFetching}
              onClick={() => void refetch()}
            >
              {t(locale, 'approvals.action.refresh')}
            </Button>
            {dataUpdatedAt > 0 ? (
              <span className="text-xs text-muted-foreground tabular-nums">
                {new Date(dataUpdatedAt).toLocaleTimeString()}
              </span>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  );

  if (activeTab === 'policies') {
    return (
      <>
        {headerBar}
        <ApprovalAutoPoliciesPanel locale={locale} />
      </>
    );
  }

  if (activeTab === 'inbox') {
    const inboxItems = inboxQuery.data?.items ?? [];
    return (
      <>
        {headerBar}
        <div className="space-y-3" data-testid="operator-inbox-panel">
          <div className="flex items-center justify-between gap-2">
            <p className="text-xs text-muted-foreground">
              Tổng hợp các Work Item đang chờ người vận hành, chờ duyệt cổng hoặc bị chặn, và chỉ dẫn lạ mà worker đã gặp và bỏ qua ({inboxItems.length}).
            </p>
            <Button size="sm" variant="outline" onClick={() => void inboxQuery.refetch()}>
              Làm mới Inbox
            </Button>
          </div>
          {inboxQuery.isLoading ? (
            <p className="text-sm text-muted-foreground">Đang tải Operator Inbox…</p>
          ) : inboxItems.length === 0 ? (
            <EmptyState
              message="Hộp thư trống"
              hint="Không có công việc nào đang chờ phản hồi hoặc bị chặn."
            />
          ) : (
            <div className="space-y-2">
              {inboxItems.map((it) => (
                <div
                  key={`${it.kind}-${it.id}`}
                  className="flex items-center justify-between gap-3 rounded-md border border-border bg-card px-4 py-3 text-sm"
                >
                  <div className="min-w-0 space-y-1">
                    <div className="flex items-center gap-2 flex-wrap">
                      <Badge variant={it.urgency === 'high' ? 'destructive' : 'secondary'}>
                        {it.urgency}
                      </Badge>
                      <Badge variant="outline">{it.kind}</Badge>
                      <span className="font-medium truncate">{it.title}</span>
                    </div>
                    <div className="text-xs text-muted-foreground font-mono">
                      {it.id} · {it.workspace_id}
                    </div>
                  </div>
                  <Button asChild size="sm" variant="outline">
                    <Link to={it.href}>{it.action_label}</Link>
                  </Button>
                </div>
              ))}
            </div>
          )}
        </div>
      </>
    );
  }

  if (isLoading) {
    return (
      <div>
        {headerBar}
        <p className="text-muted-foreground">{t(locale, 'approvals.loading')}</p>
      </div>
    );
  }
  if (error) {
    return (
      <div>
        {headerBar}
        <QueryErrorBanner resource="approvals" error={error} />
      </div>
    );
  }

  const me = meQuery.data;
  const recentStrip =
    recentClosed.length > 0 ? (
      <div className="mb-3 flex flex-wrap gap-1.5">
        {recentClosed.map((c) => (
          <Link key={c.id} to={`/admin/approvals/${encodeURIComponent(c.id)}`}>
            <UiBlockClosedRow title={c.id} answer={c.decision} />
          </Link>
        ))}
      </div>
    ) : null;

  const fatigueBanner =
    fatiguedTasks.length > 0 ? (
      <div
        role="alert"
        className="mb-3 rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-200"
      >
        <div className="font-medium">{t(locale, 'approvals.warn.fatigue')}</div>
        <div className="mt-0.5 flex flex-wrap gap-2">
          {fatiguedTasks.map(([taskId, count]) => (
            <code key={taskId} className="tabular-nums">
              {taskId} ({count})
            </code>
          ))}
        </div>
      </div>
    ) : null;

  if (items.length === 0) {
    return (
      <div className="space-y-3">
        {headerBar}
        {recentStrip}
        {fatigueBanner}
        <EmptyState
          message={
            stateFilter === 'pending' && !workspaceFilter && riskFilter === 'all' && !searchText
              ? t(locale, 'approvals.empty.pending')
              : t(locale, 'approvals.empty.filtered')
          }
          hint={t(locale, 'approvals.empty.hint')}
        />
      </div>
    );
  }

  return (
    <>
      {headerBar}
      {recentStrip}
      {fatigueBanner}
      <SecuritySurface title={t(locale, 'approvals.surface.title')}>
        <div className="rounded-md border border-border overflow-x-auto bg-background">
          <table className="w-full text-sm">
            <thead className="bg-muted/50 text-left">
              <tr>
                <th className="px-3 py-2">{t(locale, 'approvals.col.id')}</th>
                <th className="px-3 py-2">{t(locale, 'approvals.col.workspace')}</th>
                <th className="px-3 py-2">{t(locale, 'approvals.col.risk')}</th>
                <th className="px-3 py-2">{t(locale, 'approvals.col.authority')}</th>
                <th className="px-3 py-2">{t(locale, 'approvals.col.request')}</th>
                <th className="px-3 py-2 text-right">{t(locale, 'approvals.col.decide')}</th>
              </tr>
            </thead>
            <tbody>
              {items.map((a) => {
                const payload = a.payload ?? {};
                const options = extractPermissionOptions(payload);
                const chosenOptionId = selectedOptions[a.id] || options[0]?.optionId || '';
                const chain = Array.isArray(a.authority_chain) ? a.authority_chain : [];
                const isPending = a.state === 'pending';
                const age = formatRelativeAge(a.created_at);
                const expiringSoon = isPending && isExpiringSoon(a.expires_at);
                const card = cardByApprovalId.get(a.id);

                const isSelfApproval = Boolean(
                  me?.id && (me.id === a.principal_id || chain.includes(me.id)),
                );
                const isAgentMe = me?.kind === 'agent';
                const blockedReason = isAgentMe
                  ? t(locale, 'approvals.warn.agent_principal')
                  : isSelfApproval
                    ? t(locale, 'approvals.warn.self_approval')
                    : null;

                return (
                  <tr key={a.id} className="border-t align-top hover:bg-muted/20 transition-colors duration-150">
                    <td className="px-3 py-2 space-y-1">
                      <Link
                        to={`/admin/approvals/${encodeURIComponent(a.id)}`}
                        className="block font-mono text-xs underline hover:text-primary"
                      >
                        {a.id}
                      </Link>
                      <div className="flex flex-wrap gap-1">
                        <StateBadge state={a.state} />
                        {a.action ? (
                          <Badge variant="outline" className="whitespace-nowrap max-w-full truncate">
                            {a.action}
                          </Badge>
                        ) : null}
                        {card ? (
                          <Badge
                            variant="outline"
                            className="whitespace-nowrap"
                            title={`storage: ${cardsQuery.data?.storage ?? '—'}`}
                          >
                            {t(locale, 'approvals.label.card_sync')}: {card.state}
                          </Badge>
                        ) : null}
                      </div>
                      <div className="text-xs text-muted-foreground space-y-0.5">
                        {a.run_id ? (
                          <div>
                            {t(locale, 'approvals.label.run')}:{' '}
                            <Link className="underline hover:text-foreground" to={`/admin/runs/${encodeURIComponent(a.run_id)}`}>
                              <code>{a.run_id}</code>
                            </Link>
                          </div>
                        ) : null}
                        {a.task_id ? (
                          <div>
                            {t(locale, 'approvals.label.task')}: <code>{a.task_id}</code>
                          </div>
                        ) : null}
                        <div>
                          {t(locale, 'approvals.label.created')}:{' '}
                          <span
                            className={
                              (age.level === 'high'
                                ? 'text-destructive font-medium'
                                : age.level === 'warn'
                                  ? 'text-amber-600 dark:text-amber-300 font-medium'
                                  : '') + ' tabular-nums'
                            }
                            title={formatTimestamp(a.created_at)}
                          >
                            {age.text}
                          </span>
                        </div>
                        <div className="flex flex-wrap items-center gap-1">
                          <span className="tabular-nums">
                            {t(locale, 'approvals.label.expires')}: {formatTimestamp(a.expires_at)}
                          </span>
                          {expiringSoon ? (
                            <Badge variant="destructive" className="text-xs py-0 whitespace-nowrap">
                              {t(locale, 'approvals.label.expiring_soon')}
                            </Badge>
                          ) : null}
                        </div>
                      </div>
                    </td>
                    <td className="px-3 py-2 text-xs">{a.workspace_id || '—'}</td>
                    <td className="px-3 py-2">
                      <RiskBadge risk={a.risk_class} />
                    </td>
                    <td className="px-3 py-2 text-xs space-y-1">
                      <div className="font-mono">{chain.join(' → ') || '—'}</div>
                      {a.command_hash ? (
                        <div className="flex items-center gap-1 text-xs text-muted-foreground">
                          <code title={a.command_hash}>#{a.command_hash.slice(0, 10)}</code>
                          <button
                            type="button"
                            aria-label={
                              copiedId === a.id
                                ? `${t(locale, 'approvals.action.copied')} ${t(locale, 'approvals.label.hash')} ${a.id}`
                                : `${t(locale, 'approvals.action.copy')} ${t(locale, 'approvals.label.hash')} ${a.id}`
                            }
                            className="underline hover:text-foreground"
                            onClick={() => void copyHash(a.id, a.command_hash!)}
                          >
                            {copiedId === a.id
                              ? t(locale, 'approvals.action.copied')
                              : t(locale, 'approvals.action.copy')}
                          </button>
                        </div>
                      ) : null}
                    </td>
                    <td className="px-3 py-2 max-w-sm">
                      <ApprovalPayloadCard
                        approval={a}
                        locale={locale}
                        selectedOptionId={chosenOptionId}
                        onSelectOption={(opt) =>
                          setSelectedOptions((prev) => ({ ...prev, [a.id]: opt }))
                        }
                      />
                    </td>
                    <td className="px-3 py-2 text-right">
                      {isPending ? (
                        <div className="flex flex-col items-end gap-1.5 min-w-[164px]">
                          {blockedReason ? (
                            <div className="text-xs text-destructive text-right max-w-[180px]">
                              {blockedReason}
                            </div>
                          ) : null}
                          <Input
                            aria-label={`Decision reason for ${a.id}`}
                            value={reasons[a.id] ?? ''}
                            onChange={(e) =>
                              setReasons((prev) => ({ ...prev, [a.id]: e.target.value }))
                            }
                            placeholder={t(locale, 'approvals.label.reason')}
                            className="h-7 text-xs"
                          />
                          <div className="space-x-1">
                            <Button
                              size="sm"
                              variant="default"
                              disabled={decide.isPending || Boolean(blockedReason)}
                              onClick={() => {
                                if (a.risk_class === 'destructive') {
                                  setConfirmApprove(a);
                                } else {
                                  decide.mutate({
                                    approval: a,
                                    decision: 'approve',
                                    reason: reasons[a.id]?.trim() || 'admin console approve',
                                    ...(chosenOptionId ? { optionId: chosenOptionId } : {}),
                                  });
                                }
                              }}
                            >
                              {t(locale, 'approvals.action.approve')}
                            </Button>
                            <Button
                              size="sm"
                              variant="destructive"
                              disabled={decide.isPending || Boolean(blockedReason)}
                              onClick={() => {
                                if (a.risk_class === 'destructive') {
                                  setConfirmDeny(a);
                                } else {
                                  decide.mutate({
                                    approval: a,
                                    decision: 'deny',
                                    reason: reasons[a.id]?.trim() || 'admin console deny',
                                    ...(chosenOptionId ? { optionId: chosenOptionId } : {}),
                                  });
                                }
                              }}
                            >
                              {t(locale, 'approvals.action.deny')}
                            </Button>
                          </div>
                        </div>
                      ) : (
                        <div className="text-xs text-muted-foreground space-y-0.5 text-right">
                          <div className="font-medium text-foreground">{a.decision_by || '—'}</div>
                          {a.decision_reason ? <div>{a.decision_reason}</div> : null}
                          {a.decision_at ? (
                            <div className="text-xs tabular-nums">{formatTimestamp(a.decision_at)}</div>
                          ) : null}
                        </div>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </SecuritySurface>
      <ConfirmDialog
        open={confirmApprove !== null}
        title={t(locale, 'approvals.dialog.approve_destructive.title')}
        description={
          confirmApprove
            ? `${t(locale, 'approvals.dialog.approve_destructive.desc')} (${confirmApprove.id}${confirmApprove.command_hash ? ` · #${confirmApprove.command_hash.slice(0, 10)}` : ''})`
            : ''
        }
        confirmLabel={t(locale, 'approvals.action.confirm_approve')}
        cancelLabel={t(locale, 'approvals.action.cancel')}
        destructive
        requireConfirmText={confirmApprove ? `APPROVE ${confirmApprove.id}` : undefined}
        onCancel={() => setConfirmApprove(null)}
        onConfirm={(typedText) => {
          if (!confirmApprove) return;
          const opt = selectedOptions[confirmApprove.id];
          decide.mutate({
            approval: confirmApprove,
            decision: 'approve',
            reason: reasons[confirmApprove.id]?.trim() || 'admin console approve',
            ...(opt ? { optionId: opt } : {}),
            ...(typedText ? { confirmText: typedText } : {}),
          });
        }}
      />
      <ConfirmDialog
        open={confirmDeny !== null}
        title={t(locale, 'approvals.dialog.deny_destructive.title')}
        description={
          confirmDeny
            ? `${t(locale, 'approvals.dialog.deny_destructive.desc')} (${confirmDeny.id})`
            : ''
        }
        confirmLabel={t(locale, 'approvals.action.confirm_deny')}
        cancelLabel={t(locale, 'approvals.action.cancel')}
        destructive
        onCancel={() => setConfirmDeny(null)}
        onConfirm={() => {
          if (!confirmDeny) return;
          const opt = selectedOptions[confirmDeny.id];
          decide.mutate({
            approval: confirmDeny,
            decision: 'deny',
            reason: reasons[confirmDeny.id]?.trim() || 'admin console deny',
            ...(opt ? { optionId: opt } : {}),
          });
        }}
      />
    </>
  );
}
