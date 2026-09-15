import { api, apiFetch, useAuthStore } from './client';
import type { ListResponse, RunSummary } from './types';

export const listRuns = () => apiFetch<ListResponse<RunSummary>>(api('/runs'));

export const getRun = (id: string) => apiFetch<RunSummary>(api('/runs/' + id));

// runStreamURL feeds a browser EventSource, which cannot set headers — the
// gateway accepts the bearer in the access_token query parameter, so the
// live SSE stream authenticates the same way the REST calls do.
export const runStreamURL = (id: string) => {
  const token = useAuthStore.getState().token;
  const q = token ? '?access_token=' + encodeURIComponent(token) : '';
  return api('/runs/' + id + '/events') + q;
};
