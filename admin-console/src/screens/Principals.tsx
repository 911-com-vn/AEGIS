import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  grantFlag,
  listPrincipals,
  revokeFlag,
  suspendPrincipal,
  unsuspendPrincipal,
} from '~/api/principals';
import { getCurrentPrincipal } from '~/api/approvals';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { EmptyState } from '~/components/EmptyState';
import { PaginationBar } from '~/components/PaginationBar';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { CreatePrincipalModal } from '~/components/CreatePrincipalModal';
import { PrincipalDetailDrawer } from '~/components/PrincipalDetailDrawer';
import { AccountSwitchCheckPanel } from '~/components/AccountSwitchCheckPanel';
import { AuthzRulesPanel } from '~/components/AuthzRulesPanel';
import { ServiceAccountsPanel } from '~/components/ServiceAccountsPanel';
import { emitToast } from '~/components/ToastHost';
import { describeFlag, FLAG_CATALOG, getFlagWarning, isHighRiskFlag } from '~/lib/flag_catalog';
import { useFocusTrap } from '~/hooks/useFocusTrap';
import { useLocale } from '~/hooks/useLocale';
import { t } from '~/i18n/messages';
import type { Principal } from '~/api/types';

type KindFilter = 'all' | 'human' | 'agent' | 'active' | 'suspended';

