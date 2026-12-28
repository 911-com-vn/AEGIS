import { api, apiFetch } from './client';

export interface SearchHit {
  kind: 'factory' | 'work_item' | 'knowledge' | 'comment';
  id: string;
  workspace_id: string;
  title: string;
  excerpt: string;
  href: string;
}

export interface OperatorInboxItem {
  kind: string;
  id: string;
  workspace_id: string;
  title: string;
  urgency: 'high' | 'normal';
  action_label: string;
  href: string;
}

export const searchWorkspace = (q: string) =>
  apiFetch<{ query: string; items: SearchHit[] }>(
    api(`/search?q=${encodeURIComponent(q)}`),
  );

export const getOperatorInbox = () =>
  apiFetch<{ total: number; items: OperatorInboxItem[] }>(api('/inbox'));
