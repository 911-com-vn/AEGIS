import { api, apiFetch } from './client';

export interface MetricsEnvelope {
  factory_id: string;
  window: { from: string; to: string; timezone: string; granularity: string };
  as_of: string;
  cached: boolean;
  spend: Record<string, unknown>;
  efficiency: Record<string, unknown>;
  productivity: Record<string, unknown>;
  scorers: Record<string, unknown>;
  autonomy: Record<string, unknown>;
  adoption: Record<string, unknown>;
  self_improvement: Record<string, unknown>;
  coverage: { notes?: string[] };
}

export function getFactoryMetrics(factoryId: string, days = 30, refresh = false) {
  const to = new Date();
  const from = new Date(to.getTime() - days * 86_400_000);
  const params = new URLSearchParams({
    from: from.toISOString(),
    to: to.toISOString(),
    granularity: 'day',
  });
  if (refresh) params.set('refresh', '1');
  return apiFetch<MetricsEnvelope>(api(`/factories/${encodeURIComponent(factoryId)}/metrics?${params}`));
}
