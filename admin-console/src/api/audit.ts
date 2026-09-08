import { api, apiFetch } from './client';
import type { AuditEvent, ListResponse } from './types';

export interface AuditQuery {
  q?: string;
  actor?: string;
  workspace?: string;
  since?: string;
  until?: string;
}

export const searchAudit = (q: AuditQuery = {}) => {
  const usp = new URLSearchParams();
  if (q.q) usp.set('q', q.q);
  if (q.actor) usp.set('actor', q.actor);
  if (q.workspace) usp.set('workspace', q.workspace);
  if (q.since) usp.set('since', q.since);
  if (q.until) usp.set('until', q.until);
  const qs = usp.toString();
  return apiFetch<ListResponse<AuditEvent>>(api(`/audit${qs ? `?${qs}` : ''}`));
};
