import { api, apiFetch } from './client';

export interface OrgConnection {
  id: string;
  tenant_id: string;
  provider: string;
  display_name: string;
  auth_kind: string;
  status: string;
  last_error?: string;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface WorkspaceConnection {
  id: string;
  workspace_id: string;
  connection_id: string;
  alias: string;
  enabled: boolean;
  granted_by: string;
  created_at: string;
}

export interface WsField {
  id: string;
  name: string;
  field_type: string;
  config: Record<string, unknown>;
  required: boolean;
}

export interface WsTable {
  id: string;
  workspace_id: string;
  slug: string;
  display_name: string;
  schema_version: number;
  access_policy: Record<string, unknown>;
  fields: WsField[];
  created_at: string;
}

export interface WsRecord {
  id: string;
  workspace_id: string;
  table_id: string;
  data: Record<string, unknown>;
  version: number;
  created_by: string;
  updated_by: string;
  created_at: string;
  updated_at: string;
}

export interface DbSnapshot {
  id: string;
  workspace_id: string;
  name: string;
  kind: string;
  table_count: number;
  record_count: number;
  created_by: string;
  created_at: string;
}

export interface OutboundWebhook {
  id: string;
  workspace_id: string;
  target_url: string;
  event_types: string[];
  enabled: boolean;
  created_by: string;
  created_at: string;
}

export interface SecurityFinding {
  id: string;
  scan_id: string;
  workspace_id: string;
  severity: string;
  rule_id: string;
  title: string;
  description: string;
  file_path?: string;
  line_no?: number;
  status: string;
  fix_work_item_id?: string;
  ignore_reason?: string;
  updated_by?: string;
  updated_at: string;
}

export interface SecurityScan {
  id: string;
  workspace_id: string;
  factory_id?: string;
  run_id?: string;
  status: string;
  counts: Record<string, number>;
  started_by: string;
  created_at: string;
  completed_at?: string;
}

const wsPath = (workspaceId: string) => `/workspaces/${encodeURIComponent(workspaceId)}`;

export function listOrgConnections() {
  return apiFetch<{ items: OrgConnection[] }>(api('/org/connections'));
}
export function createOrgConnection(body: {
  provider: string;
  display_name: string;
  auth_kind: string;
  secret_ref: string;
  tenant_id?: string;
}) {
  return apiFetch<{ connection: OrgConnection }>(api('/org/connections'), {
    method: 'POST', body: JSON.stringify(body),
  });
}
export function listWorkspaceConnections(workspaceId: string) {
  return apiFetch<{ items: WorkspaceConnection[] }>(api(`${wsPath(workspaceId)}/connections`));
}
export function bindWorkspaceConnection(workspaceId: string, body: {
  connection_id: string;
  alias: string;
  enabled?: boolean;
}) {
  return apiFetch<{ connection: WorkspaceConnection }>(api(`${wsPath(workspaceId)}/connections`), {
    method: 'POST', body: JSON.stringify(body),
  });
}

export function listTables(workspaceId: string) {
  return apiFetch<{ items: WsTable[] }>(api(`${wsPath(workspaceId)}/tables`));
}
export function createTable(
  workspaceId: string,
  body: {
    slug: string;
    display_name: string;
    fields?: Array<{
      name: string;
      field_type: string;
      config?: Record<string, unknown>;
      required?: boolean;
    }>;
  },
) {
  return apiFetch<{ table: WsTable }>(api(`${wsPath(workspaceId)}/tables`), {
    method: 'POST', body: JSON.stringify(body),
  });
}
export function importTable(workspaceId: string, slug: string, body: { csv?: string; rows?: Record<string, unknown>[] }) {
  return apiFetch<{ imported: number; rejected: number; record_ids: string[] }>(
    api(`${wsPath(workspaceId)}/tables/${encodeURIComponent(slug)}/import`),
    { method: 'POST', body: JSON.stringify(body) },
  );
}
export function listRecords(workspaceId: string, slug: string) {
  return apiFetch<{ items: WsRecord[] }>(
    api(`${wsPath(workspaceId)}/tables/${encodeURIComponent(slug)}/records`),
  );
}
export function createRecord(workspaceId: string, slug: string, data: Record<string, unknown>) {
  return apiFetch<{ record: WsRecord }>(
    api(`${wsPath(workspaceId)}/tables/${encodeURIComponent(slug)}/records`),
    { method: 'POST', body: JSON.stringify({ data }) },
  );
}
export function patchRecord(workspaceId: string, slug: string, recordId: string, data: Record<string, unknown>) {
  return apiFetch<{ record: WsRecord }>(
    api(`${wsPath(workspaceId)}/tables/${encodeURIComponent(slug)}/records`),
    { method: 'PATCH', body: JSON.stringify({ record_id: recordId, data }) },
  );
}
export function deleteRecord(workspaceId: string, slug: string, recordId: string) {
  return apiFetch<{ deleted: boolean }>(
    api(`${wsPath(workspaceId)}/tables/${encodeURIComponent(slug)}/records`),
    { method: 'DELETE', body: JSON.stringify({ record_id: recordId }) },
  );
}
export function testSample(workspaceId: string, fieldId: string, recordIds: string[]) {
  return apiFetch<{ field_id: string; evaluated: number; samples: Record<string, unknown>[] }>(
    api(`${wsPath(workspaceId)}/fields/${encodeURIComponent(fieldId)}/test-sample`),
    { method: 'POST', body: JSON.stringify({ record_ids: recordIds.slice(0, 5) }) },
  );
}

export function listSnapshots(workspaceId: string) {
  return apiFetch<{ items: DbSnapshot[] }>(api(`${wsPath(workspaceId)}/db-snapshots`));
}
export function createSnapshot(workspaceId: string, body: { name: string; kind?: string }) {
  return apiFetch<{ snapshot: DbSnapshot }>(api(`${wsPath(workspaceId)}/db-snapshots`), {
    method: 'POST', body: JSON.stringify(body),
  });
}
export function restoreSnapshot(workspaceId: string, snapshotId: string, preview = false) {
  return apiFetch<{
    preview: boolean;
    snapshot_id: string;
    safety_snapshot_id: string;
    tables_restored: number;
    records_restored: number;
  }>(api(`${wsPath(workspaceId)}/db-snapshots/${encodeURIComponent(snapshotId)}/restore`), {
    method: 'POST', body: JSON.stringify({ preview }),
  });
}
export function cloneWorkspace(workspaceId: string, body: {
  copy_records: boolean;
  copy_history: boolean;
  target_workspace_id?: string;
}) {
  return apiFetch<{
    workspace_id: string;
    automation_status: string;
  }>(api(`${wsPath(workspaceId)}/clone`), { method: 'POST', body: JSON.stringify(body) });
}

export function listWebhooks(workspaceId: string) {
  return apiFetch<{ items: OutboundWebhook[] }>(api(`${wsPath(workspaceId)}/outbound-webhooks`));
}
export function createWebhook(workspaceId: string, body: {
  target_url: string;
  event_types: string[];
  secret_ref?: string;
}) {
  return apiFetch<{ webhook: OutboundWebhook }>(api(`${wsPath(workspaceId)}/outbound-webhooks`), {
    method: 'POST', body: JSON.stringify(body),
  });
}
export function deleteWebhook(workspaceId: string, webhookId: string) {
  return apiFetch<{ deleted: boolean }>(
    api(`${wsPath(workspaceId)}/outbound-webhooks?id=${encodeURIComponent(webhookId)}`),
    { method: 'DELETE' },
  );
}

export function createScan(workspaceId: string, body: { factory_id?: string } = {}) {
  return apiFetch<{ scan: SecurityScan }>(api(`${wsPath(workspaceId)}/security-scans`), {
    method: 'POST', body: JSON.stringify(body),
  });
}
export function getScan(workspaceId: string, scanId: string) {
  return apiFetch<{ scan: SecurityScan; findings: SecurityFinding[] }>(
    api(`${wsPath(workspaceId)}/security-scans/${encodeURIComponent(scanId)}`),
  );
}
export function fixFinding(workspaceId: string, findingId: string) {
  return apiFetch<{ finding: SecurityFinding }>(
    api(`${wsPath(workspaceId)}/findings/${encodeURIComponent(findingId)}/fix`),
    { method: 'POST', body: '{}' },
  );
}
export function ignoreFinding(workspaceId: string, findingId: string, reason: string) {
  return apiFetch<{ finding: SecurityFinding }>(
    api(`${wsPath(workspaceId)}/findings/${encodeURIComponent(findingId)}/ignore`),
    { method: 'POST', body: JSON.stringify({ reason }) },
  );
}
export function reopenFinding(workspaceId: string, findingId: string) {
  return apiFetch<{ finding: SecurityFinding }>(
    api(`${wsPath(workspaceId)}/findings/${encodeURIComponent(findingId)}/reopen`),
    { method: 'POST', body: '{}' },
  );
}
