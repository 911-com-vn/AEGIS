import { api, apiFetch } from './client';

export type MakerKind = 'human' | 'agent' | 'system';

export interface Decision {
  id: number;
  factory_id: string;
  work_item_id: string;
  about?: number;
  decision: string;
  reasoning: string;
  context: string;
  outcome: string;
  made_by_kind: MakerKind;
  made_by: string;
  link: string;
  created_at: string;
}

/** A decision with everything that was said about it later. */
export interface DecisionThread extends Decision {
  later: Decision[];
}

export interface DecisionFilter {
  factory_id?: string;
  work_item_id?: string;
  made_by_kind?: MakerKind | '';
  q?: string;
  before?: number;
}

export interface NewDecision {
  factory_id?: string;
  about?: number;
  decision: string;
  reasoning?: string;
  outcome?: string;
  link?: string;
}

const base = (ws: string) => api(`/workspaces/${encodeURIComponent(ws)}/decisions`);

export function listDecisions(ws: string, filter: DecisionFilter) {
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(filter)) if (value) query.set(key, String(value));
  return apiFetch<{ items: DecisionThread[]; next_before?: number }>(`${base(ws)}?${query}`);
}

export const addDecision = (ws: string, body: NewDecision) =>
  apiFetch<{ id: number }>(base(ws), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
