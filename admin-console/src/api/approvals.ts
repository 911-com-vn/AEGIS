import { api, apiFetch } from './client';
import type { Approval, ApprovalState, ListResponse } from './types';

export const listApprovals = (state?: ApprovalState) =>
  apiFetch<ListResponse<Approval>>(
    api(`/approvals${state ? `?state=${encodeURIComponent(state)}` : ''}`),
  );

export const getApproval = (id: string) =>
  apiFetch<Approval>(api(`/approvals/${id}`));

export const decideApproval = (id: string, decision: 'approve' | 'deny', reason: string) =>
  apiFetch<Approval>(api(`/approvals/${id}/decision`), {
    method: 'POST',
    body: JSON.stringify({ decision, reason }),
  });
