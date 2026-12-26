import { api, apiFetch } from './client';

export interface ImprovementSummary {
  id: string;
  workspace_id?: string;
  factory_id?: string;
  worker_slug: string;
  target?: string;
  mode?: string;
  trigger?: string;
  status: string;
  title?: string;
  summary_md?: string;
  proposal_md?: string;
  diff_patch?: string;
  files_changed?: string[];
  benchmark_run_id?: string;
  regression_section?: string;
  failure_count: number;
  run_id?: string;
  pr_url?: string | null;
  pr_number?: number;
  pr_repo?: string;
  pr_branch?: string;
  approval_id?: string | null;
  reviewer_type?: string;
  decided_by?: string;
  decided_at?: string | null;
  decision_reason?: string;
  failure_reason?: string;
  created_at: string;
  updated_at?: string;
}

export interface ImprovementFailure {
  scorer_result_id: string;
  work_item_id?: string;
  run_id?: string;
  worker_slug?: string;
  scorer_slug: string;
  classification?: string;
  score: number;
  reasoning?: string;
  passed: boolean;
  status: string;
  is_current: boolean;
  created_at: string;
  completed_at?: string;
}

export interface ImprovementDetailResponse {
  proposal: ImprovementSummary;
  regressions?: ImprovementFailure[];
  regression_section?: string;
  approval_id?: string;
  diff_patch?: string;
  decision_blocked?: '' | 'self_approval' | 'reviewer_not_eligible';
}

export function listImprovements(factoryId: string, status = '') {
  const params = status ? `?status=${encodeURIComponent(status)}` : '';
  return apiFetch<{ items: ImprovementSummary[]; next_cursor?: string | null }>(
    api(`/factories/${encodeURIComponent(factoryId)}/improvements${params}`),
  );
}

export function getImprovement(id: string) {
  return apiFetch<ImprovementDetailResponse>(
    api(`/improvements/${encodeURIComponent(id)}`),
  );
}

export function runImprovementNow(factoryId: string) {
  return apiFetch<{ proposals?: ImprovementSummary[]; run_ids?: string[] }>(
    api(`/factories/${encodeURIComponent(factoryId)}/improvements`),
    { method: 'POST', body: JSON.stringify({ trigger: 'manual' }) },
  );
}
