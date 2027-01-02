import { apiFetch } from './client';

export type RootCauseLayer = 'infra' | 'provider' | 'policy' | 'code' | 'unknown';
export type IncidentStatus = 'open' | 'acked' | 'resolved';

export interface EvidenceStep {
  timestamp: string;
  layer: RootCauseLayer;
  source: string;
  summary: string;
}

export interface IncidentRecord {
  id: string;
  workspace_id: string;
  fingerprint: string;
  severity: 'warn' | 'critical';
  status: IncidentStatus;
  root_cause_layer: RootCauseLayer;
  title: string;
  root_cause_summary: string;
  suggested_action: string;
  node_id?: string;
  run_id?: string;
  work_item_id?: string;
  confidence: number;
  evidence: EvidenceStep[];
  occurrence_count: number;
  first_seen_at: string;
  last_seen_at: string;
  resolved_at?: string | null;
  notified_at?: string | null;
}

export interface IncidentListResponse {
  items: IncidentRecord[];
  count: number;
}

export function listIncidents(params?: {
  status?: string;
  severity?: string;
  root_cause_layer?: string;
  node_id?: string;
  limit?: number;
}): Promise<IncidentListResponse> {
  const q = new URLSearchParams();
  if (params?.status) q.set('status', params.status);
  if (params?.severity) q.set('severity', params.severity);
  if (params?.root_cause_layer) q.set('root_cause_layer', params.root_cause_layer);
  if (params?.node_id) q.set('node_id', params.node_id);
  if (params?.limit) q.set('limit', String(params.limit));
  const qs = q.toString();
  return apiFetch<IncidentListResponse>(`/api/v1/incidents${qs ? `?${qs}` : ''}`);
}

export function ackIncident(id: string): Promise<{ status: string }> {
  return apiFetch<{ status: string }>(`/api/v1/incidents/${encodeURIComponent(id)}/ack`, {
    method: 'POST',
  });
}

export function resolveIncident(id: string): Promise<{ status: string }> {
  return apiFetch<{ status: string }>(`/api/v1/incidents/${encodeURIComponent(id)}/resolve`, {
    method: 'POST',
  });
}
