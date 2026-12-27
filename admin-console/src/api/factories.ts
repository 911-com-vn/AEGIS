import { ApiError, api, apiFetch, parseRetryAfterMs, useAuthStore } from './client';

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

export interface FactoryActiveDefinition {
  id?: string;
  definition_id?: string;
  seq?: number;
  sha256?: string;
  schema_version?: string;
  origin?: string;
  git_commit?: string;
  git_ref?: string;
  applied_at?: string;
  applied_by?: string;
}

export function getActiveDefinitionId(
  factory: { active?: FactoryActiveDefinition | null } | null | undefined,
): string | null {
  return factory?.active?.id ?? factory?.active?.definition_id ?? null;
}

export function formatTenthsUsd(tenths: number | null | undefined): string {
  if (tenths === null || tenths === undefined || !Number.isFinite(tenths)) {
    return '—';
  }
  const sign = tenths < 0 ? '-' : '';
  const abs = Math.abs(tenths) / 1000;
  const fixed3 = abs.toFixed(3);
  const formatted = fixed3.endsWith('0') ? abs.toFixed(2) : fixed3;
  return `${sign}$${formatted}`;
}

function buildQuery(params: Record<string, string | number | boolean | undefined | null>): string {
  const qs = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === '') continue;
    qs.set(k, String(v));
  }
  const encoded = qs.toString();
  return encoded ? `?${encoded}` : '';
}

function idempotencyHeaders(idempotencyKey?: string): HeadersInit | undefined {
  const trimmed = idempotencyKey?.trim();
  if (!trimmed) return undefined;
  return { 'Idempotency-Key': trimmed };
}

async function throwApiErrorFromResponse(resp: Response): Promise<never> {
  const body = await resp.text().catch(() => '');
  const retryAfterMs = parseRetryAfterMs(resp.headers.get('Retry-After'));
  throw new ApiError(resp.status, `${resp.status} ${resp.statusText}: ${body}`, retryAfterMs);
}

// ---------------------------------------------------------------------------
// F15 — Factory Definition as Code
// ---------------------------------------------------------------------------

export type FactorySource = 'managed' | 'git';
export type FactorySyncMode = 'manual' | 'on_merge';
export type DefinitionOrigin = 'managed' | 'git' | 'rollback';

export interface FactoryGitConfig {
  repo: string;
  ref?: string;
  path?: string;
}

export interface FactoryFileInput {
  path: string;
  content: string;
}

export interface DefinitionFile {
  path: string;
  sha256: string;
  media_type: string;
  content: string;
}

export interface WorkerSummary {
  name: string;
  role: string;
  runner?: string;
  engine?: string;
  profile?: string;
  model?: string;
  skills: string[];
}

export interface BlueprintSummary {
  worker: string;
  start: string[];
  stages: string[];
}

export interface DefinitionSummary {
  name: string;
  schemaVersion: string;
  workers: WorkerSummary[];
  blueprint?: BlueprintSummary | null;
  scorers: string[];
  automations: string[];
  runners: string[];
  benchmarkSuites: string[];
  webhooks: string[];
  routers: string[];
}

export interface DefinitionSnapshot {
  id: string;
  factory_id: string;
  workspace_id?: string;
  seq: number;
  sha256: string;
  schema_version: string;
  origin: DefinitionOrigin | string;
  git_commit?: string;
  git_ref?: string;
  parent_definition_id?: string;
  applied_by: string;
  applied_at: string;
  validator_version?: string;
  message?: string;
  active?: boolean;
  summary?: DefinitionSummary;
  files?: DefinitionFile[];
}

