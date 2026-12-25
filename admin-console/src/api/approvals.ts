import { api, apiFetch } from './client';
import type { Approval, ApprovalState, ListResponse, RiskClass } from './types';

type RawApproval = Record<string, unknown>;

function pickString(raw: RawApproval, ...keys: string[]): string {
  for (const k of keys) {
    const v = raw[k];
    if (typeof v === 'string' && v.length > 0) return v;
  }
  return '';
}

/**
 * Normalizes both Go's PascalCase `capability.Approval` JSON (`ID`,
 * `WorkspaceID`, `RiskClass`, `Payload`, `State`, …) and snake_case fixtures
 * into the canonical `Approval` shape expected by the Admin Console.
 */
export function normalizeApproval(raw: RawApproval): Approval {
  const principalId = pickString(raw, 'principal_id', 'PrincipalID');
  const rawChain = raw.authority_chain ?? raw.AuthorityChain;
  let authorityChain: string[] = [];
  if (Array.isArray(rawChain)) {
    authorityChain = rawChain.filter((x): x is string => typeof x === 'string' && x.length > 0);
  } else if (principalId) {
    authorityChain = [principalId];
  }

  const rawPayload = raw.payload ?? raw.Payload;
  const payload =
    rawPayload && typeof rawPayload === 'object' && !Array.isArray(rawPayload)
      ? (rawPayload as Record<string, unknown>)
      : {};

  const decisionAt = pickString(raw, 'decision_at', 'DecisionAt');
  const cleanDecisionAt =
    decisionAt && !decisionAt.startsWith('0001-01-01') ? decisionAt : undefined;

  return {
    id: pickString(raw, 'id', 'ID'),
    task_id: pickString(raw, 'task_id', 'TaskID') || undefined,
    run_id: pickString(raw, 'run_id', 'RunID') || undefined,
    workspace_id: pickString(raw, 'workspace_id', 'WorkspaceID'),
    principal_id: principalId,
    action: pickString(raw, 'action', 'Action'),
    risk_class: (pickString(raw, 'risk_class', 'RiskClass') || 'write.shared') as RiskClass,
    state: (pickString(raw, 'state', 'State') || 'pending') as ApprovalState,
    authority_chain: authorityChain,
    payload,
    created_at: pickString(raw, 'created_at', 'CreatedAt'),
    expires_at: pickString(raw, 'expires_at', 'ExpiresAt'),
    decision_by: pickString(raw, 'decision_by', 'DecisionBy') || undefined,
    decision_at: cleanDecisionAt,
    decision_reason: pickString(raw, 'decision_reason', 'DecisionReason') || undefined,
  };
}

export const listApprovals = async (state?: ApprovalState): Promise<ListResponse<Approval>> => {
  const res = await apiFetch<{ items?: RawApproval[] | null }>(
    api(`/approvals${state ? `?state=${encodeURIComponent(state)}` : ''}`),
  );
  const rawItems = Array.isArray(res?.items) ? res.items : [];
  return { items: rawItems.map(normalizeApproval) };
};

export const getApproval = async (id: string): Promise<Approval> => {
  const raw = await apiFetch<RawApproval>(api(`/approvals/${encodeURIComponent(id)}`));
  return normalizeApproval(raw);
};

export const decideApproval = async (
  id: string,
  decision: 'approve' | 'deny',
  reason: string,
  optionId?: string,
): Promise<Approval> => {
  const raw = await apiFetch<RawApproval>(api(`/approvals/${encodeURIComponent(id)}/decision`), {
    method: 'POST',
    body: JSON.stringify({
      decision,
      reason,
      ...(optionId ? { option_id: optionId } : {}),
    }),
  });
  return normalizeApproval(raw);
};
