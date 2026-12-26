import { api, apiFetch } from './client';

// --- F17-Δ13 #151: Relay fence token ---
export interface FenceResult {
  node_id: string;
  gateway_id: string;
  fence_token: number;
}

export const bumpNodeFence = (nodeId: string, gatewayId = 'gateway-primary') =>
  apiFetch<FenceResult>(api(`/system/fences/${encodeURIComponent(nodeId)}`), {
    method: 'POST',
    body: JSON.stringify({ gateway_id: gatewayId }),
  });

// --- F17-Δ4/Δ5: Immutable skill library ---
export interface SkillRevision {
  skill_id: string;
  revision: number;
  sha256: string;
  path?: string;
  created_at?: string;
}

export interface InstalledSkill {
  agent_id: string;
  skill_id: string;
  revision: number;
  installed_sha256?: string;
  installed_at?: string;
}

export const listSkillLibrary = () =>
  apiFetch<{ items: SkillRevision[]; installs: InstalledSkill[]; storage?: string }>(
    api('/skills/library'),
  );

export const publishSkill = (input: {
  skill_id: string;
  content: string;
  source_repo?: string;
  commit_sha?: string;
}) =>
  apiFetch<{ item: SkillRevision; storage?: string }>(api('/skills/library'), {
    method: 'POST',
    body: JSON.stringify(input),
  });

export const installSkill = (
  skillId: string,
  input: { agent_id: string; revision?: number; local_sha256?: string },
) =>
  apiFetch<{ install: InstalledSkill; storage?: string }>(
    api(`/skills/library/${encodeURIComponent(skillId)}/install`),
    {
      method: 'POST',
      body: JSON.stringify(input),
    },
  );

// --- F17-Δ8 #86: Branch claims ---
export interface BranchClaim {
  id: string;
  repo: string;
  branch: string;
  owner_run_id: string;
  claimed_at?: string;
}

export const listBranchClaims = () =>
  apiFetch<{ items: BranchClaim[]; storage?: string }>(api('/branch-claims'));

export const claimBranch = (input: { repo: string; branch: string; owner_run_id: string }) =>
  apiFetch<{ item: BranchClaim; storage?: string }>(api('/branch-claims'), {
    method: 'POST',
    body: JSON.stringify(input),
  });

export const releaseBranchClaim = (id: string) =>
  apiFetch<{ deleted: boolean; storage?: string }>(
    api(`/branch-claims/${encodeURIComponent(id)}`),
    { method: 'DELETE' },
  );

// --- F17-Δ9 #56: Plugin consent ---
export const checkPluginConsent = (id: string, version: string) =>
  apiFetch<{ allowed: boolean }>(
    api(`/plugins/consent/${encodeURIComponent(id)}/${encodeURIComponent(version)}`),
  );

export const grantPluginConsent = (id: string, version: string) =>
  apiFetch<{ allowed: boolean }>(
    api(`/plugins/consent/${encodeURIComponent(id)}/${encodeURIComponent(version)}`),
    { method: 'POST' },
  );

// --- F17-Δ9 #70 / F19: Automation cron calendar preview ---
export const previewAutomationCalendar = (params: {
  expr: string;
  id?: string;
  count?: number;
  spread_sec?: number;
}) => {
  const usp = new URLSearchParams();
  usp.set('expr', params.expr);
  if (params.id) usp.set('id', params.id);
  if (params.count) usp.set('count', String(params.count));
  if (params.spread_sec !== undefined) usp.set('spread_sec', String(params.spread_sec));
  return apiFetch<{ runs: string[] }>(api(`/automations/calendar-preview?${usp.toString()}`));
};