export default function Principals() {
  const locale = useLocale();
  const qc = useQueryClient();
  const [filter, setFilter] = useState<KindFilter>('all');
  const [workspaceFilter, setWorkspaceFilter] = useState('');
  const [searchText, setSearchText] = useState('');
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [flagInput, setFlagInput] = useState<Record<string, string>>({});
  const [createOpen, setCreateOpen] = useState(false);
  const [detailId, setDetailId] = useState<string | null>(null);
  const [suspendTarget, setSuspendTarget] = useState<Principal | null>(null);
  const [suspendReason, setSuspendReason] = useState('');
  const [unsuspendTarget, setUnsuspendTarget] = useState<Principal | null>(null);
  const [revokeTarget, setRevokeTarget] = useState<{ id: string; flag: string } | null>(null);
  const suspendTrapRef = useFocusTrap<HTMLDivElement>(Boolean(suspendTarget), () => {
    setSuspendTarget(null);
    setSuspendReason('');
  });

  const { data, isLoading, isFetching, error, dataUpdatedAt, refetch } = useQuery({
    queryKey: ['principals'],
    queryFn: listPrincipals,
  });

  const meQuery = useQuery({
    queryKey: ['me'],
    queryFn: getCurrentPrincipal,
    staleTime: 60_000,
    retry: false,
  });

  const suspend = useMutation({
    mutationFn: ({ id, reason }: { id: string; reason: string }) => suspendPrincipal(id, reason),
    onSuccess: (res) => {
      setSuspendTarget(null);
      setSuspendReason('');
      emitToast(`Suspended ${res.id}`, 'success');
      void qc.invalidateQueries({ queryKey: ['principals'] });
    },
    onError: (err: unknown) => {
      setSuspendTarget(null);
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const unsuspend = useMutation({
    mutationFn: (id: string) => unsuspendPrincipal(id, 'admin console unsuspend'),
    onSuccess: (res) => {
      setUnsuspendTarget(null);
      emitToast(`Unsuspended ${res.id}`, 'success');
      void qc.invalidateQueries({ queryKey: ['principals'] });
    },
    onError: (err: unknown) => {
      setUnsuspendTarget(null);
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const grant = useMutation({
    mutationFn: ({ id, flag }: { id: string; flag: string }) => grantFlag(id, flag),
    onSuccess: (_res, vars) => {
      setFlagInput((s) => ({ ...s, [vars.id]: '' }));
      emitToast(`Granted ${vars.flag} to ${vars.id}`, 'success');
      void qc.invalidateQueries({ queryKey: ['principals'] });
    },
    onError: (err: unknown) => {
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const revoke = useMutation({
    mutationFn: ({ id, flag, confirmSelf }: { id: string; flag: string; confirmSelf?: boolean }) =>
      revokeFlag(id, flag, confirmSelf),
    onSuccess: (_res, vars) => {
      setRevokeTarget(null);
      emitToast(`Revoked ${vars.flag} from ${vars.id}`, 'success');
      void qc.invalidateQueries({ queryKey: ['principals'] });
    },
    onError: (err: unknown) => {
      setRevokeTarget(null);
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const allItems = data?.items ?? [];
  const workspaces = useMemo(() => {
    const s = new Set<string>();
    for (const p of allItems) {
      for (const ws of p.workspaces ?? []) {
        if (ws) s.add(ws);
      }
    }
    return Array.from(s).sort();
  }, [allItems]);

  const counts = useMemo(() => {
    return {
      all: allItems.length,
      human: allItems.filter((p) => p.kind === 'human').length,
      agent: allItems.filter((p) => p.kind === 'agent').length,
      active: allItems.filter((p) => !p.suspended).length,
      suspended: allItems.filter((p) => p.suspended).length,
    };
  }, [allItems]);

  const items = useMemo(() => {
    const needle = searchText.trim().toLowerCase();
    return allItems.filter((p) => {
      if (filter === 'human' && p.kind !== 'human') return false;
      if (filter === 'agent' && p.kind !== 'agent') return false;
      if (filter === 'active' && p.suspended) return false;
      if (filter === 'suspended' && !p.suspended) return false;
      if (workspaceFilter && !(p.workspaces ?? []).includes(workspaceFilter)) return false;
      if (!needle) return true;
      return [p.id, p.display_name, p.email ?? '', p.dept_id ?? '', (p.workspaces ?? []).join(' ')]
        .join(' ')
        .toLowerCase()
        .includes(needle);
    });
  }, [allItems, filter, workspaceFilter, searchText]);

  useEffect(() => {
    setPage(1);
  }, [filter, workspaceFilter, searchText, pageSize]);

  const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
  const safePage = Math.min(page, totalPages);
  const pageStart = (safePage - 1) * pageSize;
  const pagedItems = items.slice(pageStart, pageStart + pageSize);

  const detailPrincipal = detailId ? allItems.find((p) => p.id === detailId) ?? null : null;
  const meId = meQuery.data?.id ?? '';

  const filterTabs: Array<{ value: KindFilter; label: string; count: number }> = [
    { value: 'all', label: t(locale, 'principals.filter.all'), count: counts.all },
    { value: 'human', label: t(locale, 'principals.filter.human'), count: counts.human },
    { value: 'agent', label: t(locale, 'principals.filter.agent'), count: counts.agent },
    { value: 'active', label: t(locale, 'principals.filter.active'), count: counts.active },
    { value: 'suspended', label: t(locale, 'principals.filter.suspended'), count: counts.suspended },
  ];

  if (isLoading) return <p className="text-muted-foreground">{t(locale, 'principals.loading')}</p>;
  if (error) return <QueryErrorBanner resource="principals" error={error} />;

  return (
    <div className="w-full space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2.5 flex-wrap">
          <h1 className="font-mono text-2xl font-semibold tracking-tight">{t(locale, 'principals.title')}</h1>
          <Badge variant="outline" className="tabular-nums whitespace-nowrap">{counts.all}</Badge>
          {data?.storage ? <Badge variant="outline" className="whitespace-nowrap">{data.storage}</Badge> : null}
          {dataUpdatedAt > 0 ? (
            <span className="text-xs text-muted-foreground tabular-nums">
              {new Date(dataUpdatedAt).toLocaleTimeString()}
            </span>
          ) : null}
        </div>
        <div className="flex items-center gap-2">
          <Button
            size="sm"
            variant="outline"
            disabled={isFetching}
            onClick={() => void refetch()}
          >
            {t(locale, 'principals.action.refresh')}
          </Button>
          <Button size="sm" onClick={() => setCreateOpen(true)}>
            {t(locale, 'principals.new')}
          </Button>
        </div>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-card p-3">
        <div className="flex flex-wrap items-center gap-1 rounded-lg border border-border bg-muted/60 p-1" role="tablist" aria-label="Principal filter">
          {filterTabs.map((tab) => (
            <button
              key={tab.value}
              type="button"
              role="tab"
              aria-selected={filter === tab.value}
              onClick={() => setFilter(tab.value)}
              className={`rounded-md px-2.5 py-1 text-xs transition-colors whitespace-nowrap tabular-nums ${
                filter === tab.value
                  ? 'bg-background font-medium text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              {tab.label} ({tab.count})
            </button>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <select
            aria-label="Filter by workspace"
            value={workspaceFilter}
            onChange={(e) => setWorkspaceFilter(e.target.value)}
            className="h-8 rounded-md border border-border bg-background px-2 text-xs"
          >
            <option value="">{t(locale, 'principals.filter.workspace_all')}</option>
            {workspaces.map((ws) => (
              <option key={ws} value={ws}>
                {ws}
              </option>
            ))}
          </select>
          <Input
            aria-label="Search principals"
            value={searchText}
            onChange={(e) => setSearchText(e.target.value)}
            placeholder={t(locale, 'principals.filter.search')}
            className="h-8 w-56 text-xs"
          />
        </div>
      </div>

      <datalist id="aegis-flag-catalog">
        {FLAG_CATALOG.map((f) => (
          <option key={f.flag} value={f.flag}>
            {f.label[locale]}
          </option>
        ))}
      </datalist>

      {items.length === 0 ? (
        <EmptyState
          message={
            allItems.length === 0
              ? t(locale, 'principals.empty')
              : t(locale, 'principals.empty_filtered')
          }
          hint={t(locale, 'principals.empty_hint')}
        />
      ) : (
        <div className="rounded-lg border border-border overflow-x-auto bg-card">
          <table className="w-full text-sm border-collapse">
            <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
              <tr>
                <th scope="col" className="px-3 py-2.5 font-medium">{t(locale, 'principals.col.id')}</th>
                <th scope="col" className="px-3 py-2.5 font-medium">{t(locale, 'principals.col.kind')}</th>
                <th scope="col" className="px-3 py-2.5 font-medium">{t(locale, 'principals.col.name')}</th>
                <th scope="col" className="px-3 py-2.5 font-medium">{t(locale, 'principals.col.scope')}</th>
                <th scope="col" className="px-3 py-2.5 font-medium">{t(locale, 'principals.col.flags')}</th>
                <th scope="col" className="px-3 py-2.5 font-medium text-right">{t(locale, 'principals.col.actions')}</th>
              </tr>
            </thead>
            <tbody>
              {pagedItems.map((p) => {
                const rawFlag = flagInput[p.id] ?? '';
                const flagWarn = rawFlag ? getFlagWarning(rawFlag, locale) : null;
                const isSelf = Boolean(meId && meId === p.id);
                return (
                  <tr key={p.id} className="border-t border-border/45 align-top hover:bg-accent/50 transition-colors duration-150">
                    <td className="px-3 py-2 space-y-1">
                      <button
                        type="button"
                        className="font-mono text-xs underline hover:text-primary"
                        onClick={() => setDetailId(p.id)}
                      >
                        {p.id}
                      </button>
                      {p.suspended ? (
                        <div>
                          <Badge variant="destructive" title={p.suspended_reason || undefined}>
                            suspended
                          </Badge>
                        </div>
                      ) : null}
                    </td>
                    <td className="px-3 py-2">
                      <Badge variant={p.kind === 'agent' ? 'warning' : 'secondary'}>{p.kind}</Badge>
                    </td>
                    <td className="px-3 py-2 text-xs">
                      <div className="font-medium">{p.display_name || '—'}</div>
                      {p.email ? <div className="text-muted-foreground">{p.email}</div> : null}
                    </td>
                    <td className="px-3 py-2 text-xs space-y-1">
                      <div className="flex flex-wrap gap-1">
                        {(p.workspaces ?? []).length === 0 ? (
                          <span className="text-muted-foreground">—</span>
                        ) : (
                          (p.workspaces ?? []).map((ws) => (
                            <Badge key={ws} variant="outline" className="font-mono text-xs whitespace-nowrap">
                              {ws}
                            </Badge>
                          ))
                        )}
                      </div>
                      {p.dept_id ? <div className="text-muted-foreground">{p.dept_id}</div> : null}
                    </td>
                    <td className="px-3 py-2">
                      <div className="flex flex-wrap gap-1">
                        {p.flags.map((f) => (
                          <span key={f} className="inline-flex items-center gap-1">
                            <Badge
                              variant={isHighRiskFlag(f) ? 'warning' : 'secondary'}
                              title={describeFlag(f, locale) ?? undefined}
                            >
                              {f}
                            </Badge>
                            <button
                              type="button"
                              aria-label={`Revoke ${f} from ${p.id}`}
                              className="text-xs text-muted-foreground hover:text-destructive"
                              onClick={() => setRevokeTarget({ id: p.id, flag: f })}
                            >
                              ✕
                            </button>
                          </span>
                        ))}
                      </div>
                    </td>
                    <td className="px-3 py-2 text-right space-y-1.5 min-w-[260px]">
                      <div className="flex justify-end items-center gap-1">
                        <Input
                          list="aegis-flag-catalog"
                          aria-label={`New flag for ${p.id}`}
                          className="h-7 w-40 font-mono text-xs"
                          placeholder="new-flag"
                          value={rawFlag}
                          onChange={(e) => setFlagInput((s) => ({ ...s, [p.id]: e.target.value }))}
                        />
                        <Button
                          size="sm"
                          variant="outline"
                          disabled={!rawFlag.trim() || grant.isPending}
                          onClick={() => grant.mutate({ id: p.id, flag: rawFlag.trim() })}
                        >
                          {t(locale, 'principals.action.grant')}
                        </Button>
                        <Button size="sm" variant="ghost" onClick={() => setDetailId(p.id)}>
                          {t(locale, 'principals.action.details')}
                        </Button>
                      </div>
                      {flagWarn ? (
                        <div className="text-xs text-amber-600 dark:text-amber-300 text-right">
                          {flagWarn}
                        </div>
                      ) : null}
                      <div className="flex justify-end">
                        {p.suspended ? (
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={unsuspend.isPending}
                            onClick={() => setUnsuspendTarget(p)}
                          >
                            {t(locale, 'principals.action.unsuspend')}
                          </Button>
                        ) : (
                          <Button
                            size="sm"
                            variant="destructive"
                            disabled={isSelf || suspend.isPending}
                            title={isSelf ? t(locale, 'principals.warn.self_suspend') : undefined}
                            onClick={() => {
                              setSuspendReason('');
                              setSuspendTarget(p);
                            }}
                          >
                            {t(locale, 'principals.action.suspend')}
                          </Button>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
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

      <ServiceAccountsPanel />

      <AuthzRulesPanel />

      <AccountSwitchCheckPanel locale={locale} />

      <CreatePrincipalModal
        open={createOpen}
        locale={locale}
        onClose={() => setCreateOpen(false)}
      />

      <PrincipalDetailDrawer
        principal={detailPrincipal}
        locale={locale}
        onClose={() => setDetailId(null)}
      />

      {suspendTarget ? (
        <div
          className="fixed inset-0 z-50 bg-black/50 backdrop-blur-sm flex items-center justify-center p-4"
          onClick={() => {
            setSuspendTarget(null);
            setSuspendReason('');
          }}
        >
          <div
            ref={suspendTrapRef}
            role="alertdialog"
            aria-modal="true"
            aria-labelledby="suspend-principal-title"
            tabIndex={-1}
            className="w-full max-w-md rounded-xl border border-border bg-card text-card-foreground p-5 shadow-lg space-y-3"
            onClick={(e) => e.stopPropagation()}
          >
            <h2 id="suspend-principal-title" className="text-base font-semibold">
              {t(locale, 'principals.dialog.suspend.title')}
            </h2>
            <p className="text-sm text-muted-foreground">
              {t(locale, 'principals.dialog.suspend.desc')} (<code className="font-mono">{suspendTarget.id}</code>)
            </p>
            <div className="space-y-1.5">
              <Label htmlFor="suspend-reason" className="text-xs">
                {locale === 'vi' ? 'Lý do tạm khóa' : 'Suspend reason'}
              </Label>
              <Input
                id="suspend-reason"
                value={suspendReason}
                onChange={(e) => setSuspendReason(e.target.value)}
                onKeyDown={(e) => {
                  if (e.nativeEvent.isComposing || e.keyCode === 229) return;
                  if (e.key === 'Enter' && suspendReason.trim() && !suspend.isPending) {
                    e.preventDefault();
                    suspend.mutate({ id: suspendTarget.id, reason: suspendReason.trim() });
                  }
                }}
                placeholder={locale === 'vi' ? 'Nhập lý do tạm khóa (bắt buộc)…' : 'Reason (required)'}
                className="text-xs"
              />
            </div>
            <div className="flex justify-end gap-2 pt-1">
              <Button
                size="sm"
                variant="ghost"
                onClick={() => {
                  setSuspendTarget(null);
                  setSuspendReason('');
                }}
              >
                {t(locale, 'principals.action.cancel')}
              </Button>
              <Button
                size="sm"
                variant="destructive"
                disabled={!suspendReason.trim() || suspend.isPending}
                onClick={() => suspend.mutate({ id: suspendTarget.id, reason: suspendReason.trim() })}
              >
                {t(locale, 'principals.action.suspend')}
              </Button>
            </div>
          </div>
        </div>
      ) : null}

      <ConfirmDialog
        open={unsuspendTarget !== null}
        title={t(locale, 'principals.dialog.unsuspend.title')}
        description={
          unsuspendTarget
            ? `${t(locale, 'principals.dialog.unsuspend.desc')} (${unsuspendTarget.id})`
            : ''
        }
        confirmLabel={t(locale, 'principals.action.unsuspend')}
        cancelLabel={t(locale, 'principals.action.cancel')}
        onCancel={() => setUnsuspendTarget(null)}
        onConfirm={() => {
          if (unsuspendTarget) unsuspend.mutate(unsuspendTarget.id);
        }}
      />

      <ConfirmDialog
        open={revokeTarget !== null}
        title={t(locale, 'principals.dialog.revoke_flag.title')}
        description={
          revokeTarget
            ? `${t(locale, 'principals.dialog.revoke_flag.desc')} (${revokeTarget.flag} ← ${revokeTarget.id})`
            : ''
        }
        confirmLabel={t(locale, 'principals.action.revoke')}
        cancelLabel={t(locale, 'principals.action.cancel')}
        destructive
        requireConfirmText={
          revokeTarget && meId && revokeTarget.id === meId && revokeTarget.flag === 'agent.admin.console'
            ? 'REVOKE ADMIN'
            : undefined
        }
        onCancel={() => setRevokeTarget(null)}
        onConfirm={() => {
          if (!revokeTarget) return;
          const confirmSelf = Boolean(
            meId && revokeTarget.id === meId && revokeTarget.flag === 'agent.admin.console',
          );
          revoke.mutate({ id: revokeTarget.id, flag: revokeTarget.flag, confirmSelf });
        }}
      />
    </div>
  );
}
