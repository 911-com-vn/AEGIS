import { api, apiFetch } from './client';
import type { ListResponse, Workspace } from './types';

export const listWorkspaces = () =>
  apiFetch<ListResponse<Workspace>>(api('/workspaces'));

export const registerWorkspace = (input: { id: string; display_name: string; datasource_id: string }) =>
  apiFetch<Workspace>(api('/workspaces'), {
    method: 'POST',
    body: JSON.stringify(input),
  });
