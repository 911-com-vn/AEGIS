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
}

export interface OpsStatus {
  ops_pg_wired: boolean;
  table_counts?: Record<string, number>;
  slow_rpcs?: string[];
  same_secret_ok: boolean;
  workflow_dag_acyclic: boolean;
}

export const getDrainStatus = () => apiFetch<DrainStatus>(api('/system/drain-status'));
export const getOpsStatus = () => apiFetch<OpsStatus>(api('/system/ops-status'));
export const runRetentionPrune = () =>
  apiFetch<{ deleted: Record<string, number> }>(api('/system/retention/run'), { method: 'POST' });
