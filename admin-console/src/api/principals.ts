import { api, apiFetch } from './client';
import type { ListResponse, Principal } from './types';

export const listPrincipals = () =>
  apiFetch<ListResponse<Principal>>(api('/principals'));

export const suspendPrincipal = (id: string, reason: string) =>
  apiFetch<Principal>(api(`/principals/${id}/suspend`), {
    method: 'POST',
    body: JSON.stringify({ reason }),
  });

export const grantFlag = (id: string, flag: string) =>
  apiFetch<Principal>(api(`/principals/${id}/flags`), {
    method: 'POST',
    body: JSON.stringify({ flag }),
  });

export const revokeFlag = (id: string, flag: string) =>
  apiFetch<Principal>(api(`/principals/${id}/flags/${encodeURIComponent(flag)}`), {
    method: 'DELETE',
  });
