import { api, apiFetch } from './client';
import type { ListResponse, RunSummary } from './types';

export const listRuns = () => apiFetch<ListResponse<RunSummary>>(api('/runs'));

export const getRun = (id: string) => apiFetch<RunSummary>(api('/runs/' + id));

export const runStreamURL = (id: string) => api('/runs/' + id + '/events');
