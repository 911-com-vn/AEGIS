import { api } from './client';
import type { ListResponse, RunSummary } from './types';

export const listRuns = () =>
  fetch(api('/runs'), { headers: { Accept: 'application/json' } }).then(async (r) => {
    if (!r.ok) throw new Error(`${r.status}`);
    return (await r.json()) as ListResponse<RunSummary>;
  });

export const getRun = (id: string) =>
  fetch(api(`/runs/${id}`), { headers: { Accept: 'application/json' } }).then(async (r) => {
    if (!r.ok) throw new Error(`${r.status}`);
    return (await r.json()) as RunSummary;
  });

// SSE event-stream URL; consumer opens EventSource directly.
export const runStreamURL = (id: string) => `${api(`/runs/${id}/events`)}`;
