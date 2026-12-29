// API types mirroring the AEGIS JSON Schemas (F0 schema lock + ADR-0001
// deferred codegen — these are hand-written).

export type RiskClass =
  | 'read'
  | 'write.local'
  | 'write.isolated'
  | 'write.shared'
  | 'egress'
  | 'destructive';
export type ApprovalState = 'pending' | 'approved' | 'denied' | 'expired';
export type PrincipalKind = 'human' | 'agent' | 'service';
export type RunStatus =
  | 'PENDING'
  | 'QUEUED'
  | 'RUNNING'
  | 'DONE'
  | 'FAILED'
  | 'ERROR'
  | 'CANCELLED'
  | 'ORPHANED';
export type NodeStatus = 'active' | 'standby' | 'offline';

export interface Approval {
  id: string;
  task_id?: string;
  run_id?: string;
  workspace_id: string;
  principal_id: string;
  action: string;
  risk_class: RiskClass;
  state: ApprovalState;
  authority_chain: string[];
  command_hash?: string;
  nonce?: string;
  payload: Record<string, unknown>;
  created_at: string;
  expires_at: string;
  decision_by?: string;
  decision_at?: string;
  decision_reason?: string;
}

export interface ApprovalCard {
  approval_id: string;
  run_id?: string;
  action: string;
  summary: string;
  state: string; // open | resolved | expired
  updated_at: string;
}

export interface CurrentPrincipal {
  id: string;
  kind: PrincipalKind | string;
  flags: string[];
  workspaces: string[];
}

export interface RunSummary {
  id: string;
  workspace_id: string;
  status: RunStatus;
  lane: string;
  prompt_preview: string;
  started_by?: string;
  engine?: string;
  model?: string;
  node_id?: string;
  cost_usd?: number;
  duration_ms?: number;
  created_at: string;
}

export interface RunEvent {
  type: string;
  ts: string;
  data: unknown;
}

export interface Principal {
  id: string;
  kind: PrincipalKind;
  display_name: string;
  email?: string;
  dept_id?: string;
  workspaces?: string[];
  flags: string[];
  roles?: string[];
  tags?: string[];
  suspended: boolean;
  suspended_reason?: string;
  suspended_by?: string;
  suspended_at?: string;
  created_at?: string;
  updated_at?: string;
}

export interface CapabilityTokenRecord {
  token_id: string;
  issuer_id: string;
  issuer_kind: string;
  workspace_id: string;
  subject_id: string;
  subject_kind: string;
  scope: string[];
  risk_class: RiskClass;
  depth: number;
  max_depth: number;
  parent_token_id?: string;
  authority_chain: string[];
  expires_at: string;
  revoked: boolean;
  created_at: string;
}

export type LLMMode = 'sovereign' | 'hybrid' | 'cloud';

export interface Workspace {
  id: string;
  display_name: string;
  datasource_id: string;
  llm_mode?: LLMMode;
  description?: string;
  archived?: boolean;
  created_at?: string;
  updated_at?: string;
}

export interface WorkspaceLeaseRecord {
  resource: string;
  holder: string;
  run_id?: string;
  expires_at: string;
}

export interface NodeModel {
  id: string;
  name: string;
}

export interface NodeInfo {
  id: string;
  status: NodeStatus;
  region: string;
  last_heartbeat_at: string;
  active_runs: number;
  labels?: string[];
  models?: NodeModel[];
  default_model?: string;
  workspaces?: string[];
  online?: boolean;
  active?: boolean;
}

export interface AuditEvent {
  id: string;
  ts: string;
  principal_id: string;
  workspace_id: string;
  action: string;
  outcome: 'ok' | 'deny' | 'error';
  detail?: string;
  authority_chain?: string[];
  run_id?: string;
  task_id?: string;
  approval_id?: string;
  run_started_by?: string;
  dept_id?: string;
  tenant_id?: string;
  feature_flag?: string;
  prev_hash?: string;
  row_hash?: string;
}

export interface ListResponse<T> {
  items: T[];
}
