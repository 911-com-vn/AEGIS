import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery } from '@tanstack/react-query';
import {
  getAgentNotificationLevel,
  getAuthJournal,
  getDrainStatus,
  getModelPricing,
  getOpsStatus,
  getPresence,
  getRetentionPolicies,
  getSupportBundle,
  getSystemCapabilities,
  getWebhookHistory,
  runRetentionPrune,
  setAgentNotificationLevel,
  setDrainState,
  updatePresence,
  updateRetentionPolicy,
  type NotificationLevel,
  type PresenceState,
} from '~/api/system';
import { getCurrentPrincipal } from '~/api/approvals';
import { listNodes } from '~/api/nodes';
import { t, type Locale } from '~/i18n/messages';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { SettingsGroup, SettingsRow } from '~/components/SettingsGroup';
import { SecuritySurface } from '~/components/SecuritySurface';
import { ErrorReference } from '~/components/ErrorReference';
import { SetupGuidePanel } from '~/components/SetupGuidePanel';
import { AgentUsagePanel } from '~/components/AgentUsagePanel';
import { Decision2TelemetryPanel } from '~/components/Decision2TelemetryPanel';
import { ServerVaultPanel } from '~/components/ServerVaultPanel';
import { McpServersPanel } from '~/components/McpServersPanel';
import { SkillsLibraryPanel } from '~/components/SkillsLibraryPanel';
import { BranchClaimsPanel } from '~/components/BranchClaimsPanel';
import { PluginConsentPanel } from '~/components/PluginConsentPanel';
import { OpsWatchPanel } from '~/components/OpsWatchPanel';
import { MemoryReviewPanel } from '~/components/MemoryReviewPanel';
import { PolicyConfigPanel } from '~/components/PolicyConfigPanel';
import { UiBlockCard } from '~/components/UiBlockCard';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { emitToast } from '~/components/ToastHost';
import { formatUSD } from '~/lib/chart_format';
import { createDismissibleTips } from '~/lib/ui_ux_wave_b';
import { billingWordingFor } from '~/lib/wave_p_ui';
import { computeRadialBarPercent, computeRingSlices } from '~/components/charts/WaveOCharts';

const tipsStore = createDismissibleTips();

function formatBytes(bytes: number): string {
  if (bytes >= 1024 * 1024) return `${Math.round(bytes / (1024 * 1024))} MB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${bytes} B`;
}

function WiredBadge({ on }: { on: boolean }) {
  return on ? <Badge variant="success">wired</Badge> : <Badge variant="secondary">off</Badge>;
}

