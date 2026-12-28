import { ApiError, api, apiFetch, useAuthStore } from './client';

export interface WorkItemMember {
  work_item_id: string;
  principal_id: string;
  role: string;
  added_by: string;
}

export interface WorkItemPrivacyState {
  work_item_id: string;
  visibility: 'workspace' | 'private' | string;
  trust_tier: 'standard' | 'low' | string;
  members: WorkItemMember[];
}

export interface TrustConstraints {
  tier?: string;
  disable_secret_export?: boolean;
  disable_prod_push?: boolean;
  force_approval_gate?: boolean;
  read_only_default?: boolean;
  [key: string]: unknown;
}

export interface WorkItemPrivacyResponse {
  privacy: WorkItemPrivacyState;
  constraints: TrustConstraints;
}

export const getWorkItemPrivacy = (workItemId: string) =>
  apiFetch<WorkItemPrivacyResponse>(
    api(`/work-items/${encodeURIComponent(workItemId)}/privacy`),
  );

export const updateWorkItemPrivacy = (
  workItemId: string,
  payload: { visibility: string; trust_tier: string; member_ids: string[] },
) =>
  apiFetch<WorkItemPrivacyResponse>(
    api(`/work-items/${encodeURIComponent(workItemId)}/privacy`),
    { method: 'PUT', body: JSON.stringify(payload) },
  );

export const listWorkItemDependencies = (workItemId: string) =>
  apiFetch<{ work_item_id: string; depends_on: string[] }>(
    api(`/work-items/${encodeURIComponent(workItemId)}/dependencies`),
  );

export const addWorkItemDependency = (workItemId: string, dependsOnId: string) =>
  apiFetch<{ work_item_id: string; depends_on: string[] }>(
    api(`/work-items/${encodeURIComponent(workItemId)}/dependencies`),
    { method: 'POST', body: JSON.stringify({ depends_on_id: dependsOnId }) },
  );

export const removeWorkItemDependency = (workItemId: string, depId: string) =>
  apiFetch<{ ok: boolean; depends_on: string[] }>(
    api(
      `/work-items/${encodeURIComponent(workItemId)}/dependencies/${encodeURIComponent(depId)}`,
    ),
    { method: 'DELETE' },
  );

export interface BudgetResumeDecision {
  can_resume: boolean;
  reason?: string;
  remaining_tenths?: number;
  resumed_at?: string;
}

export const resumeWorkItemBudget = (
  workItemId: string,
  spentTenths: number,
  newLimitTenths: number,
) =>
  apiFetch<BudgetResumeDecision>(
    api(`/work-items/${encodeURIComponent(workItemId)}/budget-resume`),
    {
      method: 'POST',
      body: JSON.stringify({
        spent_tenths: spentTenths,
        new_limit_tenths: newLimitTenths,
      }),
    },
  );

export interface SkillRevision {
  version: number;
  skill_name: string;
  workspace_id: string;
  content: string;
  change_note?: string;
  created_by?: string;
  created_at?: string;
}

export interface SkillEvalInput {
  id: string;
  workspace_id: string;
  skill_name: string;
  title: string;
  input_prompt: string;
  expected_assertions: string[];
  last_run_status?: 'pass' | 'fail' | string;
  last_run_output?: string;
  created_by?: string;
}

export interface WorkerInstructionRevision {
  version: number;
  factory_id: string;
  worker_name: string;
  content: string;
  change_note?: string;
  created_by?: string;
  created_at?: string;
}

export const listSkillRevisions = (skillName: string, workspaceId = 'ws_default') =>
  apiFetch<{ revisions: SkillRevision[] }>(
    api(
      `/skills/${encodeURIComponent(skillName)}/revisions?workspace_id=${encodeURIComponent(workspaceId)}`,
    ),
  );

export const saveSkillRevision = (
  skillName: string,
  payload: { workspace_id?: string; content: string; change_note?: string },
) =>
  apiFetch<{ revision: SkillRevision }>(
    api(`/skills/${encodeURIComponent(skillName)}/revisions`),
    { method: 'POST', body: JSON.stringify(payload) },
  );

