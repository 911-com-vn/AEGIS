import { api, apiFetch } from './client';

export interface ServiceToken {
  id: string;
  name: string;
  prefix: string;
  created_at: string;
  expires_at: string;
  last_used_at?: string;
  revoked_at?: string;
}

/** `token` is the secret; the gateway sends it only once. */
export type IssuedServiceToken = ServiceToken & { token: string };

export interface ServiceAssignment {
  target_kind: 'factory' | 'automation';
  target_id: string;
  account_id: string;
}

export interface ServiceAccount {
  id: string;
  workspace_id: string;
  name: string;
  scopes: string[];
  factory_id?: string;
  state: 'active' | 'disabled' | 'revoked';
  expires_at?: string;
  spend_limit_usd: number | null;
  spent_usd: number;
  created_by: string;
  created_at: string;
  last_used_at?: string;
  blocked?: string;
  tokens: ServiceToken[];
  assignments: ServiceAssignment[];
}

export interface CreateServiceAccountInput {
  workspace_id?: string;
  name: string;
  scopes: string[];
  factory_id?: string;
  expires_at?: string;
  spend_limit_usd?: number;
  token?: { name?: string; expires_in_days?: number };
}

export interface UpdateServiceAccountInput {
  state?: ServiceAccount['state'];
  scopes?: string[];
  spend_limit_usd?: number;
  no_spend_limit?: boolean;
}

const base = '/service-accounts';
const one = (id: string) => `${base}/${encodeURIComponent(id)}`;
const send = (method: string, body?: unknown) => ({
  method,
  body: body === undefined ? undefined : JSON.stringify(body),
});

export const listServiceAccounts = (workspaceId?: string) =>
  apiFetch<{ items: ServiceAccount[]; workspace_id: string; scopes: string[] }>(
    api(base + (workspaceId ? `?workspace_id=${encodeURIComponent(workspaceId)}` : '')),
  );

export const createServiceAccount = (input: CreateServiceAccountInput) =>
  apiFetch<{ account: ServiceAccount; token?: IssuedServiceToken }>(api(base), send('POST', input));

export const updateServiceAccount = (id: string, input: UpdateServiceAccountInput) =>
  apiFetch<ServiceAccount>(api(one(id)), send('PATCH', input));

export const createServiceToken = (id: string, input: { name?: string; expires_in_days?: number }) =>
  apiFetch<IssuedServiceToken>(api(`${one(id)}/tokens`), send('POST', input));

export const rotateServiceToken = (id: string, tokenId: string) =>
  apiFetch<IssuedServiceToken>(api(`${one(id)}/tokens/${encodeURIComponent(tokenId)}/rotate`), send('POST'));

export const revokeServiceToken = (id: string, tokenId: string) =>
  apiFetch<void>(api(`${one(id)}/tokens/${encodeURIComponent(tokenId)}`), send('DELETE'));

/** An empty account_id takes the assignment away. */
export const assignServiceAccount = (input: ServiceAssignment) =>
  apiFetch<ServiceAssignment>(api(`${base}/assignments`), send('PUT', input));
