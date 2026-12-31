import { apiFetch } from './client';

export interface AnomalyItem {
  kind: string;
  severity: 'warn' | 'critical';
  title: string;
  detail: string;
  link: string;
  observed_at: string;
}

export interface AnomalyReport {
  severity: 'ok' | 'warn' | 'critical';
  count: number;
  items: AnomalyItem[];
  evaluated_at: string;
}

export function getSystemAnomalies(): Promise<AnomalyReport> {
  return apiFetch<AnomalyReport>('/api/v1/system/anomalies');
}
