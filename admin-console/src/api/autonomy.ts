import { api, apiFetch } from './client';

export interface AcceptancePolicy {
  auto: boolean;
  /** Names of automations; empty is all. */
  sources: string[];
  /** Globs; empty is all. */
  paths: string[];
  max_risk: 'low' | 'medium' | 'high';
  /** 0 is no limit, here and in max_total. */
  max_open: number;
  max_total: number;
  expires_at: string | null;
  accepted?: number;
  updated_by?: string;
}

export interface AutonomySettings {
  assigners: string[];
  reviewers: string[];
  daily_limit_usd: number;
  max_open_prs: number;
  /** Left out when saving, it stays as it is. */
  acceptance?: AcceptancePolicy;
}

export interface Proposal {
  id: string;
  source: string;
  title: string;
  body: string;
  files: string[];
  evidence: string;
  risk: 'low' | 'medium' | 'high';
  state: 'waiting' | 'accepted' | 'refused';
  waiting_for?: string;
  decided_by?: string;
  decided_at?: string;
  reason?: string;
  work_item_id?: string;
  created_at: string;
}

export interface LessonItem {
  lesson: {
    id: string;
    state: 'candidate' | 'active' | 'retired';
    kind: 'rejected' | 'corrected' | 'reverted' | 'stuck' | 'solved';
    lesson: string;
    evidence: string;
    evidence_url: string;
    retire_proposed?: '' | 'unused' | 'no_better';
    stats: {
      uses: number;
      passed: number;
      held_out: number;
      held_out_passed: number;
      merged_items: number;
    };
  };
  advice: '' | 'retire' | 'promote';
}

export interface Publication {
  work_item_id: string;
  pr_number?: number;
  pr_url?: string;
  state: 'pending' | 'open' | 'revising' | 'merged' | 'closed' | 'failed';
  ci_state?: string;
  aftermath?: string;
  last_error?: string;
  revisions: number;
  card: { why: string; risk_level: string };
}

export interface EngineOutage {
  engine: string;
  /** Two work items agree, so the whole workspace waits. */
  confirmed: boolean;
  until: string;
  reset_known: boolean;
  message: string;
  waiting: number;
}

const base = (id: string) => api(`/factories/${encodeURIComponent(id)}`);
const send = (method: string, body?: unknown): RequestInit => ({
  method,
  headers: { 'Content-Type': 'application/json' },
  body: body === undefined ? undefined : JSON.stringify(body),
});

export const getAutonomy = (id: string) =>
  apiFetch<{ settings: AutonomySettings; spent_today_usd: number }>(`${base(id)}/autonomy`);
export const saveAutonomy = (id: string, settings: AutonomySettings) =>
  apiFetch<{ settings: AutonomySettings }>(`${base(id)}/autonomy`, send('PUT', settings));
export const listProposals = (id: string) => apiFetch<{ items: Proposal[] }>(`${base(id)}/proposals`);
export const decideProposal = (id: string, proposal: string, state: 'accepted' | 'refused', reason: string) =>
  apiFetch<Proposal>(`${base(id)}/proposals/${encodeURIComponent(proposal)}`, send('PUT', { state, reason }));
export const listPublications = (id: string) =>
  apiFetch<{ items: Publication[] }>(`${base(id)}/publications`);
export const getReport = (id: string) => apiFetch<{ text: string }>(`${base(id)}/report`);
export const listLessons = (id: string) => apiFetch<{ items: LessonItem[] }>(`${base(id)}/lessons`);
export const decideLesson = (id: string, lesson: string, state: 'active' | 'retired', text?: string) =>
  apiFetch(`${base(id)}/lessons/${encodeURIComponent(lesson)}`, send('PUT', { state, lesson: text ?? '' }));
export const promoteLesson = (id: string, lesson: string) =>
  apiFetch<{ work_item_id: string }>(`${base(id)}/lessons/${encodeURIComponent(lesson)}/promote`, send('POST'));
export const listEngineOutages = (id: string) =>
  apiFetch<{ items: EngineOutage[] }>(`${base(id)}/engine-quota`);
export const clearEngineOutage = (id: string, engine: string) =>
  apiFetch(`${base(id)}/engine-quota/${encodeURIComponent(engine)}`, send('DELETE'));
