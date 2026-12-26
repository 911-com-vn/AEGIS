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
