import { api, apiFetch } from './client';

export interface ScoreboardResult {
  cost_per_merged_usd: number;
  total_ai_usd: number;
  total_human_review_usd: number;
  touches_per_change: number;
  merged_out_of_started_pct: number;
  merged_count: number;
  started_count: number;
  undone_later_count: number;
  undone_critical_count: number;
  days_order_to_live_p50: number;
  days_order_to_live_p90: number;
  alerts: string[];
  by_model: Array<{
    engine: string;
    model: string;
    started_count: number;
    merged_count: number;
    merged_rate_pct: number;
    total_ai_usd: number;
    total_human_usd: number;
    cost_per_merged_usd: number;
    cheap_model_warning: boolean;
  }>;
}

export interface PRCardItem {
  id: string;
  work_item_id: string;
  pr_number: number;
  repo: string;
  why: string;
  proof: {
    mode: string;
    before_summary: string;
    after_summary: string;
    red_before_ok: boolean;
    green_after_ok: boolean;
    suite_ok: boolean;
    passed: boolean;
  };
  review_score: number;
  review_rounds: number;
  reviewer_model: string;
  builder_model: string;
  risk_level: 'low' | 'medium' | 'high';
  risk_reasons: string[];
  undo_plan: string;
  files_changed: number;
  added_lines: number;
  deleted_lines: number;
  rendered_markdown: string;
  created_at: string;
}

export interface ModelRaceItem {
  id: string;
  name: string;
  is_private: boolean;
  job_ids: string[];
  candidates: Array<{ label: string; engine: string; model: string }>;
  status: string;
  winner_candidate: string;
  created_at: string;
}

export interface WatcherPolicy {
  workspace_id: string;
  factory_id: string;
  autonomy_level: 'watch' | 'explain' | 'suggest' | 'act';
  watch_window_hours: number;
  poll_interval_minutes: number;
  consecutive_clean_runs: number;
  explain_agreements: number;
  explain_total: number;
  metrics_webhook_url?: string;
  kill_switch_enabled: boolean;
}

export interface PostMergeWatchItem {
  id: string;
  work_item_id: string;
  repo: string;
  pr_number: number;
  merge_commit_sha: string;
  risk_level: 'low' | 'medium' | 'high';
  touched_paths: string[];
  undo_plan: string;
  rollout_stage: string;
  status: string;
  anomaly_summary?: string;
  human_agreed?: boolean;
  started_at: string;
  expires_at: string;
}

export function getFactoryScoreboard(ws: string, fid: string) {
  return apiFetch<{ scoreboard: ScoreboardResult }>(`${api(`/workspaces/${encodeURIComponent(ws)}/factories/${encodeURIComponent(fid)}/scoreboard`)}`);
}

export function listFactoryPRCards(ws: string, fid: string) {
  return apiFetch<{ pr_cards: PRCardItem[] }>(`${api(`/workspaces/${encodeURIComponent(ws)}/factories/${encodeURIComponent(fid)}/pr-cards`)}`);
}

export function listFactoryModelRaces(ws: string, fid: string) {
  return apiFetch<{ races: ModelRaceItem[] }>(`${api(`/workspaces/${encodeURIComponent(ws)}/factories/${encodeURIComponent(fid)}/model-races`)}`);
}

export function createFactoryModelRace(
  ws: string,
  fid: string,
  body: { name: string; job_ids: string[]; candidates: Array<{ label: string; engine: string; model: string }> },
) {
  return apiFetch<{ id: string }>(
    `${api(`/workspaces/${encodeURIComponent(ws)}/factories/${encodeURIComponent(fid)}/model-races`)}`,
    { method: 'POST', body: JSON.stringify(body) },
  );
}

export function getWatcherPolicy(ws: string, fid: string) {
  return apiFetch<{
    policy: WatcherPolicy;
    promotion: { next_level: string; eligible: boolean; reason: string };
  }>(`${api(`/workspaces/${encodeURIComponent(ws)}/factories/${encodeURIComponent(fid)}/watcher-policy`)}`);
}

export function updateWatcherPolicy(ws: string, fid: string, body: Partial<WatcherPolicy>) {
  return apiFetch<{ ok: boolean; policy: WatcherPolicy }>(
    `${api(`/workspaces/${encodeURIComponent(ws)}/factories/${encodeURIComponent(fid)}/watcher-policy`)}`,
    { method: 'PUT', body: JSON.stringify(body) },
  );
}

export function listPostMergeWatches(ws: string, fid: string) {
  return apiFetch<{ watches: PostMergeWatchItem[] }>(`${api(`/workspaces/${encodeURIComponent(ws)}/factories/${encodeURIComponent(fid)}/watches`)}`);
}

export function triggerWatchUndo(ws: string, watchId: string) {
  return apiFetch<{ ok: boolean; status: string }>(
    `${api(`/workspaces/${encodeURIComponent(ws)}/watches/${encodeURIComponent(watchId)}/trigger-undo`)}`,
    { method: 'POST', body: JSON.stringify({}) },
  );
}
