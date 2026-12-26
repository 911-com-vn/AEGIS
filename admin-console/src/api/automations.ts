import { api, apiFetch } from './client';

export interface StandaloneAutomation {
  id: string;
  workspace_id: string;
  enabled: boolean;
  trigger: {
    kind: string;
    interval_seconds?: number;
  };
  template: {
    workspace_id: string;
    principal_id: string;
    prompt: string;
    lane?: string;
    engine?: string;
  };
  last_run_id?: string;
  last_status?: string;
  next_due_at?: string;
  created_at?: string;
}

export const listAutomations = () =>
  apiFetch<{ items: StandaloneAutomation[] }>(api('/automations'));

export const createAutomation = (input: {
  prompt: string;
  engine?: string;
  lane?: string;
  interval_seconds: number;
}) =>
  apiFetch<StandaloneAutomation>(api('/automations'), {
    method: 'POST',
    body: JSON.stringify(input),
  });

export const toggleAutomation = (id: string, enabled: boolean) =>
  apiFetch<{ ok: boolean }>(api(`/automations/${encodeURIComponent(id)}/enabled`), {
    method: 'PATCH',
    body: JSON.stringify({ enabled }),
  });

export const fireStandaloneAutomation = (id: string) =>
  apiFetch<{ fired: number }>(api(`/automations/${encodeURIComponent(id)}/fire`), {
    method: 'POST',
  });
