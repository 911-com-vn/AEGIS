import { api, apiFetch } from './client';

export interface SystemCapabilities {
  telemetry_enabled: boolean;
  media_max_file_bytes: number;
  media_max_msg_bytes: number;
  media_max_files: number;
  pricing_models: number;
  connectors: string[];
  busy_modes: string[];
  ws_close_restart: number;
  drain_ingress_per_s: number;
  tool_output_max: number;
  followup_wired: boolean;
  cards_wired: boolean;
  auto_policy_wired: boolean;
  mcp_access_wired: boolean;
  oauth_proxy_wired: boolean;
  webhook_hist_wired: boolean;
  ops_pg_wired?: boolean;
}

export interface ModelPricingEntry {
  input_per_1m: number;
  output_per_1m: number;
  tier: string;
}

export interface ModelPricingResponse {
  models: Record<string, ModelPricingEntry>;
  background_defaults: Record<string, string>;
}

export const getSystemCapabilities = () =>
  apiFetch<SystemCapabilities>(api('/system/capabilities'));

export const getModelPricing = () =>
  apiFetch<ModelPricingResponse>(api('/models/pricing'));

export const getSupportBundle = () =>
  apiFetch<Record<string, unknown>>(api('/system/support-bundle'));

export interface DrainStatus {
  phase: string;
  draining: boolean;
  ingress_per_sec: number;
  host_window_sec: number;
  ws_close_code: number;
  active_connections?: number;
  waves?: unknown[];
}

export interface OpsQuotaWindow {
  UsedPercent?: number;
  WindowDurationMins?: number;
  ResetsAt?: string;
}

export interface OpsPerfNotice {
  operation: string;
  duration?: number;
  duration_ms?: number;
  threshold?: number;
  exceeded?: boolean;
}

export interface NodeMetricRecord {
  id?: number;
  node_id: string;
  cpu_pct?: number;
  ram_used_pct?: number;
  disk_free_bytes?: number;
  recorded_at?: string;
}

export interface OpsStatus {
  ops_pg_wired: boolean;
  table_counts?: Record<string, number>;
  slow_rpcs?: string[];
  same_secret_ok: boolean;
  workflow_dag_acyclic: boolean;
  reconciled_settings?: Record<string, unknown>;
  readiness?: { port_open?: boolean; tunnel_ready?: boolean; pairing_ready?: boolean; ready?: boolean };
  schema_check?: {
    ok: boolean;
    message?: string;
    current_version?: number;
    expected_min?: number;
    min_version?: number;
    missing_or_stale?: string[];
  };
  quota_groups?: {
    gemini_group?: string;
    '3p_group'?: string;
    configured_accounts?: number;
    spread_pick?: string;
    most_constrained?: OpsQuotaWindow | null;
    reset_credit_usable?: boolean;
  };
  perf_notices?: OpsPerfNotice[];
  latest_metrics?: NodeMetricRecord[];
  healthy_slot?: string;
  shadow_diffs?: number;
  wake_gate_ready?: boolean;
  ed25519_configured?: boolean;
  capacity?: {
    active_runs?: number;
    queue_depth?: number;
    cpu_percent?: number;
    shed_load?: boolean;
  };
}

export type PresenceState = 'online' | 'away' | 'offline';

export interface OperatorPresence {
  operator_id: string;
  state: PresenceState;
  client_kind?: string;
  active_run_id?: string;
  updated_at?: string;
}

export interface RetentionPolicy {
  table_name: string;
  ttl_hours: number;
  enabled?: boolean;
  updated_at?: string;
}

export type NotificationLevel = 'all' | 'mentions' | 'muted';

export interface AuthJournalEntry {
  id?: string | number;
  at?: string;
  ts?: string;
  occurred_at?: string;
  event_type?: string;
  event?: string;
  kind?: string;
  principal_id?: string;
  actor?: string;
  reason?: string;
  detail?: string;
  outcome?: string;
  ip?: string;
}

export interface WebhookCallRecord {
  id?: string | number;
  call_id?: string;
  rule_id?: string;
  source?: string;
  outcome?: string;
  skip_reason?: string;
  url?: string;
  target?: string;
  status_code?: number;
  ok?: boolean;
  duration_ms?: number;
  error?: string;
  received_at?: string;
  called_at?: string;
  created_at?: string;
}

