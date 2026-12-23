import { api, apiFetch, useAuthStore } from './client';
import type { ListResponse, RunSummary } from './types';

export const listRuns = () => apiFetch<ListResponse<RunSummary>>(api('/runs'));

export const getRun = (id: string) => apiFetch<RunSummary>(api('/runs/' + id));

export interface DispatchRunInput {
  workspace_id: string;
  engine: string;
  model?: string;
  reasoning_level?: string;
  prompt: string;
  profile?: string;
  session_id?: string;
  task_id?: string;
  budget_usd?: number;
  runner_labels?: string[];
  context?: Record<string, unknown>;
}

export interface DispatchRunResponse {
  run_id: string;
  task_id?: string;
  status: string;
  lane?: string;
}

export const dispatchRun = (input: DispatchRunInput) => {
  const idem = `ui-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
  return apiFetch<DispatchRunResponse>(api('/runs'), {
    method: 'POST',
    headers: { 'Idempotency-Key': idem },
    body: JSON.stringify(input),
  });
};

// runStreamURL feeds a browser EventSource, which cannot set headers — the
// gateway accepts the bearer in the access_token query parameter, so the
// live SSE stream authenticates the same way the REST calls do.
export const runStreamURL = (id: string) => {
  const token = useAuthStore.getState().token;
  const q = token ? '?access_token=' + encodeURIComponent(token) : '';
  return api('/runs/' + id + '/events') + q;
};
