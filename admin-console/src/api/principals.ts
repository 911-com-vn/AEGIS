import { api, apiFetch } from './client';
import type { CapabilityTokenRecord, ListResponse, Principal, PrincipalKind, RiskClass } from './types';

export interface CreatePrincipalInput {
  id: string;
  kind: PrincipalKind;
  display_name: string;
  email?: string;
  dept_id?: string;
  workspaces?: string[];
  flags?: string[];
}

export interface DelegateTokenInput {
  workspace_id: string;
  scope: string[];
  risk_class: RiskClass;
  ttl_seconds: number;
  max_depth: number;
  parent_token_id?: string;
}

export interface BoundConnector {
  connector_id: string;
  owner_user_id: string;
}

export const listPrincipals = () =>
  apiFetch<ListResponse<Principal> & { storage?: string }>(api('/principals'));

export const createPrincipal = (input: CreatePrincipalInput) =>
  apiFetch<Principal>(api('/principals'), {
    method: 'POST',
    body: JSON.stringify(input),
  });

export const suspendPrincipal = (id: string, reason: string) =>
  apiFetch<Principal>(api(`/principals/${encodeURIComponent(id)}/suspend`), {
    method: 'POST',
    body: JSON.stringify({ reason }),
  });

export const unsuspendPrincipal = (id: string, reason = '') =>
  apiFetch<Principal>(api(`/principals/${encodeURIComponent(id)}/unsuspend`), {
    method: 'POST',
    body: JSON.stringify({ reason }),
  });

export const grantFlag = (id: string, flag: string) =>
  apiFetch<Principal>(api(`/principals/${encodeURIComponent(id)}/flags`), {
    method: 'POST',
    body: JSON.stringify({ flag }),
  });

export const revokeFlag = (id: string, flag: string, confirmSelf = false) =>
  apiFetch<Principal>(
    api(`/principals/${encodeURIComponent(id)}/flags/${encodeURIComponent(flag)}${confirmSelf ? '?confirm=1' : ''}`),
    { method: 'DELETE' },
  );

export const updatePrincipalRolesTags = (id: string, roles: string[], tags: string[]) =>
  apiFetch<Principal>(api(`/principals/${encodeURIComponent(id)}/roles-tags`), {
    method: 'PUT',
    body: JSON.stringify({ roles, tags }),
  });

export const listPrincipalTokens = (id: string) =>
  apiFetch<ListResponse<CapabilityTokenRecord> & { storage?: string }>(
    api(`/principals/${encodeURIComponent(id)}/tokens`),
  );

export const delegatePrincipalToken = (id: string, input: DelegateTokenInput) =>
  apiFetch<{ record: CapabilityTokenRecord; token: string }>(
    api(`/principals/${encodeURIComponent(id)}/delegate`),
    {
      method: 'POST',
      body: JSON.stringify(input),
    },
  );

export const revokePrincipalToken = (principalId: string, tokenId: string) =>
  apiFetch<CapabilityTokenRecord>(
    api(`/principals/${encodeURIComponent(principalId)}/tokens/${encodeURIComponent(tokenId)}`),
    { method: 'DELETE' },
  );

export const checkAccountSwitch = (nextUserId: string, bound: BoundConnector[]) =>
  apiFetch<{ blocked: boolean; reason?: string }>(api('/principals/switch-check'), {
    method: 'POST',
    body: JSON.stringify({ next_user_id: nextUserId, bound }),
  });