export interface FactorySummary {
  id: string;
  workspace_id: string;
  name: string;
  alias: string;
  description?: string;
  source: FactorySource;
  sync_mode: FactorySyncMode;
  git?: FactoryGitConfig | null;
  active?: FactoryActiveDefinition | null;
  last_sync_at?: string | null;
  last_sync_commit?: string | null;
  last_sync_error?: string | null;
  paused?: boolean;
  paused_at?: string | null;
  paused_by?: string;
  pause_reason?: string;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface FactoryDetail extends FactorySummary {
  active?: (FactoryActiveDefinition & Partial<DefinitionSnapshot>) | null;
}

export interface Diagnostic {
  severity: 'error' | 'warning' | 'info' | string;
  code: string;
  path: string;
  line: number;
  column?: number;
  col?: number;
  pointer?: string;
  message: string;
}

export interface ValidationReport {
  ok: boolean;
  sha256?: string;
  schema_version?: string;
  validator_version?: string;
  summary?: DefinitionSummary;
  diagnostics: Diagnostic[];
  truncated: boolean;
}

export interface CreateFactoryInput {
  workspace_id: string;
  name: string;
  alias: string;
  description?: string;
  source: FactorySource;
  sync_mode?: FactorySyncMode;
  git?: FactoryGitConfig;
  definition?: {
    files: FactoryFileInput[];
  };
  template?: string;
  repository?: string;
}

export interface CreateFactoryResponse {
  factory: FactorySummary;
  active?: DefinitionSnapshot;
}

export type ValidateFactoryDefinitionInput =
  | {
      source: 'files';
      files: FactoryFileInput[];
      options?: { MaxErrors?: number };
    }
  | {
      source: 'git';
      ref?: string;
      commit?: string;
      options?: { MaxErrors?: number };
    };

export type ApplyFactoryDefinitionInput =
  | {
      source: 'managed';
      files: FactoryFileInput[];
      message?: string;
      expected_active_id?: string;
    }
  | {
      source: 'git';
      commit: string;
      message?: string;
      expected_active_id?: string;
    }
  | {
      source: 'rollback';
      rollback_to: string;
      message?: string;
    };

export interface ApplyFactoryDefinitionResponse {
  definition_id: string;
  seq?: number;
  sha256: string;
  applied: boolean;
  active?: boolean;
  warnings?: Diagnostic[];
}

export interface SyncFactoryDefinitionInput {
  ref?: string;
  expected_active_id?: string;
}

export interface SyncFactoryDefinitionResponse {
  changed: boolean;
  commit: string;
  applied?: boolean;
  definition_id?: string;
  seq?: number;
  sha256?: string;
  validation?: ValidationReport;
}

export function listFactories(params?: {
  workspace_id?: string;
  limit?: number;
  cursor?: string;
}) {
  const qs = buildQuery({
    workspace_id: params?.workspace_id,
    limit: params?.limit,
    cursor: params?.cursor,
  });
  return apiFetch<{ items: FactorySummary[]; next_cursor?: string }>(api(`/factories${qs}`));
}

export function createFactory(input: CreateFactoryInput) {
  return apiFetch<CreateFactoryResponse>(api('/factories'), {
    method: 'POST',
    body: JSON.stringify(input),
  });
}

export function getFactory(factoryId: string) {
  return apiFetch<FactoryDetail>(api(`/factories/${encodeURIComponent(factoryId)}`));
}

export interface MorningDigestDecision {
  work_item_id: string;
  title: string;
  state: string;
  stage?: string;
  detail: string;
}

export interface MorningDigestPR {
  work_item_id: string;
  title: string;
  pr_url: string;
  branch?: string;
  diff_added: number;
  diff_deleted: number;
  verify_passed?: boolean;
}

export interface MorningDigest {
  factory_id: string;
  factory_name: string;
  paused: boolean;
  window_hours: number;
  generated_at: string;
  decisions: MorningDigestDecision[];
  prs: MorningDigestPR[];
  totals: {
    work_items: number;
    prs_ready: number;
    parked: number;
    done: number;
    cost_usd?: number;
    compute_minutes?: number;
  };
  markdown: string;
}

export function pauseFactory(factoryId: string, reason?: string) {
  return apiFetch<{ factory: FactorySummary }>(
    api(`/factories/${encodeURIComponent(factoryId)}/pause`),
    {
      method: 'POST',
      body: JSON.stringify({ reason: reason ?? '' }),
    },
  );
}

export function resumeFactory(factoryId: string) {
  return apiFetch<{ factory: FactorySummary }>(
    api(`/factories/${encodeURIComponent(factoryId)}/resume`),
    {
      method: 'POST',
    },
  );
}

export function getFactoryDigest(factoryId: string, hours = 12) {
  const qs = buildQuery({ hours, format: 'json' });
  return apiFetch<MorningDigest>(
    api(`/factories/${encodeURIComponent(factoryId)}/digest${qs}`),
  );
}

export function listFactoryDefinitions(
  factoryId: string,
  params?: {
    limit?: number;
    cursor?: string;
    include?: 'files' | 'summary';
    definition_id?: string;
  },
) {
  const qs = buildQuery({
    limit: params?.limit,
    cursor: params?.cursor,
    include: params?.include,
    definition_id: params?.definition_id,
  });
  return apiFetch<{ items: DefinitionSnapshot[]; next_cursor?: string }>(
    api(`/factories/${encodeURIComponent(factoryId)}/definitions${qs}`),
  );
}

export function validateFactoryDefinition(
  factoryId: string,
  input: ValidateFactoryDefinitionInput,
) {
  return apiFetch<ValidationReport>(
    api(`/factories/${encodeURIComponent(factoryId)}/definitions/validate`),
    {
      method: 'POST',
      body: JSON.stringify(input),
    },
  );
}

export function applyFactoryDefinition(
  factoryId: string,
  input: ApplyFactoryDefinitionInput,
) {
  return apiFetch<ApplyFactoryDefinitionResponse>(
    api(`/factories/${encodeURIComponent(factoryId)}/definitions/apply`),
    {
      method: 'POST',
      body: JSON.stringify(input),
    },
  );
}

export function syncFactoryDefinition(
  factoryId: string,
  input: SyncFactoryDefinitionInput = {},
) {
  return apiFetch<SyncFactoryDefinitionResponse>(
    api(`/factories/${encodeURIComponent(factoryId)}/definitions/sync`),
    {
      method: 'POST',
      body: JSON.stringify(input),
    },
  );
}

// ---------------------------------------------------------------------------
// F16 — Work Items & Foreman Runtime
// ---------------------------------------------------------------------------

export type WorkItemState =
  | 'queued'
  | 'running'
  | 'awaiting_gate'
  | 'awaiting_human'
  | 'blocked'
  | 'done'
  | 'cancelled'
  | 'failed';

export interface ScopeFrame {
  group: string;
  worker: string;
}

export interface StageRun {
  id: string;
  work_item_id: string;
  stage: string;
  kind: string;
  purpose?: string;
  worker: string;
  attempt: number;
  run_id: string;
  task_id: string;
  lane: string;
  session_key?: string;
  state: string;
  prompt_sha256?: string;
  started_at?: string | null;
  ended_at?: string | null;
  output_json?: Record<string, unknown>;
  output_text?: string;
  error_code?: string;
  error_message?: string;
  created_at: string;
}

export interface GateDecision {
  id: string;
  work_item_id: string;
  stage_run_id: string;
  stage: string;
  gate: string;
  attempt: number;
  approval_id?: string;
  decision: string;
  prompt: string;
  outputs: string;
  when_text?: string;
  evidence_id?: string;
  opened_by: string;
  opened_at: string;
  decided_by?: string;
  decided_at?: string | null;
  reason?: string;
}

export interface WorkItemEvidence {
  id: string;
  work_item_id: string;
  event_id?: number;
  kind: string;
  method: string;
  stage?: string;
  candidates?: Array<Record<string, unknown>>;
  chosen?: Record<string, unknown>;
  rationale: string;
  confidence?: number | null;
  inputs_sha256: string;
  judge_run_id?: string;
  worker?: string;
  model?: string;
  created_at: string;
}

export interface WorkItemSummary {
  id: string;
  title: string;
  state: WorkItemState | string;
  current_stage?: string;
  source: string;
  definition_snapshot_id: string;
  created_at: string;
  updated_at: string;
}

export interface WorkItemDetail {
  id: string;
  factory_id: string;
  workspace_id: string;
  definition_snapshot_id: string;
  source: string;
  source_ref?: Record<string, unknown> | null;
  title: string;
  body: string;
  state: WorkItemState | string;
  current_stage?: string;
  current_scope?: ScopeFrame[];
  state_version: number;
  budget_task_id: string;
  budget_limit_tenths: number;
  result?: Record<string, unknown> | null;
  created_by: string;
  created_at: string;
  updated_at: string;
  terminal_at?: string | null;
  active_stage_run?: StageRun | null;
  open_gates?: GateDecision[];
  last_event_seq: number;
}

export interface WorkItemEvent {
  seq: number;
  type: string;
  actor_type: string;
  actor_id: string;
  stage_run_id?: string;
  gate_id?: string;
  decision_id?: string;
  occurred_at: string;
  payload: Record<string, unknown>;
  decision?: WorkItemEvidence;
}

export interface WorkItemMessage {
  id: number;
  work_item_id: string;
  role: string;
  actor_type: string;
  actor_id: string;
  message_kind: string;
  body: string;
  ref_kind?: string;
  ref_id?: string;
  run_id?: string;
  created_at: string;
}

export interface CreateWorkItemInput {
  title: string;
  body: string;
  start_stage?: string;
  budget_usd?: number;
  definition_snapshot_id?: string;
  idempotency_key?: string;
}

export interface CreateWorkItemResponse {
  id: string;
  factory_id: string;
  workspace_id: string;
  definition_snapshot_id: string;
  state: WorkItemState | string;
  current_stage?: string;
  source: string;
  budget_task_id: string;
  budget_limit_tenths: number;
  created_at: string;
  idempotent_replay?: boolean;
}

export interface WorkItemFollowupInput {
  body: string;
  reply_to_message_id?: string;
  budget_usd?: number;
}

export interface WorkItemFollowupResponse {
  accepted: boolean;
  work_item_id: string;
  state: WorkItemState | string;
  message_id: number;
  event_seq: number;
}

export interface CancelWorkItemResponse {
  id: string;
  state: WorkItemState | string;
  cancelled_at?: string | null;
  runs_cancelled: string[];
  gates_cancelled: string[];
}

export function createWorkItem(
  factoryId: string,
  input: CreateWorkItemInput,
  idempotencyKey?: string,
) {
  return apiFetch<CreateWorkItemResponse>(
    api(`/factories/${encodeURIComponent(factoryId)}/work-items`),
    {
      method: 'POST',
      headers: idempotencyHeaders(idempotencyKey),
      body: JSON.stringify(input),
    },
  );
}

export function listWorkItems(
  factoryId: string,
  params?: { state?: string; source?: string; cursor?: string; limit?: number },
) {
  const qs = buildQuery({
    state: params?.state,
    source: params?.source,
    cursor: params?.cursor,
    limit: params?.limit,
  });
  return apiFetch<{ items: WorkItemSummary[]; next_cursor?: string }>(
    api(`/factories/${encodeURIComponent(factoryId)}/work-items${qs}`),
  );
}

export function getWorkItem(workItemId: string) {
  return apiFetch<WorkItemDetail>(api(`/work-items/${encodeURIComponent(workItemId)}`));
}

export function listWorkItemEvents(
  workItemId: string,
  params?: { after_seq?: number; limit?: number; type?: string },
) {
  const qs = buildQuery({
    after_seq: params?.after_seq,
    limit: params?.limit,
    type: params?.type,
  });
  return apiFetch<{ items: WorkItemEvent[]; last_seq: number }>(
    api(`/work-items/${encodeURIComponent(workItemId)}/events${qs}`),
  );
}

export function listWorkItemMessages(
  workItemId: string,
  params?: { after_id?: number; limit?: number },
) {
  const qs = buildQuery({
    after_id: params?.after_id,
    limit: params?.limit,
  });
  return apiFetch<{ items: WorkItemMessage[]; next_cursor: string }>(
    api(`/work-items/${encodeURIComponent(workItemId)}/messages${qs}`),
  );
}

export function sendWorkItemFollowup(
  workItemId: string,
  input: WorkItemFollowupInput,
) {
  return apiFetch<WorkItemFollowupResponse>(
    api(`/work-items/${encodeURIComponent(workItemId)}/followups`),
    {
      method: 'POST',
      body: JSON.stringify(input),
    },
  );
}

export function cancelWorkItem(workItemId: string, reason?: string) {
  return apiFetch<CancelWorkItemResponse>(
    api(`/work-items/${encodeURIComponent(workItemId)}/cancel`),
    {
      method: 'POST',
      body: reason !== undefined ? JSON.stringify({ reason }) : JSON.stringify({}),
    },
  );
}

// ---------------------------------------------------------------------------
// F17 — Workers, Import Validation, Persona & Broker Traces
// ---------------------------------------------------------------------------

export interface WorkerSkillRef {
  name: string;
  scope: string;
  sha256: string;
}

export interface SkillCompatibilityWarning {
  engine: string;
  skill_path: string;
  read_dirs: string[];
  message: string;
}

export interface EffectiveWorker {
  name: string;
  workerRole: string;
  description?: string;
  engine?: string;
  model?: string;
  router?: string;
  reasoningLevel?: string;
  profile?: string;
  taskClass?: string;
  runner?: string;
  runnerLabels?: string[];
  isolation?: string;
  budget?: { maxUsdPerTask: number } | null;
  skills: WorkerSkillRef[];
  skillWarnings?: SkillCompatibilityWarning[];
  mcpServers?: string[] | Record<string, unknown>;
  source: { path: string; sha256: string };
}

export interface CustomProviderSpec {
  id: string;
  base_url: string;
  api_key_env?: string;
  models?: string[];
}

export interface ValidateWorkerImportInput {
  source_path: string;
  fields?: string[];
  custom_provider?: CustomProviderSpec;
}

export interface WorkerPersona {
  worker_id: string;
  soul: string;
  memory: string;
  ok?: boolean;
}

export interface UpdateWorkerPersonaInput {
  soul: string;
  memory: string;
}

export interface BrokerCallTrace {
  id: string;
  workspace_id: string;
  run_id: string;
  stage_run_id?: string;
  target_host: string;
  method: string;
  status_code: number;
  duration_ms: number;
  blocked: boolean;
  created_at: string;
}

export function listFactoryWorkers(params: {
  factory_id: string;
  definition_id?: string;
  role?: string;
  q?: string;
  cursor?: string;
  limit?: number;
}) {
  const qs = buildQuery({
    factory_id: params.factory_id,
    definition_id: params.definition_id,
    role: params.role,
    q: params.q,
    cursor: params.cursor,
    limit: params.limit,
  });
  return apiFetch<{
    factory_id: string;
    definition_id: string;
    items: EffectiveWorker[];
    next_cursor: string | null;
  }>(api(`/workers${qs}`));
}

export function validateWorkerImport(input: ValidateWorkerImportInput) {
  return apiFetch<{ ok: boolean; source_path?: string; error?: string }>(
    api('/workers/import/validate'),
    {
      method: 'POST',
      body: JSON.stringify(input),
    },
  );
}

export function getWorkerPersona(workerId: string) {
  return apiFetch<WorkerPersona>(api(`/workers/${encodeURIComponent(workerId)}/persona`));
}

export function updateWorkerPersona(workerId: string, input: UpdateWorkerPersonaInput) {
  return apiFetch<WorkerPersona>(api(`/workers/${encodeURIComponent(workerId)}/persona`), {
    method: 'PUT',
    body: JSON.stringify(input),
  });
}

export function listRunBrokerTraces(runId: string) {
  return apiFetch<{ run_id: string; workspace_id: string; items: BrokerCallTrace[] }>(
    api(`/runs/${encodeURIComponent(runId)}/broker-traces`),
  );
}

// ---------------------------------------------------------------------------
// F18 — Scorers & Benchmarks
// ---------------------------------------------------------------------------

export interface ScorerLabel {
  value: string;
  score: number;
  description?: string;
}

export interface ScorerStats24h {
  scored: number;
  succeeded: number;
  unknown: number;
  passed: number;
  pass_rate: number;
}

export interface ScorerDTO {
  slug: string;
  name: string;
  description?: string;
  target: {
    kind: string;
    stages: string[];
    workers: string[];
  };
  output: string;
  labels: ScorerLabel[];
  passing_score?: number | null;
  sampling_rate?: number | null;
  model?: string;
  rubric_sha256: string;
  enabled: boolean;
  judge: {
    provider?: string;
    model?: string;
    route?: string;
    resolved: boolean;
  };
  evaluator?: string;
  stats_24h?: ScorerStats24h;
}

export interface ScorerResultDTO {
  id: string;
  factory_id: string;
  scorer_slug: string;
  scorer_name?: string;
  target_kind: string;
  worker_slug?: string | null;
  stage?: string | null;
  stage_run_id?: string | null;
  work_item_id?: string | null;
  run_id?: string | null;
  trial_id?: string | null;
  status: string;
  classification?: string | null;
  score?: number | null;
  passed?: boolean | null;
  reasoning?: string | null;
  judge: {
    provider?: string | null;
    model?: string | null;
    route?: string | null;
  };
  cost: {
    input_tokens: number;
    output_tokens: number;
    tenths: number;
  };
  trigger: string;
  sampled: boolean;
  attempt: number;
  is_current: boolean;
  created_at: string;
  completed_at?: string | null;
  error_code?: string | null;
  error_message?: string | null;
  budget_error?: string;
}

export interface BenchmarkRunSummary {
  id: string;
  suite_slug: string;
  status: string;
  created_at: string;
}

export interface BenchmarkSuiteDTO {
  slug: string;
  name: string;
  target: {
    kind: string;
    worker?: string;
    stage?: string;
  };
  task_count: number;
  practice_clone?: {
    enabled?: boolean;
    templateDb?: string;
  };
  tasks: string[];
  configurations: string[];
  correctness_scorer?: { runner?: string; model?: string } | null;
  latest_run?: BenchmarkRunSummary | null;
}

export interface ScoreSummary {
  passed: number;
  scored: number;
  unknown: number;
  pass_rate: number;
  avg_score: number;
}

export interface BenchmarkConfigReport {
  name: string;
  trials: number;
  correctness: ScoreSummary;
  scorers: Record<string, ScoreSummary>;
  cost: {
    total_tenths: number;
    avg_tenths_per_trial: number;
  };
  duration: {
    avg_ms: number;
  };
  per_task: Array<{
    task_slug: string;
    trials: number;
    correctness_pass_rate: number;
    avg_cost_tenths: number;
  }>;
}

export interface BenchmarkTrialView {
  id: string;
  task_slug: string;
  configuration: string;
  repetition: number;
  status: string;
  run_id: string;
  work_item_id: string;
  cost_tenths: number;
  judge_cost_tenths: number;
  correctness_passed?: boolean | null;
  scores: Record<string, Record<string, unknown>>;
}

export interface CandidateDelta {
  pass_rate_delta: number;
  avg_score_delta: number;
  cost_delta_tenths: number;
  duration_delta_ms: number;
  regressions: string[];
  candidate_trials: number;
  candidate_scored: number;
  unknown_trials: number;
  failed_trials: number;
  blocked_trials: number;
  cancelled_trials: number;
  timeout_trials: number;
  coverage: number;
  coverage_complete: boolean;
  fail_reason?: string;
}

export interface BenchmarkRunReport {
  id: string;
  suite: { slug: string; name?: string };
  status: string;
  definition_snapshot_id: string;
  params: Record<string, unknown>;
  counts: Record<string, number>;
  cost: {
    run_cost_tenths: number;
    judge_cost_tenths: number;
    total_tenths: number;
  };
  configurations: BenchmarkConfigReport[];
  trials: BenchmarkTrialView[];
  trials_next_cursor?: string;
  delta?: CandidateDelta | null;
  started_at?: string | null;
  completed_at?: string | null;
}

export interface ListScorerResultsParams {
  factory_id: string;
  definition_snapshot_id?: string;
  run_id?: string;
  work_item_id?: string;
  worker_slug?: string;
  stage?: string;
  trial_id?: string;
  status?: string;
  passed?: boolean;
  trigger?: string;
  current?: boolean;
  since?: string;
  until?: string;
  limit?: number;
  cursor?: string;
}

export interface RecordManualScorerResultInput {
  factory_id: string;
  run_id: string;
  definition_snapshot_id?: string;
}

export interface LaunchBenchmarkRunInput {
  definition_snapshot_id?: string;
  configurations?: string[];
  scorers?: string[];
  repetitions?: number;
  max_parallel?: number;
  budget_usd: number;
  judge_budget_usd?: number;
  idempotency_key?: string;
}

export interface LaunchBenchmarkRunResponse {
  id: string;
  suite_slug: string;
  status: string;
  trials_total: number;
  params: Record<string, unknown>;
  budget_usd: number;
  judge_budget_usd: number;
  created_at: string;
  idempotent_replay?: boolean;
}

export interface PromoteBenchmarkTaskInput {
  task_slug: string;
  title?: string;
  work_item_id?: string;
  run_id?: string;
  scorer_result_id?: string;
  commit_sha?: string;
  trace?: string;
  repo_ref?: unknown;
  starting_repo_refs?: unknown[];
}

export interface PromoteBenchmarkTaskResponse {
  task_slug: string;
  yaml: string;
  starting_repo_refs: unknown[];
  draft_success_criteria: string;
}

export function listFactoryScorers(
  factoryId: string,
  params?: { definition_snapshot_id?: string; include_stats?: boolean },
) {
  const qs = buildQuery({
    definition_snapshot_id: params?.definition_snapshot_id,
    include_stats: params?.include_stats ? 'true' : undefined,
  });
  return apiFetch<{
    factory_id: string;
    definition_snapshot_id: string;
    items: ScorerDTO[];
    next_cursor: string | null;
  }>(api(`/factories/${encodeURIComponent(factoryId)}/scorers${qs}`));
}

export function listScorerResults(slug: string, params: ListScorerResultsParams) {
  const qs = buildQuery({
    factory_id: params.factory_id,
    definition_snapshot_id: params.definition_snapshot_id,
    run_id: params.run_id,
    work_item_id: params.work_item_id,
    worker_slug: params.worker_slug,
    stage: params.stage,
    trial_id: params.trial_id,
    status: params.status,
    passed: params.passed,
    trigger: params.trigger,
    current: params.current,
    since: params.since,
    until: params.until,
    limit: params.limit,
    cursor: params.cursor,
  });
  return apiFetch<{ items: ScorerResultDTO[]; next_cursor: string | null }>(
    api(`/scorers/${encodeURIComponent(slug)}/results${qs}`),
  );
}

export function recordManualScorerResult(
  slug: string,
  input: RecordManualScorerResultInput,
) {
  return apiFetch<{ scorer_result_id: string; status: string }>(
    api(`/scorers/${encodeURIComponent(slug)}/results`),
    {
      method: 'POST',
      body: JSON.stringify(input),
    },
  );
}

export function listFactoryBenchmarks(
  factoryId: string,
  params?: { definition_snapshot_id?: string },
) {
  const qs = buildQuery({
    definition_snapshot_id: params?.definition_snapshot_id,
  });
  return apiFetch<{
    factory_id: string;
    definition_snapshot_id: string;
    items: BenchmarkSuiteDTO[];
    runs: BenchmarkRunSummary[];
    next_cursor: string | null;
  }>(api(`/factories/${encodeURIComponent(factoryId)}/benchmarks${qs}`));
}

export function launchBenchmarkRun(
  factoryId: string,
  suite: string,
  input: LaunchBenchmarkRunInput,
  idempotencyKey?: string,
) {
  return apiFetch<LaunchBenchmarkRunResponse>(
    api(
      `/factories/${encodeURIComponent(factoryId)}/benchmarks/${encodeURIComponent(suite)}/runs`,
    ),
    {
      method: 'POST',
      headers: idempotencyHeaders(idempotencyKey),
      body: JSON.stringify(input),
    },
  );
}

export function getBenchmarkRun(runId: string) {
  return apiFetch<BenchmarkRunReport>(api(`/benchmarks/runs/${encodeURIComponent(runId)}`));
}

export function cancelBenchmarkRun(runId: string) {
  return apiFetch<{ id: string; status: string }>(
    api(`/benchmarks/runs/${encodeURIComponent(runId)}/cancel`),
    { method: 'POST' },
  );
}

export function promoteBenchmarkTask(
  factoryId: string,
  suite: string,
  input: PromoteBenchmarkTaskInput,
  definitionSnapshotId?: string,
) {
  const qs = buildQuery({ definition_snapshot_id: definitionSnapshotId });
  return apiFetch<PromoteBenchmarkTaskResponse>(
    api(
      `/factories/${encodeURIComponent(factoryId)}/benchmarks/${encodeURIComponent(suite)}/tasks/promote${qs}`,
    ),
    {
      method: 'POST',
      body: JSON.stringify(input),
    },
  );
}

// ---------------------------------------------------------------------------
// F19 — Automations & Integrations
// ---------------------------------------------------------------------------

export interface FactoryAutomationDTO {
  automation_id: string;
  name: string;
  display_name?: string;
  trigger_index: number;
  enabled: boolean;
  trigger_kind: string;
  trigger_spec: Record<string, unknown>;
  target_worker?: string;
  target_stage?: string;
  target_overrides?: Record<string, unknown>;
  definition_snapshot_id?: string;
  last_run_id?: string | null;
  last_status?: string | null;
  last_fired_at?: string | null;
  next_due_at?: string | null;
  timezone?: string;
  skip_reason?: string | null;
  is_test?: boolean;
  paused_connection?: boolean;
}

export interface CustomWebhookDTO {
  name: string;
  auth_mode: string;
  signature_scheme: string;
  enabled: boolean;
  secret_configured: boolean;
  webhook_path: string;
}

export interface FactoryIntegrationLastDelivery {
  delivery_id: string;
  event_kind: string;
  signature_ok: boolean;
  received_at: string;
  process_status: string;
}

export interface FactoryIntegrationDTO {
  provider: string;
  configured: boolean;
  status: 'available' | 'planned' | 'custom' | string;
  secret_configured: boolean;
  webhook_path: string;
  webhook_url?: string;
  events: string[];
  enabled_automations: number;
  last_delivery?: FactoryIntegrationLastDelivery | null;
  custom_webhooks?: CustomWebhookDTO[];
}

export interface IntegrationDeliveryDTO {
  id: string;
  source: string;
  delivery_id: string;
  event_kind: string;
  signature_ok: boolean;
  received_at: string;
  processed: boolean;
  process_status: string;
  work_item_id?: string | null;
  work_item_ids?: string[];
  error?: string | null;
  skip_reason?: string | null;
  is_test?: boolean;
  payload?: unknown;
}

export interface FireAutomationInput {
  delivery_key: string;
  mode?: 'live' | 'test';
  use_last_delivery?: boolean;
  sample_payload?: Record<string, unknown>;
  skip_waits?: boolean;
  resume_from_stage?: string;
}

export interface FireAutomationResponse {
  fired: number;
  work_item_ids: string[];
  mode: 'live' | 'test' | string;
  is_test: boolean;
  reused_stages?: string[];
  skip_reason?: string;
  delivery_id?: string;
  used_last_delivery?: boolean;
}

export function listFactoryAutomations(
  factoryId: string,
  params?: {
    enabled?: boolean;
    trigger_kind?: string;
    limit?: number;
    cursor?: string;
  },
) {
  const qs = buildQuery({
    enabled: params?.enabled,
    trigger_kind: params?.trigger_kind,
    limit: params?.limit,
    cursor: params?.cursor,
  });
  return apiFetch<{ items: FactoryAutomationDTO[]; next_cursor?: string }>(
    api(`/factories/${encodeURIComponent(factoryId)}/automations${qs}`),
  );
}

export function listFactoryIntegrations(factoryId: string) {
  return apiFetch<{ items: FactoryIntegrationDTO[] }>(
    api(`/factories/${encodeURIComponent(factoryId)}/integrations`),
  );
}

export function listIntegrationDeliveries(
  factoryId: string,
  params?: {
    source?: string;
    status?: string;
    since?: string;
    limit?: number;
    include_payload?: boolean;
  },
) {
  const qs = buildQuery({
    source: params?.source,
    status: params?.status,
    since: params?.since,
    limit: params?.limit,
    include_payload: params?.include_payload ? 'true' : undefined,
  });
  return apiFetch<{ items: IntegrationDeliveryDTO[] }>(
    api(`/factories/${encodeURIComponent(factoryId)}/integrations/deliveries${qs}`),
  );
}

export function fireAutomation(
  factoryId: string,
  automationId: string,
  input: FireAutomationInput,
  idempotencyKey?: string,
) {
  return apiFetch<FireAutomationResponse>(
    api(
      `/factories/${encodeURIComponent(factoryId)}/automations/${encodeURIComponent(automationId)}/fire`,
    ),
    {
      method: 'POST',
      headers: idempotencyHeaders(idempotencyKey),
      body: JSON.stringify(input),
    },
  );
}

export function publishAutomation(factoryId: string, automationId: string) {
  return apiFetch<{ published: boolean; automation_id: string }>(
    api(
      `/factories/${encodeURIComponent(factoryId)}/automations/${encodeURIComponent(automationId)}/publish`,
    ),
    { method: 'POST' },
  );
}

// ---------------------------------------------------------------------------
// F20 — Artifacts & Workspace Spend Limits
// ---------------------------------------------------------------------------

export type ArtifactKind =
  | 'plan'
  | 'screenshot'
  | 'recording'
  | 'report'
  | 'pr_link'
  | 'preview_url';

export interface Artifact {
  id: string;
  workspace_id: string;
  factory_id: string;
  work_item_id?: string;
  stage_run_id?: string;
  improvement_id?: string;
  kind: ArtifactKind | string;
  title: string;
  description?: string;
  mime_type?: string;
  size_bytes?: number;
  sha256?: string;
  storage_key?: string;
  url?: string;
  meta?: Record<string, unknown>;
  created_by: string;
  created_at: string;
  expires_at?: string | null;
  revoked_at?: string | null;
  purged_at?: string | null;
}

export interface UploadArtifactJsonInput {
  kind: ArtifactKind | string;
  work_item_id?: string;
  stage_run_id?: string;
  run_id?: string;
  improvement_id?: string;
  title: string;
  description?: string;
  url?: string;
  content?: string;
  meta?: Record<string, unknown>;
}

export interface ArtifactContentResult {
  blob: Blob;
  contentType: string;
  filename: string | null;
  text?: string;
}

export type SpendLimitPeriod = 'month' | 'week';
export type SpendOverrideMode = 'use_default' | 'unlimited' | 'custom_limit';

export interface SpendLimitOverride {
  mode: SpendOverrideMode;
  limit_usd?: number;
}

export interface SpendLimitPolicy {
  workspace_id: string;
  dept_id?: string;
  shared_limit_usd: number;
  default_limit_usd: number;
  period: SpendLimitPeriod;
  overrides: Record<string, SpendLimitOverride>;
  updated_by?: string;
  updated_at?: string;
}

export interface UpdateSpendLimitPolicyInput {
  dept_id?: string;
  shared_limit_usd?: number;
  default_limit_usd?: number;
  period?: SpendLimitPeriod;
  overrides?: Record<string, SpendLimitOverride>;
}

export function listFactoryArtifacts(
  factoryId: string,
  params?: {
    work_item_id?: string;
    kind?: ArtifactKind | string;
    limit?: number;
    cursor?: string;
  },
) {
  const qs = buildQuery({
    work_item_id: params?.work_item_id,
    kind: params?.kind,
    limit: params?.limit,
    cursor: params?.cursor,
  });
  return apiFetch<{ items: Artifact[]; next_cursor?: string }>(
    api(`/factories/${encodeURIComponent(factoryId)}/artifacts${qs}`),
  );
}

export function uploadArtifactJson(
  factoryId: string,
  input: UploadArtifactJsonInput,
  idempotencyKey?: string,
) {
  return apiFetch<{ artifact: Artifact }>(
    api(`/factories/${encodeURIComponent(factoryId)}/artifacts`),
    {
      method: 'POST',
      headers: idempotencyHeaders(idempotencyKey),
      body: JSON.stringify(input),
    },
  );
}

export async function uploadArtifactMultipart(
  factoryId: string,
  formData: FormData,
  idempotencyKey?: string,
): Promise<{ artifact: Artifact }> {
  const token = useAuthStore.getState().token;
  const headers = new Headers();
  headers.set('Accept', 'application/json');
  if (token) {
    headers.set('Authorization', `Bearer ${token}`);
  }
  const trimmedKey = idempotencyKey?.trim();
  if (trimmedKey) {
    headers.set('Idempotency-Key', trimmedKey);
  }
  // Never set Content-Type for FormData — browser adds multipart/form-data boundary automatically.
  const resp = await fetch(api(`/factories/${encodeURIComponent(factoryId)}/artifacts`), {
    method: 'POST',
    headers,
    body: formData,
  });
  if (!resp.ok) {
    await throwApiErrorFromResponse(resp);
  }
  return (await resp.json()) as { artifact: Artifact };
}

export const uploadFactoryArtifactMultipart = uploadArtifactMultipart;

export function getArtifact(artifactId: string) {
  return apiFetch<{ artifact: Artifact }>(api(`/artifacts/${encodeURIComponent(artifactId)}`));
}

function parseContentDispositionFilename(header: string | null): string | null {
  if (!header) return null;
  const utf8Match = /filename\*=UTF-8''([^;]+)/i.exec(header);
  if (utf8Match?.[1]) {
    try {
      return decodeURIComponent(utf8Match[1].trim().replace(/^["']|["']$/g, ''));
    } catch {
      return utf8Match[1].trim();
    }
  }
  const plainMatch = /filename="?([^";]+)"?/i.exec(header);
  return plainMatch?.[1]?.trim() || null;
}

function isTextContentType(contentType: string): boolean {
  const low = contentType.toLowerCase();
  return (
    low.startsWith('text/') ||
    low.includes('application/json') ||
    low.includes('application/yaml') ||
    low.includes('application/xml') ||
    low.includes('+json') ||
    low.includes('+xml')
  );
}

export async function fetchArtifactContent(artifactId: string): Promise<ArtifactContentResult> {
  const token = useAuthStore.getState().token;
  const headers = new Headers();
  if (token) {
    headers.set('Authorization', `Bearer ${token}`);
  }
  const resp = await fetch(api(`/artifacts/${encodeURIComponent(artifactId)}/content`), {
    method: 'GET',
    headers,
  });
  if (!resp.ok) {
    await throwApiErrorFromResponse(resp);
  }
  const contentType = resp.headers.get('Content-Type') ?? 'application/octet-stream';
  const filename = parseContentDispositionFilename(resp.headers.get('Content-Disposition'));
  if (isTextContentType(contentType)) {
    const text = await resp.text();
    const blob = new Blob([text], { type: contentType });
    return { blob, contentType, filename, text };
  }
  const blob = await resp.blob();
  return { blob, contentType, filename };
}

export function revokeArtifact(artifactId: string) {
  return apiFetch<{ revoked: boolean }>(
    api(`/artifacts/${encodeURIComponent(artifactId)}/revoke`),
    { method: 'POST' },
  );
}

export function purgeArtifact(artifactId: string) {
  return apiFetch<{ purged: boolean }>(
    api(`/artifacts/${encodeURIComponent(artifactId)}/purge`),
    { method: 'POST' },
  );
}

export function getWorkspaceSpendLimits(workspaceId: string) {
  return apiFetch<SpendLimitPolicy>(
    api(`/workspaces/${encodeURIComponent(workspaceId)}/spend-limits`),
  );
}

export function updateWorkspaceSpendLimits(
  workspaceId: string,
  input: UpdateSpendLimitPolicyInput,
) {
  return apiFetch<SpendLimitPolicy>(
    api(`/workspaces/${encodeURIComponent(workspaceId)}/spend-limits`),
    {
      method: 'PUT',
      body: JSON.stringify(input),
    },
  );
}

// --- F16-Δ9: Shipped factory templates & dry-run plan ---
export interface FactoryTemplate {
  id: string;
  name: string;
  description: string;
}

export interface DryRunAgent {
  worker: string;
  engine?: string;
  model?: string;
  runner_labels?: string[];
  isolation?: string;
}

export interface DryRunEdge {
  to: string;
  when?: string;
  if?: unknown;
}

export interface DryRunStage {
  path: string;
  group?: boolean;
  gates?: string[];
  next?: DryRunEdge[];
  agent?: DryRunAgent;
}

export interface DryRunPlan {
  start: DryRunEdge[];
  stages: DryRunStage[];
  foreman?: DryRunAgent;
  warnings: string[];
}

export interface DryRunResponse {
  definition_id: string;
  plan: DryRunPlan;
}

export function listFactoryTemplates() {
  return apiFetch<{ items: FactoryTemplate[] }>(api('/factory-templates'));
}

export function dryRunFactory(factoryId: string) {
  return apiFetch<DryRunResponse>(
    api(`/factories/${encodeURIComponent(factoryId)}/dry-run`),
    { method: 'POST' },
  );
}
