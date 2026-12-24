import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { getDrainStatus, getModelPricing, getOpsStatus, getSupportBundle, getSystemCapabilities, runRetentionPrune } from '~/api/system';
import { listNodes } from '~/api/nodes';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { SettingsGroup, SettingsRow } from '~/components/SettingsGroup';
import { SecuritySurface } from '~/components/SecuritySurface';
import { ErrorReference } from '~/components/ErrorReference';
import { SetupGuidePanel } from '~/components/SetupGuidePanel';
import { AgentUsagePanel } from '~/components/AgentUsagePanel';
import { ServerVaultPanel } from '~/components/ServerVaultPanel';
import { UiBlockCard } from '~/components/UiBlockCard';
import { formatUSD } from '~/lib/chart_format';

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
  const [bundleBusy, setBundleBusy] = useState(false);
  const [bundleMsg, setBundleMsg] = useState<string | null>(null);
  const [pruneMsg, setPruneMsg] = useState<string | null>(null);

  async function onRunRetention() {
    setPruneMsg(null);
    try {
      const res = await runRetentionPrune();
      setPruneMsg(`Retention prune OK: ${JSON.stringify(res.deleted)}`);
      void opsQuery.refetch();
    } catch (e) {
      setPruneMsg(e instanceof Error ? e.message : String(e));
    }
  }

  async function onDownloadBundle() {
    setBundleBusy(true);
    setBundleMsg(null);
    try {
      const bundle = await getSupportBundle();
      const blob = new Blob([JSON.stringify(bundle, null, 2)], { type: 'application/json' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `aegis-support-bundle-${Date.now()}.json`;
      a.click();
      URL.revokeObjectURL(url);
      setBundleMsg(`Bundle downloaded (${blob.size} bytes, redacted).`);
    } catch (e) {
      setBundleMsg(e instanceof Error ? e.message : String(e));
    } finally {
      setBundleBusy(false);
    }
  }

  if (capsQuery.isLoading) return <p className="text-muted-foreground">Loading system status…</p>;
  if (capsQuery.error) return <QueryErrorBanner resource="system capabilities" error={capsQuery.error} />;

  const caps = capsQuery.data!;
  const pricing = pricingQuery.data;
  const pricingEntries = Object.entries(pricing?.models ?? {}).sort(([a], [b]) => a.localeCompare(b));

  const activeNodeCount = (nodesQuery.data?.items ?? []).filter((n) => n.status === 'active').length;

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between gap-4 flex-wrap">
        <h1 className="text-2xl font-semibold">System</h1>
        <div className="flex items-center gap-2 flex-wrap">
          <Button size="sm" variant="outline" disabled={bundleBusy} onClick={() => void onDownloadBundle()}>
            {bundleBusy ? 'Bundling…' : 'Support bundle'}
          </Button>
          <ErrorReference category="GATEWAY" code={`ws-restart-${caps.ws_close_restart}`} />
        </div>
      </div>
      {bundleMsg ? <p className="text-xs text-muted-foreground">{bundleMsg}</p> : null}

      <SetupGuidePanel caps={caps} activeNodeCount={activeNodeCount} />
      {opsQuery.data ? (
        <UiBlockCard
          title="Live Ops & Drain Status"
          detail={`drain: ${drainQuery.data?.phase ?? 'idle'} · same_secret: ${opsQuery.data.same_secret_ok ? 'ok' : 'fail'} · workflow_dag: ${opsQuery.data.workflow_dag_acyclic ? 'acyclic' : 'cycle'}`}
        >
          {opsQuery.data.table_counts ? (
            <div className="pt-1 flex flex-wrap gap-1.5">
              {Object.entries(opsQuery.data.table_counts).map(([tbl, count]) => (
                <Badge key={tbl} variant="outline">{tbl}: {count}</Badge>
              ))}
            </div>
          ) : null}
          <div className="pt-2 flex items-center gap-2 flex-wrap">
            <Button size="sm" variant="outline" onClick={() => void onRunRetention()}>
              Run retention prune
            </Button>
            {pruneMsg ? <span className="text-[11px] text-muted-foreground">{pruneMsg}</span> : null}
          </div>
        </UiBlockCard>
      ) : null}
      <AgentUsagePanel pricing={pricing} />
      <ServerVaultPanel />

      <SecuritySurface title="Security & Telemetry Policy" className="max-w-[720px]">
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

      <SettingsGroup title="Runtime Wiring">
        <SettingsRow label="Follow-up FIFO queue" help="/api/v1/runs/:id/followups" control={<WiredBadge on={caps.followup_wired} />} />
        <SettingsRow label="Approval cards store" help="/api/v1/approvals/cards" control={<WiredBadge on={caps.cards_wired} />} />
        <SettingsRow label="Approval auto-policy" help="/api/v1/approvals/automation/:agentId" control={<WiredBadge on={caps.auto_policy_wired} />} />
        <SettingsRow label="Per-agent MCP access" help="/api/v1/mcp/access/:agentId/:server" control={<WiredBadge on={caps.mcp_access_wired} />} />
        <SettingsRow label="OAuth callback relay" help="/api/v1/oauth/relay" control={<WiredBadge on={caps.oauth_proxy_wired} />} />
        <SettingsRow label="Webhook call history" help="/api/v1/webhooks/history" control={<WiredBadge on={caps.webhook_hist_wired} />} />
        <SettingsRow label="Ops Postgres persistence" help="0025–0027 (notifications, bundles, auth journal, metrics, TTL prune)" control={<WiredBadge on={Boolean(caps.ops_pg_wired)} />} />
      </SettingsGroup>

      <SettingsGroup title="Drain & Busy Modes">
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
          <h3 className="text-[15px] font-semibold">Model Pricing Catalog</h3>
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
    </div>
  );
}
