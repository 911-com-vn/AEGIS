import { api, apiFetch } from './client';
import type { ListResponse, NodeInfo } from './types';

export const listNodes = () =>
  apiFetch<ListResponse<NodeInfo>>(api('/nodes'));
