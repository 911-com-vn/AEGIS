import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  archiveWorkspace,
  getWorkspaceSpendLimits,
  listWorkspaceLeases,
  unarchiveWorkspace,
  updateWorkspace,
  updateWorkspaceSpendLimits,
} from '~/api/workspaces';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { useFocusTrap } from '~/hooks/useFocusTrap';
import { WorkspaceMembersTeamsPanel } from '~/components/WorkspaceMembersTeamsPanel';
import { WorkspaceInvitesPanel } from '~/components/WorkspaceInvitesPanel';
import { emitToast } from '~/components/ToastHost';
import { t, type Locale } from '~/i18n/messages';
import type { LLMMode, Workspace } from '~/api/types';

export function WorkspaceDetailDrawer({
  workspace,
  datasources,
  locale,
  onClose,
}: {
  workspace: Workspace | null;
  datasources: string[];
  locale: Locale;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [displayName, setDisplayName] = useState('');
  const [datasourceId, setDatasourceId] = useState('pg-main');
  const [llmMode, setLlmMode] = useState<LLMMode>('hybrid');
  const [description, setDescription] = useState('');
  const [sharedLimit, setSharedLimit] = useState('');
  const [defaultLimit, setDefaultLimit] = useState('');
  const [period, setPeriod] = useState<'month' | 'week'>('month');
  const [confirmArchive, setConfirmArchive] = useState(false);

  const wsId = workspace?.id ?? '';

  useEffect(() => {
    if (!workspace) return;
    setDisplayName(workspace.display_name);
    setDatasourceId(workspace.datasource_id || 'pg-main');
    setLlmMode(workspace.llm_mode || 'hybrid');
    setDescription(workspace.description || '');
  }, [workspace]);

  const spendQuery = useQuery({
    queryKey: ['ws-spend-limits', wsId],
    queryFn: () => getWorkspaceSpendLimits(wsId),
    enabled: Boolean(wsId),
    retry: false,
  });

  useEffect(() => {
    if (!spendQuery.data) return;
    setSharedLimit(spendQuery.data.shared_limit_usd != null ? String(spendQuery.data.shared_limit_usd) : '');
    setDefaultLimit(spendQuery.data.default_limit_usd != null ? String(spendQuery.data.default_limit_usd) : '');
    const rawPeriod = spendQuery.data.period;
    setPeriod(rawPeriod === 'week' || rawPeriod === 'weekly' ? 'week' : 'month');
  }, [spendQuery.data]);

  const leasesQuery = useQuery({
    queryKey: ['ws-leases', wsId],
    queryFn: () => listWorkspaceLeases(wsId),
    enabled: Boolean(wsId),
    retry: false,
  });

  const save = useMutation({
    mutationFn: () =>
      updateWorkspace(wsId, {
        display_name: displayName.trim(),
        datasource_id: datasourceId.trim(),
        llm_mode: llmMode,
        description: description.trim(),
      }),
    onSuccess: () => {
      emitToast(`Updated workspace ${wsId}`, 'success');
      void qc.invalidateQueries({ queryKey: ['workspaces'] });
    },
    onError: (err: unknown) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const archiveMut = useMutation({
    mutationFn: () => (workspace?.archived ? unarchiveWorkspace(wsId) : archiveWorkspace(wsId)),
    onSuccess: (res) => {
      setConfirmArchive(false);
      emitToast(`${res.id} ${res.archived ? 'archived' : 'restored'}`, 'success');
      void qc.invalidateQueries({ queryKey: ['workspaces'] });
    },
    onError: (err: unknown) => {
      setConfirmArchive(false);
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const saveSpend = useMutation({
    mutationFn: () =>
      updateWorkspaceSpendLimits(wsId, {
        shared_limit_usd: sharedLimit.trim() === '' ? 0 : Number(sharedLimit),
        default_limit_usd: defaultLimit.trim() === '' ? 0 : Number(defaultLimit),
        period,
      }),
    onSuccess: () => {
      emitToast(`Saved spend limits for ${wsId}`, 'success');
      void qc.invalidateQueries({ queryKey: ['ws-spend-limits', wsId] });
    },
    onError: (err: unknown) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const trapRef = useFocusTrap<HTMLDivElement>(Boolean(workspace), onClose);

  if (!workspace) return null;

  const leases = leasesQuery.data?.items ?? [];

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label={`Workspace ${workspace.id}`}
      className="fixed inset-0 z-40 bg-black/40 flex justify-end"
      onClick={onClose}
    >
      <div
        ref={trapRef}
        tabIndex={-1}
        className="w-full max-w-xl h-full overflow-y-auto bg-card text-card-foreground border-l border-border p-5 space-y-5 shadow-xl focus:outline-none"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-start justify-between gap-2">
          <div>
            <h2 className="text-lg font-semibold flex flex-wrap items-center gap-2">
              <code className="font-mono">{workspace.id}</code>
              {workspace.archived ? <Badge variant="destructive">archived</Badge> : null}
            </h2>
            <p className="text-xs text-muted-foreground">{workspace.display_name}</p>
          </div>
          <Button size="sm" variant="ghost" onClick={onClose}>
            {t(locale, 'workspaces.action.close')}
          </Button>
        </div>

        <div className="flex flex-wrap gap-3 text-xs">
          <Link className="underline text-primary" to={`/admin/workspaces/${encodeURIComponent(workspace.id)}/apps`}>
            {t(locale, 'workspaces.action.apps')}
          </Link>
          <Link className="underline text-muted-foreground hover:text-foreground" to="/admin/approvals">
            Approvals
          </Link>
          <Link className="underline text-muted-foreground hover:text-foreground" to="/admin/runs">
            Runs
          </Link>
          <Link className="underline text-muted-foreground hover:text-foreground" to="/admin/principals">
            Principals
          </Link>
          <Link className="underline text-muted-foreground hover:text-foreground" to="/admin/audit">
            Audit
          </Link>
        </div>

        <section className="space-y-2.5 rounded-md border border-border p-3 text-xs">
          <label className="block space-y-1">
            <span className="text-muted-foreground">Display name</span>
            <Input value={displayName} onChange={(e) => setDisplayName(e.target.value)} className="h-8 text-xs" />
          </label>
          <label className="block space-y-1">
            <span className="text-muted-foreground">DataSource</span>
            <Input
              list="aegis-ws-drawer-ds"
              value={datasourceId}
              onChange={(e) => setDatasourceId(e.target.value)}
              className="h-8 font-mono text-xs"
            />
            <datalist id="aegis-ws-drawer-ds">
              {datasources.map((d) => (
                <option key={d} value={d} />
              ))}
            </datalist>
          </label>
          <label className="block space-y-1">
            <span className="text-muted-foreground">LLM mode (§0.5)</span>
            <select
              aria-label="Edit LLM mode"
              value={llmMode}
              onChange={(e) => setLlmMode(e.target.value as LLMMode)}
              className="h-8 w-full rounded-md border border-border bg-background px-2 text-xs"
            >
              <option value="sovereign">sovereign</option>
              <option value="hybrid">hybrid</option>
              <option value="cloud">cloud</option>
            </select>
          </label>
          <label className="block space-y-1">
            <span className="text-muted-foreground">Description</span>
            <Input value={description} onChange={(e) => setDescription(e.target.value)} className="h-8 text-xs" />
          </label>
          <div className="flex justify-between pt-1">
            <Button
              size="sm"
              variant={workspace.archived ? 'outline' : 'destructive'}
              disabled={archiveMut.isPending}
              onClick={() => {
                if (workspace.archived) archiveMut.mutate();
                else setConfirmArchive(true);
              }}
            >
              {workspace.archived ? t(locale, 'workspaces.action.unarchive') : t(locale, 'workspaces.action.archive')}
            </Button>
            <Button size="sm" disabled={save.isPending || !displayName.trim()} onClick={() => save.mutate()}>
              {t(locale, 'workspaces.action.save')}
            </Button>
          </div>
        </section>

        <section className="space-y-2 rounded-md border border-border p-3 text-xs">
          <h3 className="text-sm font-medium">{t(locale, 'workspaces.drawer.spend_limits')}</h3>
          {spendQuery.error ? (
            <p className="text-muted-foreground">Spend limits unavailable (F20 store not wired).</p>
          ) : (
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
              <label className="space-y-0.5">
                <span className="text-muted-foreground">Shared limit (USD)</span>
                <Input
                  aria-label="Shared limit USD"
                  value={sharedLimit}
                  onChange={(e) => setSharedLimit(e.target.value)}
                  placeholder="100"
                  className="h-8 text-xs"
                />
              </label>
              <label className="space-y-0.5">
                <span className="text-muted-foreground">Default/member (USD)</span>
                <Input
                  aria-label="Default limit USD"
                  value={defaultLimit}
                  onChange={(e) => setDefaultLimit(e.target.value)}
                  placeholder="25"
                  className="h-8 text-xs"
                />
              </label>
              <label className="space-y-0.5">
                <span className="text-muted-foreground">Period</span>
                <select
                  aria-label="Spend limit period"
                  value={period}
                  onChange={(e) => setPeriod(e.target.value === 'week' ? 'week' : 'month')}
                  className="h-8 w-full rounded-md border border-border bg-background px-2 text-xs"
                >
                  <option value="month">month</option>
                  <option value="week">week</option>
                </select>
              </label>
            </div>
          )}
          {!spendQuery.error ? (
            <Button size="sm" variant="outline" disabled={saveSpend.isPending} onClick={() => saveSpend.mutate()}>
              Save spend limits
            </Button>
          ) : null}
        </section>

        <section className="space-y-2 rounded-md border border-border p-3 text-xs">
          <div className="flex items-center justify-between">
            <h3 className="text-sm font-medium">{t(locale, 'workspaces.drawer.leases')}</h3>
            <Badge variant="outline">{leasesQuery.data?.source ?? '—'}</Badge>
          </div>
          {leases.length === 0 ? (
            <p className="text-muted-foreground">{t(locale, 'workspaces.drawer.leases_empty')}</p>
          ) : (
            <div className="space-y-1">
              {leases.map((l) => (
                <div key={`${l.resource}-${l.holder}`} className="border rounded p-1.5 flex justify-between">
                  <code className="font-mono">{l.resource}</code>
                  <span className="text-muted-foreground">{l.holder}</span>
                </div>
              ))}
            </div>
          )}
        </section>

        <WorkspaceMembersTeamsPanel workspaceId={workspace.id} />

        <WorkspaceInvitesPanel workspaceId={workspace.id} />

        <div className="text-xs">
          <Link to="/admin/org" className="underline text-primary">
            Mở Sơ đồ Tổ chức (Org Chart) →
          </Link>
        </div>

        <ConfirmDialog
          open={confirmArchive}
          title={t(locale, 'workspaces.dialog.archive.title')}
          description={`${t(locale, 'workspaces.dialog.archive.desc')} (${workspace.id})`}
          confirmLabel={t(locale, 'workspaces.action.archive')}
          cancelLabel={t(locale, 'workspaces.action.cancel')}
          destructive
          onCancel={() => setConfirmArchive(false)}
          onConfirm={() => archiveMut.mutate()}
        />
      </div>
    </div>
  );
}