export const getDrainStatus = () => apiFetch<DrainStatus>(api('/system/drain-status'));
export const setDrainState = (draining: boolean, reason?: string) =>
  apiFetch<DrainStatus>(api('/system/drain'), {
    method: 'POST',
    body: JSON.stringify({ draining, ...(reason ? { reason } : {}) }),
  });
export const getAuthJournal = (limit = 50) =>
  apiFetch<{ items: AuthJournalEntry[]; storage?: string }>(
    api(`/system/auth-journal?limit=${encodeURIComponent(String(limit))}`),
  );
export const getWebhookHistory = (ruleId?: string) => {
  const qs = ruleId ? `?rule_id=${encodeURIComponent(ruleId)}` : '';
  return apiFetch<{ items: WebhookCallRecord[]; storage?: string }>(api(`/webhooks/history${qs}`));
};
export const getOpsStatus = () => apiFetch<OpsStatus>(api('/system/ops-status'));
export const runRetentionPrune = () =>
  apiFetch<{ deleted: Record<string, number> }>(api('/system/retention/run'), { method: 'POST' });

export const getPresence = () =>
  apiFetch<{ items: OperatorPresence[] }>(api('/system/presence'));

// The gateway records presence for the signed-in principal.
export const updatePresence = (payload: {
  state: PresenceState;
  client_kind?: string;
  active_run_id?: string;
}) =>
  apiFetch<{ item: OperatorPresence; storage: string }>(api('/system/presence'), {
    method: 'PUT',
    body: JSON.stringify(payload),
  });

export const getRetentionPolicies = () =>
  apiFetch<{ items: RetentionPolicy[] }>(api('/system/retention/policies'));

export const updateRetentionPolicy = (table_name: string, ttl_hours: number) =>
  apiFetch<{ item: RetentionPolicy; storage: string }>(api('/system/retention/policies'), {
    method: 'PUT',
    body: JSON.stringify({ table_name, ttl_hours }),
  });

export const getAgentNotificationLevel = (agentId: string) =>
  apiFetch<{ agent_id: string; level: NotificationLevel; storage?: string }>(
    api(`/agents/${encodeURIComponent(agentId)}/notifications`),
  );

export const setAgentNotificationLevel = (agentId: string, level: NotificationLevel) =>
  apiFetch<{ agent_id: string; level: NotificationLevel; storage?: string }>(
    api(`/agents/${encodeURIComponent(agentId)}/notifications`),
    {
      method: 'PUT',
      body: JSON.stringify({ level }),
    },
  );

export const getNodeMetrics = (limit = 50) =>
  apiFetch<{ items: NodeMetricRecord[]; storage?: string }>(
    api(`/system/node-metrics?limit=${encodeURIComponent(String(limit))}`),
  );

export const validateAttachments = (
  files: Array<{ name: string; size_bytes: number; mime_type: string }>,
) =>
  apiFetch<{ ok: boolean; count: number }>(api('/attachments/validate'), {
    method: 'POST',
    body: JSON.stringify({ files }),
  });

export interface InterventionRow {
  workspace_id: string;
  lane: string;
  kind: string;
  count: number;
}

export interface InterventionsResponse {
  items: InterventionRow[];
  total: number;
  gathered_at: string;
}

export const getInterventions = (workspaceId?: string) => {
  const qs = workspaceId ? `?workspace_id=${encodeURIComponent(workspaceId)}` : '';
  return apiFetch<InterventionsResponse>(api(`/system/interventions${qs}`));
};

export interface DecisionEvaluatorStats {
  evaluator: string;
  requests: number;
  succeeded: number;
  fallbacks: number;
  sovereign_blocked: number;
  input_tokens: number;
  total_ms: number;
  avg_latency_ms: number;
  estimated_usd: number;
}

export interface DecisionStats {
  enabled: boolean;
  provider: string;
  model: string;
  requests: number;
  succeeded: number;
  fallbacks: number;
  sovereign_blocked: number;
  input_tokens: number;
  total_ms: number;
  avg_latency_ms: number;
  estimated_usd: number;
  by_evaluator: DecisionEvaluatorStats[];
  gathered_at?: string;
}

export const getDecisionStats = () =>
  apiFetch<DecisionStats>(api('/system/decision-stats'));
