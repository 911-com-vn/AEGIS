import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useParams } from 'react-router-dom';
import { Badge } from '~/components/ui/badge';
import { ConfirmDialog } from '~/components/ConfirmDialog';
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
  const [newFields, setNewFields] = useState<Array<{ name: string; field_type: string; required: boolean; configText: string }>>([]);
  const [fieldDraftName, setFieldDraftName] = useState('');
  const [fieldDraftType, setFieldDraftType] = useState('text');
  const [fieldDraftConfig, setFieldDraftConfig] = useState('');
  const [fieldDraftReq, setFieldDraftReq] = useState(false);
  const [selectedSlug, setSelectedSlug] = useState('');
  const [csv, setCsv] = useState('');
  const [recordJson, setRecordJson] = useState('{}');
  const [editingRecordId, setEditingRecordId] = useState<string | null>(null);
  const [editRecordJson, setEditRecordJson] = useState('{}');
  const [deleteRecordTarget, setDeleteRecordTarget] = useState<string | null>(null);
  const [sampleResult, setSampleResult] = useState('');
  // Backups state
  const [snapshotName, setSnapshotName] = useState('');
  const [targetWorkspaceId, setTargetWorkspaceId] = useState('');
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
    mutationFn: () => {
      const fields = newFields.map((f) => {
        let cfg: Record<string, unknown> | undefined;
        if (f.configText.trim()) {
          cfg = JSON.parse(f.configText) as Record<string, unknown>;
        }
        return {
          name: f.name,
          field_type: f.field_type,
          required: f.required,
          ...(cfg ? { config: cfg } : {}),
        };
      });
      return wsApi.createTable(workspaceId, {
        slug,
        display_name: tableName || slug,
        ...(fields.length > 0 ? { fields } : {}),
      });
    },
    onSuccess: (res) => {
      setSelectedSlug(res.table.slug);
      setNewFields([]);
      setMessage('Table created');
      setError('');
      invalidate('ws-tables');
    },
    onError,
  });
  const addRecord = useMutation({
    mutationFn: () => wsApi.createRecord(workspaceId, selectedSlug, JSON.parse(recordJson) as Record<string, unknown>),
    onSuccess: () => {
      setRecordJson('{}');
      setMessage('Record created');
      setError('');
      invalidate('ws-records');
    },
    onError,
  });
  const saveRecord = useMutation({
    mutationFn: () =>
      wsApi.patchRecord(
        workspaceId,
        selectedSlug,
        editingRecordId ?? '',
        JSON.parse(editRecordJson) as Record<string, unknown>,
      ),
    onSuccess: () => {
      setEditingRecordId(null);
      setMessage('Record updated');
      setError('');
      invalidate('ws-records');
    },
    onError,
  });
  const removeRecord = useMutation({
    mutationFn: (recordId: string) => wsApi.deleteRecord(workspaceId, selectedSlug, recordId),
    onSuccess: () => {
      setDeleteRecordTarget(null);
      setMessage('Record deleted');
      setError('');
      invalidate('ws-records');
    },
    onError: (e: Error) => {
      setDeleteRecordTarget(null);
      onError(e);
    },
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
    mutationFn: () => {
      const dst = targetWorkspaceId.trim() || `${workspaceId}_clone`;
      return wsApi.cloneWorkspace(workspaceId, {
        target_workspace_id: dst,
        copy_records: copyRecords,
        copy_history: copyHistory,
      });
    },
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
          <div className="rounded-lg border border-border bg-card overflow-x-auto">
            <table className="w-full text-sm border-collapse">
              <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground"><tr><th scope="col" className="text-left px-3 py-2.5 font-medium">Org connection</th><th scope="col" className="text-left px-3 py-2.5 font-medium">Provider</th><th scope="col" className="text-left px-3 py-2.5 font-medium">Status</th></tr></thead>
              <tbody>
                {(connections.data?.items ?? []).map((c) => (
                  <tr key={c.id} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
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
          <div className="rounded-md border border-border bg-muted/20 p-3 space-y-2 text-xs">
            <div className="font-semibold">Column / Field definitions (F21: text, number, boolean, formula, lookup, rollup, auto_id, ai_autofill)</div>
            <div className="flex flex-wrap gap-2 items-center">
              <input aria-label="Field name" className="rounded border border-border bg-background p-1 text-xs" placeholder="field_name" value={fieldDraftName} onChange={(e) => setFieldDraftName(e.target.value)} />
              <select aria-label="Field type" className="rounded border border-border bg-background p-1 text-xs" value={fieldDraftType} onChange={(e) => setFieldDraftType(e.target.value)}>
                <option value="text">text</option>
                <option value="number">number</option>
                <option value="boolean">boolean</option>
                <option value="formula">formula</option>
                <option value="lookup">lookup</option>
                <option value="rollup">rollup</option>
                <option value="auto_id">auto_id</option>
                <option value="ai_autofill">ai_autofill</option>
              </select>
              <input aria-label="Field config JSON" className="rounded border border-border bg-background p-1 text-xs font-mono w-52" placeholder='{"expr":"a+b"} (optional)' value={fieldDraftConfig} onChange={(e) => setFieldDraftConfig(e.target.value)} />
              <label className="inline-flex items-center gap-1">
                <input type="checkbox" checked={fieldDraftReq} onChange={(e) => setFieldDraftReq(e.target.checked)} />
                required
              </label>
              <button
                type="button"
                className="rounded-md border border-border bg-background px-2 py-1 text-xs"
                onClick={() => {
                  const trimmed = fieldDraftName.trim();
                  if (!trimmed) return;
                  if (fieldDraftConfig.trim()) {
                    try {
                      JSON.parse(fieldDraftConfig);
                    } catch {
                      setError('Invalid field config JSON');
                      return;
                    }
                  }
                  setNewFields((prev) => [...prev, { name: trimmed, field_type: fieldDraftType, required: fieldDraftReq, configText: fieldDraftConfig.trim() }]);
                  setFieldDraftName('');
                  setFieldDraftConfig('');
                  setFieldDraftReq(false);
                  setError('');
                }}
              >
                + Add field
              </button>
            </div>
            {newFields.length > 0 && (
              <div className="flex flex-wrap gap-1.5">
                {newFields.map((f, idx) => (
                  <Badge key={`${f.name}-${idx}`} variant="outline" className="font-mono gap-1">
                    {f.name}:{f.field_type}{f.required ? '*' : ''}
                    <button type="button" className="ml-1 text-muted-foreground hover:text-destructive" onClick={() => setNewFields((prev) => prev.filter((_, i) => i !== idx))}>×</button>
                  </Badge>
                ))}
              </div>
            )}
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
              {(activeTable?.fields ?? []).length > 0 && (
                <div className="flex flex-wrap gap-1.5 text-xs">
                  {(activeTable?.fields ?? []).map((f) => (
                    <Badge key={f.id} variant="outline" className="font-mono">
                      {f.name}: {f.field_type}{f.required ? '*' : ''}
                    </Badge>
                  ))}
                </div>
              )}
              <div className="flex flex-wrap gap-2">
                <input aria-label="CSV content" className="rounded border border-border p-1 text-sm" placeholder="email,name" value={csv} onChange={(e) => setCsv(e.target.value)} />
                <button type="button" className="rounded-md border border-border px-3 py-1 text-sm" disabled={importCsv.isPending} onClick={() => importCsv.mutate()}>Import CSV</button>
              </div>
              <div className="flex flex-wrap gap-2 items-center">
                <input aria-label="New record JSON" className="rounded border border-border p-1 text-xs font-mono w-72" placeholder='{"email":"a@b.com"}' value={recordJson} onChange={(e) => setRecordJson(e.target.value)} />
                <button
                  type="button"
                  className="rounded-md border border-border px-3 py-1 text-sm"
                  disabled={addRecord.isPending}
                  onClick={() => {
                    try {
                      JSON.parse(recordJson);
                      addRecord.mutate();
                    } catch {
                      setError('Invalid record JSON');
                    }
                  }}
                >
                  Add record
                </button>
              </div>
              <p className="text-sm">{records.data?.items.length ?? 0} records</p>
              {(records.data?.items ?? []).length > 0 && (
                <div className="rounded-lg border border-border bg-card overflow-x-auto">
                  <table className="w-full text-xs border-collapse">
                    <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
                      <tr>
                        <th scope="col" className="text-left px-3 py-2.5 font-medium">ID</th>
                        <th scope="col" className="text-left px-3 py-2.5 font-medium">Data</th>
                        <th scope="col" className="text-left px-3 py-2.5 font-medium">Ver</th>
                        <th scope="col" className="text-right px-3 py-2.5 font-medium">Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {(records.data?.items ?? []).map((r) => (
                        <tr key={r.id} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
                          <td className="p-2 font-mono">{r.id}</td>
                          <td className="p-2 font-mono">
                            {editingRecordId === r.id ? (
                              <input
                                aria-label={`Edit record ${r.id}`}
                                className="w-full rounded border border-border bg-background p-1 text-xs font-mono"
                                value={editRecordJson}
                                onChange={(e) => setEditRecordJson(e.target.value)}
                              />
                            ) : (
                              <span className="break-all">{JSON.stringify(r.data)}</span>
                            )}
                          </td>
                          <td className="p-2">v{r.version}</td>
                          <td className="p-2 text-right space-x-2 whitespace-nowrap">
                            {editingRecordId === r.id ? (
                              <>
                                <button
                                  type="button"
                                  className="underline"
                                  disabled={saveRecord.isPending}
                                  onClick={() => {
                                    try {
                                      JSON.parse(editRecordJson);
                                      saveRecord.mutate();
                                    } catch {
                                      setError('Invalid edit record JSON');
                                    }
                                  }}
                                >
                                  Save
                                </button>
                                <button type="button" className="underline text-muted-foreground" onClick={() => setEditingRecordId(null)}>
                                  Cancel
                                </button>
                              </>
                            ) : (
                              <>
                                <button
                                  type="button"
                                  className="underline"
                                  onClick={() => {
                                    setEditingRecordId(r.id);
                                    setEditRecordJson(JSON.stringify(r.data));
                                  }}
                                >
                                  Edit
                                </button>
                                <button
                                  type="button"
                                  className="underline text-destructive"
                                  onClick={() => setDeleteRecordTarget(r.id)}
                                >
                                  Delete
                                </button>
                              </>
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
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
              <ConfirmDialog
                open={deleteRecordTarget !== null}
                title="Delete record?"
                description={deleteRecordTarget ? `Permanently delete record ${deleteRecordTarget} from ${selectedSlug}?` : ''}
                confirmLabel="Delete"
                cancelLabel="Cancel"
                destructive
                onConfirm={() => {
                  if (deleteRecordTarget) removeRecord.mutate(deleteRecordTarget);
                }}
                onCancel={() => setDeleteRecordTarget(null)}
              />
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
          <div className="rounded-lg border border-border bg-card overflow-x-auto">
            <table className="w-full text-sm border-collapse">
              <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground"><tr><th scope="col" className="text-left px-3 py-2.5 font-medium">Snapshot</th><th scope="col" className="text-left px-3 py-2.5 font-medium">Kind</th><th scope="col" className="text-left px-3 py-2.5 font-medium">Actions</th></tr></thead>
              <tbody>
                {(snapshots.data?.items ?? []).map((s) => (
                  <tr key={s.id} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
                    <td className="px-3 py-2">{s.name}</td>
                    <td className="px-3 py-2">{s.kind}</td>
                    <td className="px-3 py-2 flex gap-2">
                      <button type="button" className="underline" onClick={() => restore.mutate({ snapshotId: s.id, preview: true })}>Preview restore</button>
                      <button type="button" className="underline" onClick={() => restore.mutate({ snapshotId: s.id, preview: false })}>Restore</button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <input
              aria-label="Target workspace ID"
              className="rounded border border-border p-1 text-sm"
              placeholder={`${workspaceId}_clone`}
              value={targetWorkspaceId}
              onChange={(e) => setTargetWorkspaceId(e.target.value)}
            />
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
          <div className="rounded-lg border border-border bg-card overflow-x-auto">
            <table className="w-full text-sm border-collapse">
              <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground"><tr><th scope="col" className="text-left px-3 py-2.5 font-medium">Target</th><th scope="col" className="text-left px-3 py-2.5 font-medium">Events</th><th scope="col" className="text-left px-3 py-2.5 font-medium">Actions</th></tr></thead>
              <tbody>
                {(webhooks.data?.items ?? []).map((w) => (
                  <tr key={w.id} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
                    <td className="px-3 py-2">{w.target_url}</td>
                    <td className="px-3 py-2">{w.event_types.join(', ')}</td>
                    <td className="px-3 py-2"><button type="button" className="underline" onClick={() => removeWebhook.mutate(w.id)}>Delete</button></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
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
          <div className="rounded-lg border border-border bg-card overflow-x-auto">
            <table className="w-full text-sm border-collapse">
              <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
                <tr><th scope="col" className="text-left px-3 py-2.5 font-medium">Severity</th><th scope="col" className="text-left px-3 py-2.5 font-medium">Finding</th><th scope="col" className="text-left px-3 py-2.5 font-medium">Status</th><th scope="col" className="text-left px-3 py-2.5 font-medium">Actions</th></tr>
              </thead>
              <tbody>
                {findings.map((f) => (
                  <tr key={f.id} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
                    <td className="px-3 py-2"><Badge variant="secondary" className="whitespace-nowrap">{f.severity}</Badge></td>
                    <td className="px-3 py-2">{f.title} <span className="text-muted-foreground">({f.rule_id}{f.file_path ? ` @ ${f.file_path}` : ''})</span></td>
                    <td className="px-3 py-2">{f.status}</td>
                    <td className="px-3 py-2 space-y-1">
                      <div className="flex gap-2">
                        <button type="button" className="underline" disabled={fix.isPending} onClick={() => fix.mutate(f.id)}>Fix</button>
                        <button type="button" className="underline" disabled={ignore.isPending} onClick={() => requestIgnore(f.id)}>Ignore</button>
                        {f.status === 'ignored' && (
                          <button type="button" className="underline" disabled={reopen.isPending} onClick={() => reopen.mutate(f.id)}>Reopen</button>
                        )}
                      </div>
                      <input
                        aria-label={`Ignore reason for ${f.id}`}
                        className="rounded border border-input bg-background p-1 text-sm w-full"
                        placeholder="Reason required for Ignore"
                        value={reasons[f.id] ?? ''}
                        onChange={(e) => setReasons((prev) => ({ ...prev, [f.id]: e.target.value }))}
                      />
                    </td>
                  </tr>
                ))}
                {findings.length === 0 && (
                  <tr className="border-t border-border/45"><td colSpan={4} className="p-4 text-center text-muted-foreground">No findings.</td></tr>
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </>
  );
}
