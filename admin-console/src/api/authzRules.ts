import { apiFetch } from './client';

/** A deny rule of a workspace (AG-22). */
export interface AuthzRule {
  id: string;
  workspace_id: string;
  subject: string;
  resource_type: 'factory' | 'run';
  resource_id: string;
  action: 'read' | 'write' | '*';
  created_by: string;
  created_at: string;
}

const base = (ws: string) => `/workspaces/${encodeURIComponent(ws)}/authz/rules`;

export const listAuthzRules = (ws: string) => apiFetch<{ items: AuthzRule[]; mode: string }>(base(ws));

export const addAuthzRule = (ws: string, rule: Pick<AuthzRule, 'subject' | 'resource_type' | 'resource_id' | 'action'>) =>
  apiFetch<{ rule: AuthzRule }>(base(ws), { method: 'POST', body: JSON.stringify(rule) });

export const deleteAuthzRule = (ws: string, id: string) =>
  apiFetch<void>(`${base(ws)}/${encodeURIComponent(id)}`, { method: 'DELETE' });
