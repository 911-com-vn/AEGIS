import { apiFetch } from './client';

export interface BurstInstance {
  id: string;
  node_id: string;
  name?: string;
  provider: string;
  region: string;
  state: string;
  created_at: string;
}

export interface BurstStatus {
  enabled: boolean;
  provider: string;
  region?: string;
  max_machines: number;
  queue_threshold: number;
  active_count: number;
  spawned_total: number;
  reaped_total: number;
  last_error?: string;
  instances: BurstInstance[];
  evaluated_at: string;
}

export function getBurstStatus(): Promise<BurstStatus> {
  return apiFetch<BurstStatus>('/api/v1/system/burst');
}

export function drainBurstMachines(): Promise<{ ok: boolean; destroyed: number }> {
  return apiFetch<{ ok: boolean; destroyed: number }>('/api/v1/system/burst/drain', {
    method: 'POST',
  });
}
