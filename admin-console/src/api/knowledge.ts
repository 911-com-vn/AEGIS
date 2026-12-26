import { api, apiFetch } from './client';

export interface KnowledgeRecordItem {
  id: number;
  workspace_id: string;
  vault: 'chat' | 'skill' | 'wiki' | 'codegraph' | string;
  body: string;
  source?: string;
  confidence: number;
  token_count: number;
  created_at: string;
}

export const listKnowledgeRecords = (params?: {
  workspace_id?: string;
  vault?: string;
  q?: string;
  limit?: number;
}) => {
  const qs = new URLSearchParams();
  if (params?.workspace_id) qs.set('workspace_id', params.workspace_id);
  if (params?.vault && params.vault !== 'all') qs.set('vault', params.vault);
  if (params?.q) qs.set('q', params.q);
  if (params?.limit) qs.set('limit', String(params.limit));
  const suffix = qs.toString() ? `?${qs.toString()}` : '';
  return apiFetch<{ items: KnowledgeRecordItem[]; storage: string }>(
    api(`/knowledge/records${suffix}`),
  );
};

export interface PolicyConfigDoc {
  path: string;
  exists: boolean;
  content: string;
  write_enabled: boolean;
}

export const getPolicyConfig = (kind: 'interceptors' | 'routing') =>
  apiFetch<PolicyConfigDoc>(api(`/system/${kind}`));

export const savePolicyConfig = (kind: 'interceptors' | 'routing', content: string) =>
  apiFetch<{ ok: boolean; path: string }>(api(`/system/${kind}`), {
    method: 'PUT',
    body: JSON.stringify({ content }),
  });