export const restoreSkillRevision = (
  skillName: string,
  version: number,
  workspaceId = 'ws_default',
) =>
  apiFetch<{ revision: SkillRevision }>(
    api(
      `/skills/${encodeURIComponent(skillName)}/revisions/${version}/restore?workspace_id=${encodeURIComponent(workspaceId)}`,
    ),
    { method: 'POST' },
  );

export const listSkillEvalInputs = (skillName: string, workspaceId = 'ws_default') =>
  apiFetch<{ eval_inputs: SkillEvalInput[] }>(
    api(
      `/skills/${encodeURIComponent(skillName)}/eval-inputs?workspace_id=${encodeURIComponent(workspaceId)}`,
    ),
  );

export const saveSkillEvalInput = (
  skillName: string,
  payload: {
    workspace_id?: string;
    title: string;
    input_prompt: string;
    expected_assertions: string[];
  },
) =>
  apiFetch<{ eval_input: SkillEvalInput }>(
    api(`/skills/${encodeURIComponent(skillName)}/eval-inputs`),
    { method: 'POST', body: JSON.stringify(payload) },
  );

export const runSkillEvalInput = (
  skillName: string,
  evalId: string,
  candidateOutput: string,
) =>
  apiFetch<{ eval_input: SkillEvalInput; passed: boolean }>(
    api(
      `/skills/${encodeURIComponent(skillName)}/eval-inputs/${encodeURIComponent(evalId)}/run`,
    ),
    { method: 'POST', body: JSON.stringify({ candidate_output: candidateOutput }) },
  );

export const listWorkerInstructionRevisions = (factoryId: string, workerName: string) =>
  apiFetch<{ revisions: WorkerInstructionRevision[] }>(
    api(
      `/factories/${encodeURIComponent(factoryId)}/workers/${encodeURIComponent(workerName)}/revisions`,
    ),
  );

export async function exportFactoryZip(
  files: Record<string, string>,
): Promise<{ blob: Blob; secretsScrubbed: number }> {
  const token = useAuthStore.getState().token;
  const headers = new Headers({ 'Content-Type': 'application/json' });
  if (token) headers.set('Authorization', `Bearer ${token}`);
  const resp = await fetch(api('/factories/export-zip'), {
    method: 'POST',
    headers,
    body: JSON.stringify({ files }),
  });
  if (!resp.ok) {
    const body = await resp.text().catch(() => '');
    throw new ApiError(resp.status, `${resp.status} ${resp.statusText}: ${body}`);
  }
  const scrubbed = Number(resp.headers.get('X-AEGIS-Secrets-Scrubbed') ?? '0') || 0;
  const blob = await resp.blob();
  return { blob, secretsScrubbed: scrubbed };
}

export interface NodeProbeReport {
  node_id: string;
  engine: string;
  status: string;
  failure_class?: string;
  retryable: boolean;
  detail?: string;
  probed_at: string;
}

export const listNodeProbes = () =>
  apiFetch<{ probes: NodeProbeReport[] }>(api('/nodes/probes'));

export const reportNodeProbe = (
  nodeId: string,
  payload: {
    engine: string;
    status: string;
    failure_class?: string;
    retryable?: boolean;
    detail?: string;
  },
) =>
  apiFetch<{ probe: NodeProbeReport }>(
    api(`/nodes/${encodeURIComponent(nodeId)}/probes`),
    { method: 'POST', body: JSON.stringify(payload) },
  );

export interface ChatConnectorBinding {
  id: string;
  workspace_id: string;
  provider: string;
  external_channel_id: string;
  factory_id?: string;
  enabled: boolean;
  allow_gate_decisions: boolean;
  created_by: string;
  created_at: string;
}

export const listChatConnectors = () =>
  apiFetch<{ bindings: ChatConnectorBinding[] }>(api('/connectors/chat'));

export const createChatConnector = (payload: {
  workspace_id?: string;
  provider: string;
  external_channel_id: string;
  factory_id?: string;
  allow_gate_decisions?: boolean;
}) =>
  apiFetch<{ binding: ChatConnectorBinding }>(api('/connectors/chat'), {
    method: 'POST',
    body: JSON.stringify(payload),
  });
