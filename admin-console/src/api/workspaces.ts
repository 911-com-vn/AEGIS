import { api, apiFetch } from './client';
import type { ListResponse, LLMMode, Workspace, WorkspaceLeaseRecord } from './types';

export interface CreateWorkspaceInput {
  id: string;
  display_name: string;
  datasource_id: string;
  llm_mode: LLMMode;
  description?: string;
}

export interface UpdateWorkspaceInput {
  display_name?: string;
  datasource_id?: string;
  llm_mode?: LLMMode;
  description?: string;
}

export interface WorkspaceSpendLimits {
  workspace_id: string;
  dept_id?: string;
  shared_limit_usd: number | null;
  default_limit_usd: number | null;
  period: string;
  overrides?: Record<string, unknown>;
}

export const listWorkspaces = () =>
  apiFetch<ListResponse<Workspace> & { storage?: string }>(api('/workspaces'));

export const registerWorkspace = (input: CreateWorkspaceInput) =>
  apiFetch<Workspace>(api('/workspaces'), {
    method: 'POST',
    body: JSON.stringify(input),
  });

export const updateWorkspace = (id: string, patch: UpdateWorkspaceInput) =>
  apiFetch<Workspace>(api(`/workspaces/${encodeURIComponent(id)}`), {
    method: 'PATCH',
    body: JSON.stringify(patch),
  });

export const archiveWorkspace = (id: string) =>
  apiFetch<Workspace>(api(`/workspaces/${encodeURIComponent(id)}/archive`), {
    method: 'POST',
  });

export const unarchiveWorkspace = (id: string) =>
  apiFetch<Workspace>(api(`/workspaces/${encodeURIComponent(id)}/unarchive`), {
    method: 'POST',
  });

export const listWorkspaceLeases = (id: string) =>
  apiFetch<{ workspace_id: string; items: WorkspaceLeaseRecord[]; source: string }>(
    api(`/workspaces/${encodeURIComponent(id)}/leases`),
  );

export const getWorkspaceSpendLimits = (id: string) =>
  apiFetch<WorkspaceSpendLimits>(api(`/workspaces/${encodeURIComponent(id)}/spend-limits`));

export const updateWorkspaceSpendLimits = (
  id: string,
  input: { shared_limit_usd?: number | null; default_limit_usd?: number | null; period?: string },
) =>
  apiFetch<WorkspaceSpendLimits>(api(`/workspaces/${encodeURIComponent(id)}/spend-limits`), {
    method: 'PUT',
    body: JSON.stringify(input),
  });
