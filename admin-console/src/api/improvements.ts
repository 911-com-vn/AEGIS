import { api, apiFetch } from './client';

export interface ImprovementSummary {
  id: string;
  worker_slug: string;
  target?: string;
  mode?: string;
  status: string;
  failure_count: number;
  pr_url?: string | null;
  approval_id?: string | null;
  created_at: string;
}

export function listImprovements(factoryId: string, status = '') {
  const params = status ? `?status=${encodeURIComponent(status)}` : '';
  return apiFetch<{ items: ImprovementSummary[]; next_cursor?: string | null }>(
    api(`/factories/${encodeURIComponent(factoryId)}/improvements${params}`),
  );
}

export function getImprovement(id: string) {
  return apiFetch<ImprovementSummary & { regressions?: unknown[]; diff_patch?: string }>(
    api(`/improvements/${encodeURIComponent(id)}`),
  );
}

export function runImprovementNow(factoryId: string) {
  return apiFetch<{ proposals?: ImprovementSummary[] }>(
    api(`/factories/${encodeURIComponent(factoryId)}/improvements`),
    { method: 'POST', body: JSON.stringify({ trigger: 'manual' }) },
  );
}
