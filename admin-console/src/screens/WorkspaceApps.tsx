import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useParams } from 'react-router-dom';
import { Badge } from '~/components/ui/badge';
import { slidingTabOffset } from '~/lib/wave_f_primitives';
import { slugifyWorkspaceName } from '~/lib/wave_p_ui';
import * as wsApi from '~/api/workspace';

const TABS = ['Connections', 'Tables', 'Backups', 'Webhooks', 'Security Scans'] as const;
type Tab = (typeof TABS)[number];

export default function WorkspaceApps() {
  const { id } = useParams<{ id: string }>();
  const workspaceId = id || '';
  const qc = useQueryClient();
  const [tab, setTab] = useState<Tab>('Connections');
  const [message, setMessage] = useState('');
  const [error, setError] = useState('');

  // Connections state
  const [connectionId, setConnectionId] = useState('');
  const [alias, setAlias] = useState('');
  // Tables state
  const [slug, setSlug] = useState('');
  const [tableName, setTableName] = useState('');
  const [selectedSlug, setSelectedSlug] = useState('');
  const [csv, setCsv] = useState('');
  const [sampleResult, setSampleResult] = useState('');
  // Backups state
  const [snapshotName, setSnapshotName] = useState('');
  const [copyRecords, setCopyRecords] = useState(true);
  const [copyHistory, setCopyHistory] = useState(false);
  // Webhooks state
  const [targetUrl, setTargetUrl] = useState('');
  const [eventTypes, setEventTypes] = useState('db.record.updated');
  // Security scans state
  const [latestScanId, setLatestScanId] = useState('');
  const [reasons, setReasons] = useState<Record<string, string>>({});

  const invalidate = (key: string) => {
    void qc.invalidateQueries({ queryKey: [key, workspaceId] });
  };
  const onError = (e: Error) => setError(e.message);

  const connections = useQuery({
    queryKey: ['ws-org-connections', workspaceId],
    queryFn: () => wsApi.listOrgConnections(),
    enabled: workspaceId !== '' && tab === 'Connections',
  });
  const wsConnections = useQuery({
    queryKey: ['ws-connections', workspaceId],
    queryFn: () => wsApi.listWorkspaceConnections(workspaceId),
    enabled: workspaceId !== '' && tab === 'Connections',
  });
  const tables = useQuery({
    queryKey: ['ws-tables', workspaceId],
    queryFn: () => wsApi.listTables(workspaceId),
    enabled: workspaceId !== '' && tab === 'Tables',
  });
  const records = useQuery({
    queryKey: ['ws-records', workspaceId, selectedSlug],
    queryFn: () => wsApi.listRecords(workspaceId, selectedSlug),
    enabled: workspaceId !== '' && tab === 'Tables' && selectedSlug !== '',
  });
  const snapshots = useQuery({
    queryKey: ['ws-snapshots', workspaceId],
    queryFn: () => wsApi.listSnapshots(workspaceId),
    enabled: workspaceId !== '' && tab === 'Backups',
  });
  const webhooks = useQuery({
    queryKey: ['ws-webhooks', workspaceId],
    queryFn: () => wsApi.listWebhooks(workspaceId),
    enabled: workspaceId !== '' && tab === 'Webhooks',
  });
  const scans = useQuery({
    queryKey: ['ws-scans', workspaceId, latestScanId],
    queryFn: () => wsApi.getScan(workspaceId, latestScanId),
    enabled: workspaceId !== '' && tab === 'Security Scans' && latestScanId !== '',
  });

  const bindConn = useMutation({
    mutationFn: () => wsApi.bindWorkspaceConnection(workspaceId, { connection_id: connectionId, alias }),
    onSuccess: () => { setMessage('Connection bound'); setError(''); invalidate('ws-connections'); },
    onError,
  });
  const createTable = useMutation({
    mutationFn: () => wsApi.createTable(workspaceId, { slug, display_name: tableName || slug }),
    onSuccess: (res) => { setSelectedSlug(res.table.slug); setMessage('Table created'); setError(''); invalidate('ws-tables'); },
    onError,
  });
  const importCsv = useMutation({
    mutationFn: () => wsApi.importTable(workspaceId, selectedSlug, { csv }),
    onSuccess: (res) => { setMessage(`Imported ${res.imported} rows`); setError(''); invalidate('ws-records'); },
    onError,
  });
  const runSample = useMutation({
    mutationFn: (fieldId: string) => wsApi.testSample(workspaceId, fieldId,
      (records.data?.items ?? []).slice(0, 5).map((r) => r.id)),
    onSuccess: (res) => { setSampleResult(`${res.field_id}: ${res.evaluated} sample records`); setError(''); },
    onError,
  });
  const createSnapshot = useMutation({
    mutationFn: () => wsApi.createSnapshot(workspaceId, { name: snapshotName || 'manual-snapshot' }),
    onSuccess: (res) => { setMessage(`Snapshot ${res.snapshot.id} created`); setError(''); invalidate('ws-snapshots'); },
    onError,
  });
  const restore = useMutation({
    mutationFn: ({ snapshotId, preview }: { snapshotId: string; preview: boolean }) =>
      wsApi.restoreSnapshot(workspaceId, snapshotId, preview),
    onSuccess: (res) => {
      setMessage(res.preview
        ? `Preview: ${res.tables_restored} tables`
        : `Restored with safety backup ${res.safety_snapshot_id}`);
      setError('');
    },
    onError,
  });
  const clone = useMutation({
    mutationFn: () => wsApi.cloneWorkspace(workspaceId, { copy_records: copyRecords, copy_history: copyHistory }),
    onSuccess: (res) => { setMessage(`Cloned to ${res.workspace_id} (${res.automation_status})`); setError(''); },
    onError,
  });
  const addWebhook = useMutation({
    mutationFn: () => wsApi.createWebhook(workspaceId, {
      target_url: targetUrl,
      event_types: eventTypes.split(',').map((s) => s.trim()).filter(Boolean),
    }),
    onSuccess: () => { setMessage('Webhook registered'); setError(''); invalidate('ws-webhooks'); },
    onError,
  });
  const removeWebhook = useMutation({
    mutationFn: (webhookId: string) => wsApi.deleteWebhook(workspaceId, webhookId),
    onSuccess: () => { setMessage('Webhook deleted'); setError(''); invalidate('ws-webhooks'); },
    onError,
  });
  const scan = useMutation({
    mutationFn: () => wsApi.createScan(workspaceId),
    onSuccess: (res) => { setLatestScanId(res.scan.id); setMessage(`Scan ${res.scan.id} started`); setError(''); },
    onError,
  });
  const fix = useMutation({
    mutationFn: (findingId: string) => wsApi.fixFinding(workspaceId, findingId),
    onSuccess: (res) => { setMessage(`Fix work item ${res.finding.fix_work_item_id ?? ''}`); setError(''); invalidate('ws-scans'); },
    onError,
  });
  const ignore = useMutation({
    mutationFn: ({ findingId, reason }: { findingId: string; reason: string }) =>
      wsApi.ignoreFinding(workspaceId, findingId, reason),
    onSuccess: () => { setMessage('Finding ignored'); setError(''); invalidate('ws-scans'); },
    onError,
  });
  const reopen = useMutation({
    mutationFn: (findingId: string) => wsApi.reopenFinding(workspaceId, findingId),
    onSuccess: () => { setMessage('Finding reopened'); setError(''); invalidate('ws-scans'); },
    onError,
  });

  const requestIgnore = (findingId: string) => {
    const reason = (reasons[findingId] ?? '').trim();
    if (!reason) {
      setError('reason_required: a reason is mandatory to ignore a finding');
      return;
    }
    setError('');
    ignore.mutate({ findingId, reason });
  };

  const findings = scans.data?.findings ?? [];
  const activeTable = (tables.data?.items ?? []).find((t) => t.slug === selectedSlug);
  const aiFields = (activeTable?.fields ?? []).filter((f) => f.field_type === 'ai_autofill');
  const tabIndex = Math.max(0, TABS.indexOf(tab));
  const tabSlider = slidingTabOffset(tabIndex, TABS.map((t) => t.length * 8 + 24));

  return (
    <>
      <div className="mb-3 flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <Link className="underline hover:text-foreground" to="/admin/workspaces">
          ← Workspaces
        </Link>
        <span>/</span>
        <Badge variant="outline" className="font-mono">{workspaceId || '—'}</Badge>
      </div>
      <div className="flex items-center justify-between mb-4">
        <h1 className="text-2xl font-semibold">Workspace apps</h1>
        <Badge variant="secondary">{workspaceId}</Badge>
      </div>
      <div className="relative mb-4">
        <div className="flex flex-wrap gap-2" role="tablist">
          {TABS.map((t) => (
            <button key={t} type="button" role="tab" aria-selected={tab === t} onClick={() => {
              setTab(t); setMessage(''); setError('');
            }}>
              <Badge variant={tab === t ? 'default' : 'secondary'} className="cursor-pointer">
                {t}
              </Badge>
            </button>
          ))}
        </div>
        <div
          aria-hidden="true"
          data-slot="sliding-tab-indicator"
          className="mt-1 h-0.5 bg-primary transition-all"
          style={{ marginLeft: `${tabSlider.left}px`, width: `${tabSlider.width}px` }}
        />
      </div>
      {message && <p className="mb-2 text-sm text-muted-foreground" role="status">{message}</p>}
      {error && <p className="mb-2 text-sm text-destructive" role="alert">{error}</p>}

      {tab === 'Connections' && (
        <div className="space-y-4">
          <div className="rounded-md border border-border overflow-hidden">
            <table className="w-full text-sm">
              <thead className="bg-muted/50"><tr><th className="text-left p-2">Org connection</th><th className="text-left p-2">Provider</th><th className="text-left p-2">Status</th></tr></thead>
              <tbody>
                {(connections.data?.items ?? []).map((c) => (
                  <tr key={c.id} className="border-t border-border">
                    <td className="p-2">{c.display_name}</td>
                    <td className="p-2">{c.provider}</td>
                    <td className="p-2"><Badge variant="secondary">{c.status}</Badge></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="flex flex-wrap gap-2">
            <input aria-label="Connection ID" className="rounded border border-border p-1 text-sm" placeholder="conn_..." value={connectionId} onChange={(e) => setConnectionId(e.target.value)} />
            <input aria-label="Alias" className="rounded border border-border p-1 text-sm" placeholder="alias" value={alias} onChange={(e) => setAlias(e.target.value)} />
            <button type="button" className="rounded-md border border-border px-3 py-1 text-sm" disabled={bindConn.isPending} onClick={() => bindConn.mutate()}>Bind connection</button>
          </div>
          <ul className="text-sm">
            {(wsConnections.data?.items ?? []).map((c) => (
              <li key={c.id}>{c.alias} → {c.connection_id}</li>
            ))}
          </ul>
        </div>
      )}

      {tab === 'Tables' && (
        <div className="space-y-4">
          <div className="flex flex-wrap gap-2 items-center">
            <input
              aria-label="Table slug"
              className="rounded border border-border p-1 text-sm"
              placeholder="contacts"
              value={slug}
              onChange={(e) => setSlug(e.target.value)}
              onBlur={() => {
                if (slug.trim()) setSlug(slugifyWorkspaceName(slug));
              }}
            />
            <input aria-label="Table name" className="rounded border border-border p-1 text-sm" placeholder="Contacts" value={tableName} onChange={(e) => setTableName(e.target.value)} />
            <button type="button" className="rounded-md border border-border px-3 py-1 text-sm" disabled={createTable.isPending} onClick={() => createTable.mutate()}>Create table</button>
          </div>
          <div className="flex flex-wrap gap-2">
            {(tables.data?.items ?? []).map((t) => (
              <Badge key={t.id} variant={selectedSlug === t.slug ? 'default' : 'secondary'} className="cursor-pointer" onClick={() => setSelectedSlug(t.slug)}>
                {t.slug}
              </Badge>
            ))}
          </div>
          {selectedSlug && (
            <>
              <div className="flex flex-wrap gap-2">
                <input aria-label="CSV content" className="rounded border border-border p-1 text-sm" placeholder="email,name" value={csv} onChange={(e) => setCsv(e.target.value)} />
                <button type="button" className="rounded-md border border-border px-3 py-1 text-sm" disabled={importCsv.isPending} onClick={() => importCsv.mutate()}>Import CSV</button>
              </div>
              <p className="text-sm">{records.data?.items.length ?? 0} records</p>
              {aiFields.map((f) => (
                <div key={f.id} className="flex items-center gap-2 text-sm">
                  <span>{f.name} ({f.field_type})</span>
                  <button
                    type="button"
                    className="rounded-md border border-border px-3 py-1 text-sm"
                    disabled={runSample.isPending || records.isFetching}
                    onClick={() => runSample.mutate(f.id)}
                  >
                    Run test sample
                  </button>
                </div>
              ))}
              {sampleResult && <p className="text-sm" role="status">{sampleResult}</p>}
            </>
          )}
        </div>
      )}

      {tab === 'Backups' && (
        <div className="space-y-4">
          <div className="flex flex-wrap gap-2">
            <input aria-label="Snapshot name" className="rounded border border-border p-1 text-sm" value={snapshotName} onChange={(e) => setSnapshotName(e.target.value)} />
            <button type="button" className="rounded-md border border-border px-3 py-1 text-sm" disabled={createSnapshot.isPending} onClick={() => createSnapshot.mutate()}>Create snapshot</button>
          </div>
          <table className="w-full text-sm">
            <thead className="bg-muted/50"><tr><th className="text-left p-2">Snapshot</th><th className="text-left p-2">Kind</th><th className="text-left p-2">Actions</th></tr></thead>
            <tbody>
              {(snapshots.data?.items ?? []).map((s) => (
                <tr key={s.id} className="border-t border-border">
                  <td className="p-2">{s.name}</td>
                  <td className="p-2">{s.kind}</td>
                  <td className="p-2 flex gap-2">
                    <button type="button" className="underline" onClick={() => restore.mutate({ snapshotId: s.id, preview: true })}>Preview restore</button>
                    <button type="button" className="underline" onClick={() => restore.mutate({ snapshotId: s.id, preview: false })}>Restore</button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <label><input type="checkbox" checked={copyRecords} onChange={(e) => setCopyRecords(e.target.checked)} /> Copy records</label>
            <label><input type="checkbox" checked={copyHistory} onChange={(e) => setCopyHistory(e.target.checked)} /> Copy history</label>
            <button type="button" className="rounded-md border border-border px-3 py-1 text-sm" disabled={clone.isPending} onClick={() => clone.mutate()}>Clone workspace</button>
          </div>
        </div>
      )}

      {tab === 'Webhooks' && (
        <div className="space-y-4">
          <div className="flex flex-wrap gap-2">
            <input aria-label="Target URL" className="rounded border border-border p-1 text-sm" placeholder="https://hooks.example.com/aegis" value={targetUrl} onChange={(e) => setTargetUrl(e.target.value)} />
            <input aria-label="Event types" className="rounded border border-border p-1 text-sm" value={eventTypes} onChange={(e) => setEventTypes(e.target.value)} />
            <button type="button" className="rounded-md border border-border px-3 py-1 text-sm" disabled={addWebhook.isPending} onClick={() => addWebhook.mutate()}>Add webhook</button>
          </div>
          <table className="w-full text-sm">
            <thead className="bg-muted/50"><tr><th className="text-left p-2">Target</th><th className="text-left p-2">Events</th><th className="text-left p-2">Actions</th></tr></thead>
            <tbody>
              {(webhooks.data?.items ?? []).map((w) => (
                <tr key={w.id} className="border-t border-border">
                  <td className="p-2">{w.target_url}</td>
                  <td className="p-2">{w.event_types.join(', ')}</td>
                  <td className="p-2"><button type="button" className="underline" onClick={() => removeWebhook.mutate(w.id)}>Delete</button></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {tab === 'Security Scans' && (
        <div className="space-y-4">
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              className="rounded-md border border-border px-3 py-1 text-sm"
              disabled={scan.isPending}
              onClick={() => scan.mutate()}
            >
              Scan workspace
            </button>
            <input
              aria-label="Scan ID"
              className="rounded border border-border p-1 text-sm"
              placeholder="sscan_..."
              value={latestScanId}
              onChange={(e) => setLatestScanId(e.target.value)}
            />
          </div>
          <table className="w-full text-sm">
            <thead className="bg-muted/50">
              <tr><th className="text-left p-2">Severity</th><th className="text-left p-2">Finding</th><th className="text-left p-2">Status</th><th className="text-left p-2">Actions</th></tr>
            </thead>
            <tbody>
              {findings.map((f) => (
                <tr key={f.id} className="border-t border-border">
                  <td className="p-2"><Badge variant="secondary">{f.severity}</Badge></td>
                  <td className="p-2">{f.title} <span className="text-muted-foreground">({f.rule_id}{f.file_path ? ` @ ${f.file_path}` : ''})</span></td>
                  <td className="p-2">{f.status}</td>
                  <td className="p-2 space-y-1">
                    <div className="flex gap-2">
                      <button type="button" className="underline" disabled={fix.isPending} onClick={() => fix.mutate(f.id)}>Fix</button>
                      <button type="button" className="underline" disabled={ignore.isPending} onClick={() => requestIgnore(f.id)}>Ignore</button>
                      {f.status === 'ignored' && (
                        <button type="button" className="underline" disabled={reopen.isPending} onClick={() => reopen.mutate(f.id)}>Reopen</button>
                      )}
                    </div>
                    <input
                      aria-label={`Ignore reason for ${f.id}`}
                      className="rounded border border-border p-1 text-sm w-full"
                      placeholder="Reason required for Ignore"
                      value={reasons[f.id] ?? ''}
                      onChange={(e) => setReasons((prev) => ({ ...prev, [f.id]: e.target.value }))}
                    />
                  </td>
                </tr>
              ))}
              {findings.length === 0 && (
                <tr><td colSpan={4} className="p-4 text-center text-muted-foreground">No findings.</td></tr>
              )}
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}