export default function System() {
  const capsQuery = useQuery({
    queryKey: ['system', 'capabilities'],
    queryFn: getSystemCapabilities,
    staleTime: 30_000,
  });
  const pricingQuery = useQuery({
    queryKey: ['system', 'pricing'],
    queryFn: getModelPricing,
    staleTime: 60_000,
  });
  const nodesQuery = useQuery({
    queryKey: ['nodes'],
    queryFn: listNodes,
    staleTime: 10_000,
  });
  const meQuery = useQuery({
    queryKey: ['me'],
    queryFn: getCurrentPrincipal,
    staleTime: 60_000,
    retry: false,
  });
  const drainQuery = useQuery({
    queryKey: ['system', 'drain-status'],
    queryFn: getDrainStatus,
    staleTime: 15_000,
  });
  const opsQuery = useQuery({
    queryKey: ['system', 'ops-status'],
    queryFn: getOpsStatus,
    staleTime: 15_000,
  });
  const presenceQuery = useQuery({
    queryKey: ['system', 'presence'],
    queryFn: getPresence,
    staleTime: 15_000,
    retry: false,
  });
  const retentionQuery = useQuery({
    queryKey: ['system', 'retention-policies'],
    queryFn: getRetentionPolicies,
    staleTime: 30_000,
    retry: false,
  });
  const [notifAgentId, setNotifAgentId] = useState('default');
  const notifQuery = useQuery({
    queryKey: ['agents', notifAgentId, 'notifications'],
    queryFn: () => getAgentNotificationLevel(notifAgentId),
    enabled: notifAgentId.trim() !== '',
    staleTime: 15_000,
    retry: false,
  });

  const [showAuthJournal, setShowAuthJournal] = useState(false);
  const authJournalQuery = useQuery({
    queryKey: ['system', 'auth-journal'],
    queryFn: () => getAuthJournal(50),
    enabled: showAuthJournal,
    staleTime: 15_000,
    retry: false,
  });
  const [showWebhookHistory, setShowWebhookHistory] = useState(false);
  const webhookHistoryQuery = useQuery({
    queryKey: ['system', 'webhook-history'],
    queryFn: () => getWebhookHistory(),
    enabled: showWebhookHistory,
    staleTime: 15_000,
    retry: false,
  });

  const [bundleBusy, setBundleBusy] = useState(false);
  const [policyTtlEdits, setPolicyTtlEdits] = useState<Record<string, string>>({});
  const [presenceState, setPresenceState] = useState<PresenceState>('online');
  const [drainReason, setDrainReason] = useState('');
  const [confirmDrainStart, setConfirmDrainStart] = useState(false);
  const [confirmPrune, setConfirmPrune] = useState(false);
  const [locale, setLocale] = useState<Locale>(() => {
    try {
      return window.localStorage.getItem('aegis:locale') === 'vi' ? 'vi' : 'en';
    } catch {
      return 'en';
    }
  });
  const [tipVisible, setTipVisible] = useState(() => tipsStore.isVisible('ops-tip'));

  // Sync operator presence dropdown with the live server session state.
  useEffect(() => {
    const items = presenceQuery.data?.items ?? [];
    if (items.length === 0) return;
    const myId = meQuery.data?.id;
    const mine = myId ? items.find((i) => i.operator_id === myId) : items[0];
    if (mine?.state) {
      setPresenceState(mine.state);
    }
  }, [presenceQuery.data, meQuery.data]);

  const drainMut = useMutation({
    mutationFn: ({ draining, reason }: { draining: boolean; reason?: string }) =>
      setDrainState(draining, reason),
    onSuccess: (res) => {
      setConfirmDrainStart(false);
      setDrainReason('');
      emitToast(res.draining ? 'Gateway drain started' : 'Gateway resumed', 'success');
      void drainQuery.refetch();
      void opsQuery.refetch();
    },
    onError: (e: unknown) => {
      setConfirmDrainStart(false);
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    },
  });

  function onToggleLocale(next: Locale) {
    setLocale(next);
    try {
      window.localStorage.setItem('aegis:locale', next);
      window.dispatchEvent(new Event('aegis:locale'));
    } catch {
      // ignore storage failure
    }
  }

  async function onSavePresence(nextState: PresenceState) {
    setPresenceState(nextState);
    try {
      await updatePresence({
        state: nextState,
        client_kind: 'admin-console',
      });
      emitToast(`Presence set to ${nextState}`, 'success');
      void presenceQuery.refetch();
    } catch (e) {
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    }
  }

  async function onSaveRetention(tableName: string, ttlRaw: string) {
    const ttl = Number(ttlRaw);
    if (!Number.isFinite(ttl) || ttl <= 0) {
      emitToast('TTL hours must be > 0', 'error');
      return;
    }
    try {
      await updateRetentionPolicy(tableName, ttl);
      emitToast(`Retention updated for ${tableName}`, 'success');
      void retentionQuery.refetch();
    } catch (e) {
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    }
  }

  async function onSetNotifLevel(level: NotificationLevel) {
    try {
      await setAgentNotificationLevel(notifAgentId.trim() || 'default', level);
      emitToast(`Notification level: ${level}`, 'success');
      void notifQuery.refetch();
    } catch (e) {
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    }
  }

  async function onRunRetention() {
    setConfirmPrune(false);
    try {
      const res = await runRetentionPrune();
      emitToast(`Retention prune OK: ${JSON.stringify(res.deleted)}`, 'success');
      void opsQuery.refetch();
    } catch (e) {
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    }
  }

  async function onDownloadBundle() {
    setBundleBusy(true);
    try {
      const bundle = await getSupportBundle();
      const blob = new Blob([JSON.stringify(bundle, null, 2)], { type: 'application/json' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `aegis-support-bundle-${Date.now()}.json`;
      a.click();
      URL.revokeObjectURL(url);
      emitToast(`Bundle downloaded (${blob.size} bytes, redacted).`, 'success');
    } catch (e) {
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    } finally {
      setBundleBusy(false);
    }
  }

  if (capsQuery.isLoading) return <p className="text-muted-foreground">{t(locale, 'system.loading')}</p>;
  if (capsQuery.error) return <QueryErrorBanner resource="system capabilities" error={capsQuery.error} />;

  const caps = capsQuery.data!;
  const pricing = pricingQuery.data;
  const pricingEntries = Object.entries(pricing?.models ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const activeNodeCount = (nodesQuery.data?.items ?? []).filter((n) => n.status === 'active').length;
  const isDraining = Boolean(drainQuery.data?.draining);
  const schemaCheck = opsQuery.data?.schema_check;

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between gap-4 flex-wrap">
        <h1 className="text-2xl font-semibold">{t(locale, 'system.title')}</h1>
        <div className="flex items-center gap-2 flex-wrap">
          <Button size="sm" variant="outline" disabled={bundleBusy} onClick={() => void onDownloadBundle()}>
            {bundleBusy ? t(locale, 'system.bundling') : t(locale, 'system.support_bundle')}
          </Button>
          <ErrorReference category="GATEWAY" code={`ws-restart-${caps.ws_close_restart}`} />
        </div>
      </div>

      <SetupGuidePanel caps={caps} activeNodeCount={activeNodeCount} />
      {tipVisible ? (
        <div className="max-w-[720px] rounded-lg border border-border bg-muted/30 px-3 py-2 text-xs flex items-center justify-between gap-2">
          <span>
            {billingWordingFor('quota')} · Telemetry honors DO_NOT_TRACK and support bundles scrub secrets &amp; cards.
          </span>
          <Button
            type="button"
            size="sm"
            variant="ghost"
            onClick={() => {
              tipsStore.dismiss('ops-tip');
              setTipVisible(false);
            }}
          >
            Dismiss
          </Button>
        </div>
      ) : null}

      {opsQuery.data ? (
        <UiBlockCard
          title={t(locale, 'system.ops.title')}
          detail={`drain: ${drainQuery.data?.phase ?? 'idle'} · same_secret: ${opsQuery.data.same_secret_ok ? 'ok' : 'fail'} · workflow_dag: ${opsQuery.data.workflow_dag_acyclic ? 'acyclic' : 'cycle'}${opsQuery.data.readiness?.ready !== undefined ? ` · ready: ${opsQuery.data.readiness.ready ? 'yes' : 'no'}` : ''}`}
        >
          <div className="pt-1 flex flex-wrap gap-1.5">
            {schemaCheck ? (
              <Badge variant={schemaCheck.ok ? 'success' : 'destructive'}>
                schema:{' '}
                {schemaCheck.ok
                  ? `ok (v${schemaCheck.current_version ?? '?'})`
                  : `mismatch (v${schemaCheck.current_version ?? '?'} / min v${schemaCheck.min_version ?? schemaCheck.expected_min ?? '?'})`}
              </Badge>
            ) : null}
            {opsQuery.data.ed25519_configured !== undefined ? (
              <Badge variant="outline">ed25519: {opsQuery.data.ed25519_configured ? 'on' : 'off'}</Badge>
            ) : null}
            {opsQuery.data.capacity ? (
              <Badge variant={opsQuery.data.capacity.shed_load ? 'destructive' : 'outline'}>
                capacity: {opsQuery.data.capacity.active_runs ?? 0} active · {opsQuery.data.capacity.queue_depth ?? 0} queued ({computeRadialBarPercent(opsQuery.data.capacity.cpu_percent ?? 0, 100)}% CPU)
              </Badge>
            ) : null}
            {opsQuery.data.quota_groups?.configured_accounts !== undefined ? (
              <Badge variant="outline">
                accounts: {opsQuery.data.quota_groups.configured_accounts}
              </Badge>
            ) : null}
            {opsQuery.data.quota_groups?.most_constrained ? (
              <Badge variant="secondary">
                quota: {Math.round(opsQuery.data.quota_groups.most_constrained.UsedPercent ?? 0)}%/{opsQuery.data.quota_groups.most_constrained.WindowDurationMins ?? 0}m
              </Badge>
            ) : null}
          </div>
          {schemaCheck && !schemaCheck.ok && (schemaCheck.missing_or_stale?.length ?? 0) > 0 ? (
            <p className="text-xs text-destructive pt-1">
              Missing/stale: {schemaCheck.missing_or_stale!.join(', ')}
            </p>
          ) : null}
          {opsQuery.data.table_counts ? (
            <div className="pt-1 flex flex-wrap gap-1.5">
              {computeRingSlices(
                Object.entries(opsQuery.data.table_counts).map(([label, value]) => ({ label, value })),
              ).map((slice) => (
                <Badge key={slice.label} variant="outline" title={`${Math.round(slice.ratio * 100)}%`}>
                  {slice.label}: {slice.value}
                </Badge>
              ))}
            </div>
          ) : null}
          {opsQuery.data.perf_notices && opsQuery.data.perf_notices.length > 0 ? (
            <p className="text-xs text-muted-foreground pt-1">
              Perf: {opsQuery.data.perf_notices.slice(0, 3).map((n) => n.operation).join(' · ')}
            </p>
          ) : null}
          <div className="pt-2 flex items-center gap-2 flex-wrap">
            {isDraining ? (
              <Button
                size="sm"
                variant="outline"
                disabled={drainMut.isPending}
                onClick={() => drainMut.mutate({ draining: false })}
              >
                {t(locale, 'system.ops.drain_stop')}
              </Button>
            ) : (
              <Button
                size="sm"
                variant="destructive"
                disabled={drainMut.isPending}
                onClick={() => setConfirmDrainStart(true)}
              >
                {t(locale, 'system.ops.drain_start')}
              </Button>
            )}
            <Button size="sm" variant="outline" onClick={() => setConfirmPrune(true)}>
              {t(locale, 'system.ops.prune')}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              disabled={opsQuery.isFetching || drainQuery.isFetching}
              onClick={() => {
                void opsQuery.refetch();
                void drainQuery.refetch();
              }}
            >
              {t(locale, 'system.ops.refresh')}
            </Button>
          </div>
        </UiBlockCard>
      ) : null}

      <AgentUsagePanel pricing={pricing} />
      <Decision2TelemetryPanel />
      <ServerVaultPanel />

      <SettingsGroup title={t(locale, 'system.prefs.title')}>
        <SettingsRow
          label={t(locale, 'system.prefs.language')}
          help="Switches navigation & screen copy (en / vi)"
          control={
            <div className="flex gap-1">
              {(['en', 'vi'] as const).map((lang) => (
                <Button
                  key={lang}
                  type="button"
                  size="sm"
                  variant={locale === lang ? 'default' : 'outline'}
                  onClick={() => onToggleLocale(lang)}
                >
                  {lang.toUpperCase()}
                </Button>
              ))}
            </div>
          }
        />
        <SettingsRow
          label={t(locale, 'system.prefs.presence')}
          help={`${presenceQuery.data?.items?.length ?? 0} active session(s)`}
          control={
            <select
              aria-label="Operator presence state"
              className="rounded-md border border-border bg-background px-2 py-1 text-xs"
              value={presenceState}
              onChange={(e) => void onSavePresence(e.target.value as PresenceState)}
            >
              <option value="online">online</option>
              <option value="away">away</option>
              <option value="offline">offline</option>
            </select>
          }
        />
        <SettingsRow
          label={t(locale, 'system.prefs.notif')}
          help="Postgres 0026 agent_notification_levels (all | mentions | muted)"
          control={
            <div className="flex items-center gap-1.5">
              <Input
                aria-label="Notification agent ID"
                value={notifAgentId}
                onChange={(e) => setNotifAgentId(e.target.value)}
                className="h-7 w-28 text-xs"
              />
              <select
                aria-label="Agent notification level"
                className="rounded-md border border-border bg-background px-2 py-1 text-xs"
                value={notifQuery.data?.level ?? 'all'}
                onChange={(e) => void onSetNotifLevel(e.target.value as NotificationLevel)}
              >
                <option value="all">all</option>
                <option value="mentions">mentions</option>
                <option value="muted">muted</option>
              </select>
            </div>
          }
        />
      </SettingsGroup>

      {retentionQuery.data?.items && retentionQuery.data.items.length > 0 ? (
        <SettingsGroup title={t(locale, 'system.retention.title')}>
          {retentionQuery.data.items.map((pol) => {
            const val = policyTtlEdits[pol.table_name] ?? String(pol.ttl_hours);
            return (
              <SettingsRow
                key={pol.table_name}
                label={pol.table_name}
                help={pol.updated_at ? `Updated ${new Date(pol.updated_at).toLocaleString()}` : undefined}
                control={
                  <div className="flex items-center gap-1.5">
                    <Input
                      type="number"
                      min="1"
                      aria-label={`TTL hours for ${pol.table_name}`}
                      value={val}
                      onChange={(e) =>
                        setPolicyTtlEdits((prev) => ({ ...prev, [pol.table_name]: e.target.value }))
                      }
                      className="h-7 w-20 text-xs"
                    />
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => void onSaveRetention(pol.table_name, val)}
                    >
                      Save
                    </Button>
                  </div>
                }
              />
            );
          })}
        </SettingsGroup>
      ) : null}

      <SecuritySurface title={t(locale, 'system.security.title')} className="max-w-[720px]">
        <p className="text-xs text-muted-foreground">
          Theme-isolated runtime trust boundary. Telemetry honors <code>DO_NOT_TRACK</code> and local media validation enforces hard upload caps.
        </p>
        <div className="flex flex-wrap gap-2 pt-1">
          <Badge variant={caps.telemetry_enabled ? 'warning' : 'success'}>
            telemetry: {caps.telemetry_enabled ? 'enabled' : 'disabled'}
          </Badge>
          <Badge variant="outline">max file: {formatBytes(caps.media_max_file_bytes)}</Badge>
          <Badge variant="outline">max message: {formatBytes(caps.media_max_msg_bytes)}</Badge>
          <Badge variant="outline">max files/msg: {caps.media_max_files}</Badge>
          <Badge variant="outline">tool output cap: {caps.tool_output_max.toLocaleString()} chars</Badge>
        </div>
      </SecuritySurface>

      <SettingsGroup title={t(locale, 'system.wiring.title')}>
        <SettingsRow label="Follow-up FIFO queue" help="/api/v1/runs/:id/followups" control={<WiredBadge on={caps.followup_wired} />} />
        <SettingsRow
          label="Approval cards store"
          help="/api/v1/approvals/cards"
          control={
            <div className="flex items-center gap-2">
              <WiredBadge on={caps.cards_wired} />
              <Link className="text-xs underline text-muted-foreground hover:text-foreground" to="/admin/approvals">
                {t(locale, 'system.wiring.manage')}
              </Link>
            </div>
          }
        />
        <SettingsRow
          label="Approval auto-policy"
          help="/api/v1/approvals/automation/:agentId"
          control={
            <div className="flex items-center gap-2">
              <WiredBadge on={caps.auto_policy_wired} />
              <Link className="text-xs underline text-muted-foreground hover:text-foreground" to="/admin/approvals?tab=policies">
                {t(locale, 'system.wiring.manage')}
              </Link>
            </div>
          }
        />
        <SettingsRow
          label="Per-agent MCP access"
          help="/api/v1/mcp/access/:agentId/:server"
          control={
            <div className="flex items-center gap-2">
              <WiredBadge on={caps.mcp_access_wired} />
              <Link className="text-xs underline text-muted-foreground hover:text-foreground" to="/admin/principals">
                {t(locale, 'system.wiring.manage')}
              </Link>
            </div>
          }
        />
        <SettingsRow
          label="OAuth callback relay"
          help="/api/v1/oauth/relay/:state (one-time nonce consume)"
          control={<WiredBadge on={caps.oauth_proxy_wired} />}
        />
        <SettingsRow label="Webhook call history" help="/api/v1/webhooks/history" control={<WiredBadge on={caps.webhook_hist_wired} />} />
        <SettingsRow label="Ops Postgres persistence" help="0025–0027 (notifications, bundles, auth journal, metrics, TTL prune)" control={<WiredBadge on={Boolean(caps.ops_pg_wired)} />} />
      </SettingsGroup>

      <section className="max-w-[720px] space-y-2">
        <div className="flex items-center gap-2 flex-wrap">
          <Button
            type="button"
            size="sm"
            variant={showAuthJournal ? 'default' : 'outline'}
            onClick={() => setShowAuthJournal((v) => !v)}
          >
            {t(locale, 'system.journal.title')}
          </Button>
          <Button
            type="button"
            size="sm"
            variant={showWebhookHistory ? 'default' : 'outline'}
            onClick={() => setShowWebhookHistory((v) => !v)}
          >
            {t(locale, 'system.webhooks.title')}
          </Button>
        </div>

        {showAuthJournal ? (
          <div className="rounded-xl border border-border bg-card p-3 space-y-2">
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-semibold">
                {t(locale, 'system.journal.title')} ({authJournalQuery.data?.storage ?? '—'})
              </h3>
              <Button size="sm" variant="ghost" onClick={() => void authJournalQuery.refetch()}>
                {t(locale, 'system.ops.refresh')}
              </Button>
            </div>
            {authJournalQuery.isLoading ? (
              <p className="text-xs text-muted-foreground">Loading…</p>
            ) : (authJournalQuery.data?.items ?? []).length === 0 ? (
              <p className="text-xs text-muted-foreground">No auth events recorded.</p>
            ) : (
              <div className="rounded-lg border border-border overflow-x-auto max-h-60 overflow-y-auto bg-background/40">
                <table className="w-full text-xs border-collapse">
                  <thead className="bg-muted/60 text-left uppercase tracking-wider text-muted-foreground">
                    <tr>
                      <th className="px-2.5 py-2 font-medium">Time</th>
                      <th className="px-2.5 py-2 font-medium">Event</th>
                      <th className="px-2.5 py-2 font-medium">Principal</th>
                      <th className="px-2.5 py-2 font-medium">Detail</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(authJournalQuery.data?.items ?? []).map((row, idx) => {
                      const ts = row.at || row.occurred_at || row.ts;
                      return (
                        <tr key={row.id ?? idx} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
                          <td className="px-2 py-1 whitespace-nowrap text-muted-foreground">
                            {ts ? new Date(ts).toLocaleString() : '—'}
                          </td>
                          <td className="px-2 py-1 font-mono">
                            {row.event_type ?? row.event ?? row.kind ?? row.outcome ?? '—'}
                          </td>
                          <td className="px-2 py-1 font-mono">{row.principal_id ?? row.actor ?? '—'}</td>
                          <td className="px-2 py-1 text-muted-foreground">{row.reason ?? row.detail ?? '—'}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        ) : null}

        {showWebhookHistory ? (
          <div className="rounded-xl border border-border bg-card p-3 space-y-2">
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-semibold">
                {t(locale, 'system.webhooks.title')} ({webhookHistoryQuery.data?.storage ?? '—'})
              </h3>
              <Button size="sm" variant="ghost" onClick={() => void webhookHistoryQuery.refetch()}>
                {t(locale, 'system.ops.refresh')}
              </Button>
            </div>
            {webhookHistoryQuery.isLoading ? (
              <p className="text-xs text-muted-foreground">Loading…</p>
            ) : (webhookHistoryQuery.data?.items ?? []).length === 0 ? (
              <p className="text-xs text-muted-foreground">No webhook calls recorded.</p>
            ) : (
              <div className="rounded-lg border border-border overflow-x-auto max-h-60 overflow-y-auto bg-background/40">
                <table className="w-full text-xs border-collapse">
                  <thead className="bg-muted/60 text-left uppercase tracking-wider text-muted-foreground">
                    <tr>
                      <th className="px-2.5 py-2 font-medium">Time</th>
                      <th className="px-2.5 py-2 font-medium">Rule</th>
                      <th className="px-2.5 py-2 font-medium">Status</th>
                      <th className="px-2.5 py-2 font-medium">Target</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(webhookHistoryQuery.data?.items ?? []).map((row, idx) => {
                      const ts = row.received_at || row.called_at || row.created_at;
                      const outcome = row.outcome;
                      const isOk = outcome
                        ? outcome === 'accepted' || outcome === 'ok' || outcome === 'deduped'
                        : row.ok !== false && (row.status_code ?? 200) < 400;
                      const statusLabel = outcome ?? row.status_code ?? (row.ok ? 'ok' : 'err');
                      const targetText = row.skip_reason || row.error || row.source || row.url || row.target || '—';
                      return (
                        <tr key={row.call_id ?? row.id ?? idx} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
                          <td className="px-2 py-1 whitespace-nowrap text-muted-foreground">
                            {ts ? new Date(ts).toLocaleString() : '—'}
                          </td>
                          <td className="px-2 py-1 font-mono">{row.rule_id ?? '—'}</td>
                          <td className="px-2 py-1">
                            <Badge variant={isOk ? 'success' : 'destructive'}>
                              {statusLabel}
                            </Badge>
                          </td>
                          <td className="px-2 py-1 truncate max-w-xs text-muted-foreground">
                            {targetText}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        ) : null}
      </section>

      <McpServersPanel />
      <OpsWatchPanel ops={opsQuery.data} />
      <MemoryReviewPanel />
      <SkillsLibraryPanel />
      <BranchClaimsPanel />
      <PluginConsentPanel />

      <SettingsGroup title={t(locale, 'system.drain.title')}>
        <SettingsRow
          label="Ingress drain rate"
          help="Default graceful shutdown cap per second"
          control={<code className="text-xs">{caps.drain_ingress_per_s} req/s</code>}
        />
        <SettingsRow
          label="Busy message modes"
          control={
            <div className="flex gap-1.5 flex-wrap">
              {caps.busy_modes.map((m) => (
                <Badge key={m} variant="outline">{m}</Badge>
              ))}
            </div>
          }
        />
        <SettingsRow
          label="Connectors"
          control={
            <div className="flex gap-1.5 flex-wrap justify-end">
              {caps.connectors.map((c) => (
                <Badge key={c} variant="secondary">{c}</Badge>
              ))}
            </div>
          }
        />
      </SettingsGroup>

      {pricing ? (
        <SettingsGroup title={`Background Model Defaults (${caps.pricing_models} priced)`}>
          {Object.entries(pricing.background_defaults).map(([engine, model]) => (
            <SettingsRow
              key={engine}
              label={engine}
              control={<code className="text-xs">{model || '—'}</code>}
            />
          ))}
        </SettingsGroup>
      ) : null}

      {pricingEntries.length > 0 ? (
        <section className="space-y-2 max-w-[720px]">
          <h3 className="text-[15px] font-semibold">{t(locale, 'system.pricing.title')}</h3>
          <div className="rounded-xl border border-border overflow-x-auto bg-card">
            <table className="w-full text-sm">
              <thead className="bg-muted/50 text-left">
                <tr>
                  <th className="px-3 py-2">Model</th>
                  <th className="px-3 py-2">Tier</th>
                  <th className="px-3 py-2">Input / 1M</th>
                  <th className="px-3 py-2">Output / 1M</th>
                </tr>
              </thead>
              <tbody>
                {pricingEntries.map(([id, entry]) => (
                  <tr key={id} className="border-t">
                    <td className="px-3 py-2 font-mono text-xs">{id}</td>
                    <td className="px-3 py-2"><Badge variant="outline">{entry.tier}</Badge></td>
                    <td className="px-3 py-2 text-xs font-mono">{formatUSD(entry.input_per_1m)}</td>
                    <td className="px-3 py-2 text-xs font-mono">{formatUSD(entry.output_per_1m)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      ) : null}

      <PolicyConfigPanel />

      <ConfirmDialog
        open={confirmDrainStart}
        title={t(locale, 'system.ops.drain.confirm_start_title')}
        description={t(locale, 'system.ops.drain.confirm_start_desc')}
        confirmLabel={t(locale, 'system.ops.drain_start')}
        cancelLabel="Cancel"
        destructive
        onConfirm={() => drainMut.mutate({ draining: true, reason: drainReason.trim() || undefined })}
        onCancel={() => setConfirmDrainStart(false)}
      >
        <div className="pt-2">
          <Input
            aria-label={t(locale, 'system.ops.drain_reason')}
            placeholder={t(locale, 'system.ops.drain_reason')}
            value={drainReason}
            onChange={(e) => setDrainReason(e.target.value)}
          />
        </div>
      </ConfirmDialog>

      <ConfirmDialog
        open={confirmPrune}
        title={t(locale, 'system.ops.prune.confirm_title')}
        description={t(locale, 'system.ops.prune.confirm_desc')}
        confirmLabel={t(locale, 'system.ops.prune')}
        cancelLabel="Cancel"
        destructive
        onConfirm={() => void onRunRetention()}
        onCancel={() => setConfirmPrune(false)}
      />
    </div>
  );
}
