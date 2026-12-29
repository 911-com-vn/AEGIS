import { api, apiFetch, useAuthStore } from './client';
import type { ListResponse, RunSummary } from './types';

export const listRuns = () => apiFetch<ListResponse<RunSummary>>(api('/runs'));

export const searchRuns = (q: string) =>
  apiFetch<ListResponse<RunSummary>>(api(`/runs/search?q=${encodeURIComponent(q)}`));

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

export const steerRun = (id: string, text: string) =>
  apiFetch<{ run_id: string; delivered: boolean }>(api(`/runs/${id}/steer`), {
    method: 'POST',
    body: JSON.stringify({ text }),
  });

export interface CancelRunResponse {
  run_id: string;
  status: string;
  cancelled: boolean;
  already_terminal: boolean;
  cancelled_by?: string;
  /** Runs its agent had started, stopped along with it. */
  children_cancelled?: string[];
}

/** What to tell the user after cancelling a live run. */
export function cancelledMessage(res: CancelRunResponse): string {
  const n = res.children_cancelled?.length ?? 0;
  const also = n === 0 ? '' : ` and ${n} run${n === 1 ? '' : 's'} it started`;
  return `Cancelled run ${res.run_id}${also}`;
}

export const cancelRun = (id: string) =>
  apiFetch<CancelRunResponse>(api(`/runs/${encodeURIComponent(id)}/cancel`), {
    method: 'POST',
  });

export interface AttentionSummary {
  items: Array<{
    id: string;
    kind: string;
    title: string;
    summary: string;
    target_href: string;
  }>;
  counts: { approvals: number; failed_runs: number; alerts?: number; total: number };
}

export const getAttention = () => apiFetch<AttentionSummary>(api('/attention'));

export interface FollowupItem {
  id: string;
  run_id: string;
  text: string;
  author?: string;
  created_at: string;
}

export const listFollowups = (runId: string) =>
  apiFetch<{ items: FollowupItem[] }>(api(`/runs/${runId}/followups`));

export const enqueueFollowup = (runId: string, text: string, busyMode: 'queue' | 'steer' | 'interrupt') =>
  apiFetch<{ item: FollowupItem; busy_mode: string }>(api(`/runs/${runId}/followups`), {
    method: 'POST',
    body: JSON.stringify({ text, busy_mode: busyMode }),
  });

export const cancelFollowup = (runId: string, itemId: string) =>
  apiFetch<{ cancelled: boolean }>(api(`/runs/${runId}/followups/${itemId}`), {
    method: 'DELETE',
  });

// runStreamURL feeds a browser EventSource, which cannot set headers — the
// gateway accepts the bearer in the access_token query parameter, so the
// live SSE stream authenticates the same way the REST calls do.
export const runStreamURL = (id: string) => {
  const token = useAuthStore.getState().token;
  const q = token ? '?access_token=' + encodeURIComponent(token) : '';
  return api('/runs/' + id + '/events') + q;
};
