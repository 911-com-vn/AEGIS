import { api, apiFetch } from './client';
import type { ListResponse, NodeInfo } from './types';

export const listNodes = () =>
  apiFetch<ListResponse<NodeInfo>>(api('/nodes'));

export const setNodeActive = (id: string, active: boolean) =>
  apiFetch<NodeInfo>(api(`/nodes/${encodeURIComponent(id)}/active`), {
    method: 'POST',
    body: JSON.stringify({ active }),
  });

export const markNodeOffline = (id: string) =>
  apiFetch<NodeInfo>(api(`/nodes/${encodeURIComponent(id)}/offline`), {
    method: 'POST',
  });

export interface CRLInfo {
  configured: boolean;
  path?: string;
  last_checked_at?: string;
  count: number;
  serials: string[];
}

export interface NodeCertRevocation {
  serial_dec: string;
  serial_hex: string;
  node_id?: string;
  reason?: string;
  revoked_by: string;
  revoked_at: string;
}

export interface NodeRevocationsResponse {
  crl: CRLInfo;
  items: NodeCertRevocation[];
  storage: string;
}

export const listNodeRevocations = () =>
  apiFetch<NodeRevocationsResponse>(api('/nodes/revocations'));

export const revokeNodeCert = (input: { serial: string; node_id?: string; reason?: string }) =>
  apiFetch<NodeCertRevocation>(api('/nodes/revocations'), {
    method: 'POST',
    body: JSON.stringify(input),
  });

export const unrevokeNodeCert = (serial: string) =>
  apiFetch<{ deleted: boolean; serial_dec: string; serial_hex: string }>(
    api(`/nodes/revocations/${encodeURIComponent(serial)}`),
    { method: 'DELETE' },
  );

export const reloadNodeCRL = () =>
  apiFetch<NodeRevocationsResponse>(api('/nodes/revocations/reload'), {
    method: 'POST',
  });
