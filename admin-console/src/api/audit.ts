import { api, apiFetch } from './client';
import type { AuditEvent, ListResponse } from './types';

export interface AuditQuery {
  q?: string;
  actor?: string;
  workspace?: string;
  action?: string;
  outcome?: string;
  since?: string;
  until?: string;
  limit?: number;
}

export interface AuditVerifyResult {
  ok: boolean;
  checked: number;
  broken_at: number;
  broken_id?: string;
  expected_hash?: string;
  actual_hash?: string;
  verified_at: string;
}

export const searchAudit = (q: AuditQuery = {}) => {
  const usp = new URLSearchParams();
  if (q.q) usp.set('q', q.q);
  if (q.actor) usp.set('actor', q.actor);
  if (q.workspace) usp.set('workspace', q.workspace);
  if (q.action) usp.set('action', q.action);
  if (q.outcome && q.outcome !== 'all') usp.set('outcome', q.outcome);
  if (q.since) usp.set('since', q.since);
  if (q.until) usp.set('until', q.until);
  if (q.limit && q.limit > 0) usp.set('limit', String(q.limit));
  const qs = usp.toString();
  return apiFetch<ListResponse<AuditEvent>>(api(`/audit${qs ? `?${qs}` : ''}`));
};

export const verifyAuditChain = (limit = 5000) =>
  apiFetch<AuditVerifyResult>(api(`/audit/verify?limit=${encodeURIComponent(String(limit))}`));
