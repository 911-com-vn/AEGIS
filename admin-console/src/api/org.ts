import { api, apiFetch } from './client';

export interface WorkspaceMembership {
  id: string;
  workspace_id: string;
  principal_kind: 'human' | 'agent' | string;
  principal_id: string;
  role: 'owner' | 'admin' | 'operator' | 'viewer' | string;
  status: 'pending' | 'active' | 'suspended' | string;
  added_by?: string;
  created_at: string;
  updated_at: string;
}

export interface OrgTeam {
  id: string;
  workspace_id: string;
  slug: string;
  name: string;
  description?: string;
  dept_id?: string;
  default_resource_visibility: 'workspace_open' | 'team_private' | string;
  created_by?: string;
  archived_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface OrgTeamMember {
  id: string;
  workspace_id: string;
  team_id: string;
  principal_kind: 'human' | 'agent' | string;
  principal_id: string;
  role: 'lead' | 'member' | string;
  added_by?: string;
  created_at: string;
}

export const listWorkspaceMembers = (wsId: string) =>
  apiFetch<{ workspace_id: string; members: WorkspaceMembership[] }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/members`),
  );

export const upsertWorkspaceMember = (
  wsId: string,
  principalId: string,
  payload: { principal_kind?: string; role: string; status?: string },
) =>
  apiFetch<{ member: WorkspaceMembership }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/members/${encodeURIComponent(principalId)}`),
    { method: 'PUT', body: JSON.stringify(payload) },
  );

export const removeWorkspaceMember = (wsId: string, principalId: string) =>
  apiFetch<{ ok: boolean }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/members/${encodeURIComponent(principalId)}`),
    { method: 'DELETE' },
  );

export const listWorkspaceTeams = (wsId: string, includeArchived = false) =>
  apiFetch<{ workspace_id: string; teams: OrgTeam[] }>(
    api(
      `/workspaces/${encodeURIComponent(wsId)}/teams${includeArchived ? '?include_archived=true' : ''}`,
    ),
  );

export const createWorkspaceTeam = (
  wsId: string,
  payload: {
    name: string;
    slug?: string;
    description?: string;
    default_resource_visibility?: 'workspace_open' | 'team_private';
  },
) =>
  apiFetch<{ team: OrgTeam }>(api(`/workspaces/${encodeURIComponent(wsId)}/teams`), {
    method: 'POST',
    body: JSON.stringify(payload),
  });

export const archiveWorkspaceTeam = (wsId: string, teamId: string) =>
  apiFetch<{ ok: boolean }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/teams/${encodeURIComponent(teamId)}`),
    { method: 'DELETE' },
  );

export const listTeamMembers = (wsId: string, teamId: string) =>
  apiFetch<{ team_id: string; members: OrgTeamMember[] }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/teams/${encodeURIComponent(teamId)}/members`),
  );

export const upsertTeamMember = (
  wsId: string,
  teamId: string,
  payload: { principal_id: string; principal_kind?: string; role: 'lead' | 'member' },
) =>
  apiFetch<{ member: OrgTeamMember }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/teams/${encodeURIComponent(teamId)}/members`),
    { method: 'POST', body: JSON.stringify(payload) },
  );

export const removeTeamMember = (wsId: string, teamId: string, principalId: string) =>
  apiFetch<{ ok: boolean }>(
    api(
      `/workspaces/${encodeURIComponent(wsId)}/teams/${encodeURIComponent(teamId)}/members/${encodeURIComponent(principalId)}`,
    ),
    { method: 'DELETE' },
  );

// ---- Wave Org-2: Scoped Permission Grants & Agent Interaction Policies ----

export interface PermissionDefinition {
  key: string;
  group: string;
  description: string;
  default_for_agent: boolean;
  high_privilege: boolean;
}

export interface PermissionGrant {
  id: string;
  workspace_id: string;
  principal_kind: string;
  principal_id: string;
  permission_key: string;
  scope: Record<string, unknown>;
  granted_by?: string;
  created_at: string;
  updated_at: string;
}

export interface InteractionPolicy {
  workspace_id: string;
  agent_id: string;
  overrides: Record<string, boolean>;
  effective: Record<string, boolean>;
  updated_by?: string;
  updated_at?: string;
}

export const getPermissionCatalog = () =>
  apiFetch<{ permissions: PermissionDefinition[]; interaction_keys: string[] }>(
    api('/permission-catalog'),
  );

export const listPrincipalGrants = (wsId: string, principalId: string) =>
  apiFetch<{ workspace_id: string; principal_id: string; grants: PermissionGrant[] }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/principals/${encodeURIComponent(principalId)}/grants`),
  );

export const upsertPrincipalGrant = (
  wsId: string,
  principalId: string,
  payload: { permission_key: string; principal_kind?: string; scope?: Record<string, unknown> },
) =>
  apiFetch<{ grant: PermissionGrant }>(
    api(`/workspaces/${encodeURIComponent(wsId)}/principals/${encodeURIComponent(principalId)}/grants`),
    { method: 'PUT', body: JSON.stringify(payload) },
  );

export const revokePrincipalGrant = (wsId: string, principalId: string, permKey: string) =>
  apiFetch<{ ok: boolean }>(
    api(
      `/workspaces/${encodeURIComponent(wsId)}/principals/${encodeURIComponent(principalId)}/grants/${encodeURIComponent(permKey)}`,
    ),
    { method: 'DELETE' },
  );

export const getAgentInteractionPolicy = (wsId: string, agentId: string) =>
  apiFetch<{ policy: InteractionPolicy }>(
    api(
      `/workspaces/${encodeURIComponent(wsId)}/agents/${encodeURIComponent(agentId)}/interaction-permissions`,
    ),
  );

export const patchAgentInteractionPolicy = (
  wsId: string,
  agentId: string,
  overrides: Record<string, boolean | null>,
) =>
  apiFetch<{ policy: InteractionPolicy }>(
    api(
      `/workspaces/${encodeURIComponent(wsId)}/agents/${encodeURIComponent(agentId)}/interaction-permissions`,
    ),
    { method: 'PATCH', body: JSON.stringify({ overrides }) },
  );
