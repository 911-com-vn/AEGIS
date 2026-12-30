import { api, apiFetch } from './client';

// ---- Wave 2: Task Watchdog --------------------------------------------------

export interface WorkItemWatchdog {
  id: string;
  workspace_id: string;
  factory_id: string;
  work_item_id: string;
  watchdog_worker: string;
  instructions?: string;
  enabled: boolean;
  last_reviewed_fingerprint?: string;
  last_review_run_id?: string;
  last_reviewed_at?: string;
  created_by: string;
  updated_at: string;
  disabled_at?: string;
}

export const getWorkItemWatchdog = (workItemId: string) =>
  apiFetch<{ watchdog: WorkItemWatchdog | null }>(
    api(`/work-items/${encodeURIComponent(workItemId)}/watchdog`),
  );

export const upsertWorkItemWatchdog = (
  workItemId: string,
  body: { watchdog_worker: string; instructions?: string },
) =>
  apiFetch<{ watchdog: WorkItemWatchdog }>(
    api(`/work-items/${encodeURIComponent(workItemId)}/watchdog`),
    { method: 'PUT', body: JSON.stringify(body) },
  );

export const disableWorkItemWatchdog = (workItemId: string) =>
  apiFetch<{ ok: boolean; disabled: boolean }>(
    api(`/work-items/${encodeURIComponent(workItemId)}/watchdog`),
    { method: 'DELETE' },
  );

// ---- Wave 3: MCP Governance Policies, Trust Rules & Smoke -------------------

export interface MCPToolPolicy {
  id: string;
  workspace_id: string;
  server_name: string;
  tool_name: string;
  risk_level: 'read' | 'write' | 'destructive';
  policy_action: 'allow' | 'require_approval' | 'block';
  rate_limit_per_min: number;
  status: 'active' | 'quarantined' | 'disabled';
  updated_by?: string;
  updated_at: string;
}

export interface MCPTrustRule {
  id: string;
  workspace_id: string;
  principal_id: string;
  server_name: string;
  tool_name: string;
  granted_by: string;
  expires_at?: string;
  revoked_at?: string;
  created_at: string;
}

export interface MCPSmokeCheck {
  name: string;
  ok: boolean;
  decision: string;
  reason_code: string;
}

export const listMCPToolPolicies = (workspaceId = '') =>
  apiFetch<{ policies: MCPToolPolicy[] }>(
    api(`/mcp/policies${workspaceId ? `?workspace_id=${encodeURIComponent(workspaceId)}` : ''}`),
  );

export const upsertMCPToolPolicy = (policy: {
  workspace_id: string;
  server_name: string;
  tool_name: string;
  risk_level: 'read' | 'write' | 'destructive';
  policy_action: 'allow' | 'require_approval' | 'block';
  status: 'active' | 'quarantined' | 'disabled';
}) =>
  apiFetch<{ policy: MCPToolPolicy }>(api('/mcp/policies'), {
    method: 'PUT',
    body: JSON.stringify(policy),
  });

export const listMCPTrustRules = (workspaceId = '') =>
  apiFetch<{ trust_rules: MCPTrustRule[] }>(
    api(`/mcp/trust-rules${workspaceId ? `?workspace_id=${encodeURIComponent(workspaceId)}` : ''}`),
  );

export const createMCPTrustRule = (rule: {
  workspace_id: string;
  principal_id: string;
  server_name: string;
  tool_name: string;
}) =>
  apiFetch<{ trust_rule: MCPTrustRule }>(api('/mcp/trust-rules'), {
    method: 'POST',
    body: JSON.stringify(rule),
  });

export const revokeMCPTrustRule = (id: string) =>
  apiFetch<{ ok: boolean; revoked: boolean }>(
    api(`/mcp/trust-rules/${encodeURIComponent(id)}`),
    { method: 'DELETE' },
  );

export const runMCPSmokeCheck = (workspaceId = 'ws_default') =>
  apiFetch<{ ok: boolean; checks: MCPSmokeCheck[] }>(
    api(`/mcp/smoke?workspace_id=${encodeURIComponent(workspaceId)}`),
    { method: 'POST' },
  );

// ---- Wave 5a: Inline Document Passage Comments ------------------------------

export interface ArtifactComment {
  id: string;
  workspace_id: string;
  artifact_id: string;
  work_item_id?: string;
  anchor_quote: string;
  anchor_start?: number;
  anchor_end?: number;
  body: string;
  author_id: string;
  author_kind: string;
  resolved: boolean;
  resolved_by?: string;
  created_at: string;
}

export const listArtifactComments = (artifactId: string) =>
  apiFetch<{ comments: ArtifactComment[] }>(
    api(`/artifacts/${encodeURIComponent(artifactId)}/comments`),
  );

export const createArtifactComment = (
  artifactId: string,
  body: {
    workspace_id: string;
    work_item_id?: string;
    anchor_quote: string;
    body: string;
  },
) =>
  apiFetch<{ comment: ArtifactComment }>(
    api(`/artifacts/${encodeURIComponent(artifactId)}/comments`),
    { method: 'POST', body: JSON.stringify(body) },
  );

export const setArtifactCommentResolved = (
  artifactId: string,
  commentId: string,
  resolved: boolean,
) =>
  apiFetch<{ comment: ArtifactComment }>(
    api(`/artifacts/${encodeURIComponent(artifactId)}/comments/${encodeURIComponent(commentId)}`),
    { method: 'PATCH', body: JSON.stringify({ resolved }) },
  );

// ---- Wave 5b: Standing Agent Chat -> Work Item Handoff ----------------------

export interface AgentChatThread {
  id: string;
  workspace_id: string;
  factory_id: string;
  worker_name: string;
  title: string;
  created_by: string;
  linked_work_item_id?: string;
  status: string;
  created_at: string;
  updated_at: string;
}

export interface AgentChatMessage {
  id: string;
  thread_id: string;
  author_id: string;
  author_kind: string;
  body: string;
  run_id?: string;
  created_at: string;
}

export const listFactoryChats = (factoryId: string) =>
  apiFetch<{ threads: AgentChatThread[] }>(
    api(`/factories/${encodeURIComponent(factoryId)}/chats`),
  );

export const createFactoryChat = (
  factoryId: string,
  body: { workspace_id: string; worker_name?: string; title: string },
) =>
  apiFetch<{ thread: AgentChatThread }>(
    api(`/factories/${encodeURIComponent(factoryId)}/chats`),
    { method: 'POST', body: JSON.stringify(body) },
  );

export const listChatMessages = (threadId: string) =>
  apiFetch<{ thread: AgentChatThread; messages: AgentChatMessage[] }>(
    api(`/chats/${encodeURIComponent(threadId)}/messages`),
  );

export const postChatMessage = (threadId: string, body: string) =>
  apiFetch<{
    message: AgentChatMessage;
    reply_message?: AgentChatMessage;
    reply_pending?: boolean;
    reply_run_id?: string;
    reply_error?: string;
  }>(
    api(`/chats/${encodeURIComponent(threadId)}/messages`),
    { method: 'POST', body: JSON.stringify({ body }) },
  );

export const handoffChatToWorkItem = (threadId: string) =>
  apiFetch<{ thread: AgentChatThread; work_item_id: string }>(
    api(`/chats/${encodeURIComponent(threadId)}/handoff`),
    { method: 'POST' },
  );
