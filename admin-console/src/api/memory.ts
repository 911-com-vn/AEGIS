import { api, apiFetch } from './client';

export interface MemoryProvenance {
  work_item_id?: string;
  run_id?: string;
  stage?: string;
  actor_id?: string;
}

export interface MemoryEntry {
  id: string;
  workspace_id: string;
  scope_kind: 'workspace' | 'factory' | 'agent' | 'user' | string;
  scope_id: string;
  team_id?: string;
  kind: 'fact' | 'rule' | 'lesson' | 'playbook' | 'decision' | 'profile' | string;
  title: string;
  content: string;
  locked: boolean;
  user_saved: boolean;
  archived: boolean;
  provenance?: MemoryProvenance;
  use_count: number;
  last_used_at: string;
  created_by?: string;
  /** The admin who let a workspace or factory entry reach agents. */
  approved_by?: string;
  retire_proposed?: string;
  created_at: string;
  updated_at: string;
}

export interface MemoryBinding {
  id: string;
  workspace_id: string;
  target_kind: 'workspace' | 'factory' | 'agent' | string;
  target_id: string;
  provider_key: 'postgres_builtin' | 'local_markdown' | 'mcp_mem0' | 'mcp_cognee' | 'mcp_zep' | string;
  config: Record<string, unknown>;
  auto_hydrate: boolean;
  auto_capture: boolean;
  updated_by?: string;
  updated_at: string;
}

export interface HydrateResult {
  binding: MemoryBinding;
  included_entries: MemoryEntry[];
  prompt_block: string;
  estimated_tokens: number;
  omitted_count: number;
}

export const listMemories = (
  wsId: string,
  params?: { scope_kind?: string; scope_id?: string; q?: string; include_archived?: boolean },
) => {
  const qs = new URLSearchParams();
  if (params?.scope_kind) qs.set('scope_kind', params.scope_kind);
  if (params?.scope_id) qs.set('scope_id', params.scope_id);
  if (params?.q) qs.set('q', params.q);
  if (params?.include_archived) qs.set('include_archived', 'true');
  const qStr = qs.toString();
  return apiFetch<{ workspace_id: string; memories: MemoryEntry[] }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/memories${qStr ? `?${qStr}` : ''}`),
  );
};

export const createMemory = (
  wsId: string,
  payload: {
    scope_kind: string;
    scope_id: string;
    kind: string;
    title: string;
    content: string;
    locked?: boolean;
    provenance?: MemoryProvenance;
  },
) =>
  apiFetch<{ memory: MemoryEntry }>(api(`/workspaces/${encodeURIComponent(wsId)}/memories`), {
    method: 'POST',
    body: JSON.stringify(payload),
  });

export const patchMemory = (
  wsId: string,
  id: string,
  patch: { title?: string; content?: string; locked?: boolean; archived?: boolean; approved?: boolean },
) =>
  apiFetch<{ memory: MemoryEntry }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/memories/${encodeURIComponent(id)}`),
    { method: 'PATCH', body: JSON.stringify(patch) },
  );

export const hydrateMemories = (
  wsId: string,
  payload: { factory_id?: string; agent_id?: string; work_item_id?: string; blind_review?: boolean; max_tokens?: number },
) =>
  apiFetch<HydrateResult>(api(`/workspaces/${encodeURIComponent(wsId)}/memories/hydrate`), {
    method: 'POST',
    body: JSON.stringify(payload),
  });

export const curateMemoriesLRU = (
  wsId: string,
  payload: { scope_kind?: string; scope_id?: string; max_active: number },
) =>
  apiFetch<{ kept_count: number; archived_count: number; archived_ids: string[] }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/memories/curate`),
    { method: 'POST', body: JSON.stringify(payload) },
  );

export const listMemoryBindings = (wsId: string) =>
  apiFetch<{ workspace_id: string; bindings: MemoryBinding[] }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/memory-bindings`),
  );

export const upsertMemoryBinding = (
  wsId: string,
  payload: {
    target_kind: string;
    target_id: string;
    provider_key: string;
    auto_hydrate: boolean;
    auto_capture: boolean;
  },
) =>
  apiFetch<{ binding: MemoryBinding }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/memory-bindings`),
    { method: 'PUT', body: JSON.stringify(payload) },
  );

// ---- Wave Mem-2: Agent Task Sessions & Context Delta ----

export interface AgentTaskSession {
  id: string;
  workspace_id: string;
  agent_id: string;
  adapter_type: string;
  task_key: string;
  session_display_id?: string;
  last_run_id?: string;
  run_count: number;
  cumulative_input_tokens: number;
  rotated_at?: string | null;
  updated_at: string;
  rotation_advice: {
    should_rotate: boolean;
    reason: string;
    policy: {
      native_context_management: string;
      max_session_runs: number;
      max_raw_input_tokens: number;
      max_session_age_hours: number;
    };
  };
}

export const listTaskSessions = (wsId: string) =>
  apiFetch<{ workspace_id: string; sessions: AgentTaskSession[] }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/task-sessions`),
  );

export const rotateTaskSession = (wsId: string, sessionId: string) =>
  apiFetch<{ session: AgentTaskSession }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/task-sessions/${encodeURIComponent(sessionId)}/rotate`),
    { method: 'POST' },
  );
