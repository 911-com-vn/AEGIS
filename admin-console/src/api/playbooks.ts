import { api, apiFetch, ApiError } from './client';

/** The playbooks of a factory or of a whole workspace. */
export type PlaybookSpace = { factoryId: string } | { workspaceId: string };

export interface PlaybookItem {
  path: string;
  revision: number;
  deleted: boolean;
  title: string;
  first_line: string;
  author: string;
  updated_at: string;
}

export interface PlaybookRevision {
  path: string;
  revision: number;
  current_revision: number;
  content: string;
  deleted: boolean;
  author: string;
  proposed_by?: string;
  comment: string;
  created_at: string;
}

export interface DiffLine {
  op: ' ' | '-' | '+' | '@';
  text: string;
}

export interface PlaybookProposal {
  proposal: {
    id: string;
    path: string;
    base_revision: number;
    current_revision: number;
    content: string;
    why: string;
    proposed_by: string;
    run_id?: string;
    created_at: string;
  };
  diff: DiffLine[];
}

const base = (s: PlaybookSpace) =>
  api('factoryId' in s ? `/factories/${encodeURIComponent(s.factoryId)}/playbooks` : `/workspaces/${encodeURIComponent(s.workspaceId)}/playbooks`);
const send = (method: string, body: unknown): RequestInit => ({ method, body: JSON.stringify(body) });
const query = (values: Record<string, string | number>) =>
  `?${new URLSearchParams(Object.entries(values).map(([k, v]) => [k, String(v)]))}`;

export const listPlaybooks = (s: PlaybookSpace) => apiFetch<{ items: PlaybookItem[]; can_edit: boolean }>(base(s));
/** Revision 0 is the current one. */
export const getPlaybook = (s: PlaybookSpace, path: string, revision = 0) =>
  apiFetch<{ page: PlaybookRevision }>(`${base(s)}/page${query({ path, revision })}`);
export const getPlaybookHistory = (s: PlaybookSpace, path: string) =>
  apiFetch<{ items: PlaybookRevision[] }>(`${base(s)}/history${query({ path })}`);
export const diffPlaybook = (s: PlaybookSpace, path: string, from: number, to: number) =>
  apiFetch<{ lines: DiffLine[] }>(`${base(s)}/diff${query({ path, from, to })}`);
export const savePlaybook = (s: PlaybookSpace, body: { path: string; base_revision: number; content: string; comment: string }) =>
  apiFetch<{ page: PlaybookRevision }>(`${base(s)}/page`, send('PUT', body));
export const deletePlaybook = (s: PlaybookSpace, body: { path: string; base_revision: number }) =>
  apiFetch<{ page: PlaybookRevision }>(`${base(s)}/page`, send('DELETE', body));
export const restorePlaybook = (s: PlaybookSpace, body: { path: string; base_revision: number; revision: number }) =>
  apiFetch<{ page: PlaybookRevision }>(`${base(s)}/restore`, send('POST', body));
export const listProposals = (s: PlaybookSpace) => apiFetch<{ items: PlaybookProposal[] }>(`${base(s)}/proposals`);
/** Without a merged text the proposal is taken as it is. */
export const approveProposal = (s: PlaybookSpace, id: string, merged?: { base_revision: number; content: string }) =>
  apiFetch<{ page: PlaybookRevision }>(`${base(s)}/proposals/${encodeURIComponent(id)}/approve`, send('POST', merged ?? {}));
export const refuseProposal = (s: PlaybookSpace, id: string, note: string) =>
  apiFetch(`${base(s)}/proposals/${encodeURIComponent(id)}/refuse`, send('POST', { note }));

/** The revision that is current, if the error says that the page changed meanwhile. */
export function conflictRevision(err: unknown): number | undefined {
  if (!(err instanceof ApiError) || err.status !== 409) return undefined;
  const found = /"current_revision":(\d+)/.exec(err.message);
  return found ? Number(found[1]) : undefined;
}
