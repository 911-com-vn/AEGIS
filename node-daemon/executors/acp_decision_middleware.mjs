// node-daemon/executors/acp_decision_middleware.mjs — Engine-agnostic Google
// Decision 2 middleware for ANY ACP v1 agent (OpenCode, Antigravity/AGY,
// Claude-ACP, Codex-ACP, and future ACP v1 agents).
//
// Operates strictly on standard ACP v1 JSON-RPC hooks:
//   1. Pre-prompt dynamic (model, thought_level) selection via `configOptions`
//   2. `session/request_permission` additive semantic risk escalation
//   3. `tool_call_update` consecutive failure triage + `_session/steering` / early abort
//   4. `end_turn` hot-cache proof gate (max 1 follow-up prompt in same session)
//
// Conservative defaults:
//   - Only downgrades model/effort when `confident_downgrade === true && confidence >= 0.90`
//   - Never auto-approves permissions (only escalates destructive/urgent risk)
//   - Never aborts early unless `abort_early === true && confidence >= 0.90`
//   - Max 1 hot-cache proof follow-up turn when `needs_followup === true && confidence >= 0.90`

import { execFileSync } from 'node:child_process';
import { extractACPModels } from './acp_flavors.mjs';

export const MIN_CONSERVATIVE_CONFIDENCE = 0.90;
export const DEFAULT_MAX_PROOF_FOLLOWUPS = 1;
const PROOF_GATE_STAGES = new Set(['implement', 'fix', 'build', 'code', 'patch']);

export function parseTierModelMap(raw = process.env.AEGIS_ACP_TIER_MAP) {
  if (!raw || typeof raw !== 'string') return {};
  try {
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed : {};
  } catch {
    return {};
  }
}

export function isFlagEnabled(envKey, defaultOn = true, env = process.env) {
  const raw = env?.[envKey];
  if (raw === undefined || raw === null || String(raw).trim() === '') return defaultOn;
  const norm = String(raw).trim().toLowerCase();
  return norm !== '0' && norm !== 'false' && norm !== 'off' && norm !== 'no';
}

function pickEffortForTier(efforts, tier) {
  if (!Array.isArray(efforts) || efforts.length === 0) return '';
  const lower = efforts.map((e) => ({ raw: e, low: String(e).toLowerCase() }));
  const preferred = tier === 'easy'
    ? ['minimal', 'low', 'fast', 'none']
    : tier === 'medium'
      ? ['medium', 'balanced', 'default', 'normal']
      : [];
  for (const want of preferred) {
    const hit = lower.find((e) => e.low === want || e.low.includes(want));
    if (hit) return hit.raw;
  }
  return '';
}

/**
 * 1. Dynamic ACP Model & `thought_level` selector before `session/prompt`.
 * Never overrides an explicitly pinned `requestedModel`.
 */
export async function selectDynamicACPConfig({
  decisionClient,
  prompt,
  sessionSetup,
  requestedModel = '',
  flavorModelConfigId = 'model',
  enabled = isFlagEnabled('AEGIS_ACP_DYNAMIC_TIER', true),
  tierMap = parseTierModelMap(),
} = {}) {
  if (!enabled || !decisionClient?.enabled || requestedModel || !prompt) return null;
  const configOptions = Array.isArray(sessionSetup?.configOptions) ? sessionSetup.configOptions : [];
  const { models, efforts } = extractACPModels(sessionSetup);
  if (models.length === 0 && efforts.length === 0) return null;

  const res = await decisionClient.classifyTier({ prompt: String(prompt).slice(0, 8_000) });
  if (!res || !res.confident_downgrade || Number(res.confidence) < MIN_CONSERVATIVE_CONFIDENCE) {
    return null;
  }
  const tier = String(res.tier ?? '').toLowerCase();
  if (tier !== 'easy' && tier !== 'medium') return null;

  const effortOpt = configOptions.find((c) => c?.category === 'thought_level');
  const effortValue = effortOpt ? pickEffortForTier(efforts, tier) : '';

  const modelOpt = configOptions.find((c) => c?.id === flavorModelConfigId || c?.category === 'model');
  const mappedModel = typeof tierMap?.[tier] === 'string' ? tierMap[tier].trim() : '';
  const modelValid = mappedModel && models.some((m) => m.id === mappedModel);
  const modelValue = modelOpt && modelValid ? mappedModel : '';

  if (!effortValue && !modelValue) return null;
  return {
    tier,
    confidence: Number(res.confidence),
    modelConfigId: modelOpt?.id || flavorModelConfigId,
    modelValue,
    effortConfigId: effortOpt?.id || '',
    effortValue,
  };
}

/**
 * 2. Additive semantic risk triage for ACP `session/request_permission`.
 * Only ever escalates risk/urgency; never grants auto-approval.
 */
export async function triageACPPermissionRisk({ decisionClient, params } = {}) {
  if (!decisionClient?.enabled || !params?.toolCall) return null;
  const tc = params.toolCall;
  const title = String(tc.title ?? tc.name ?? tc.toolCallId ?? '').trim();
  if (!title) return null;
  const kind = String(tc.kind ?? '').trim();
  const rawInput = tc.rawInput !== undefined
    ? (typeof tc.rawInput === 'string' ? tc.rawInput : JSON.stringify(tc.rawInput))
    : '';
  const res = await decisionClient.triagePermission({
    tool_title: title.slice(0, 500),
    tool_kind: kind.slice(0, 64),
    raw_input: rawInput.slice(0, 4000),
  });
  if (!res || typeof res.risk_level !== 'string') return null;
  return {
    riskLevel: res.risk_level,
    urgent: Boolean(res.urgent),
    confidence: Number(res.confidence ?? 0),
  };
}

function extractToolErrorText(update) {
  const parts = [];
  if (typeof update?.title === 'string') parts.push(update.title);
  if (typeof update?.rawOutput === 'string') parts.push(update.rawOutput);
  else if (update?.rawOutput && typeof update.rawOutput === 'object') {
    try { parts.push(JSON.stringify(update.rawOutput)); } catch {}
  }
  if (Array.isArray(update?.content)) {
    for (const c of update.content) {
      if (typeof c?.text === 'string') parts.push(c.text);
      else if (typeof c?.content?.text === 'string') parts.push(c.content.text);
    }
  }
  return parts.join('\n').trim();
}

/**
 * 3. Consecutive tool failure advisor for ACP `session/update`.
 * Fires on the 2nd consecutive failed tool call (before loopGuard kills at 5)
 * to either abort early on high-confidence infra/spec blockers or live-steer
 * the agent via `_session/steering`.
 */
export function createACPToolFailureAdvisor({
  decisionClient,
  consecutiveThreshold = 2,
  maxTriagesPerTurn = 2,
} = {}) {
  let consecutiveFails = 0;
  let triagesUsed = 0;

  return {
    async onToolUpdate(update) {
      if (!update) return null;
      if (update.status === 'completed') {
        consecutiveFails = 0;
        return null;
      }
      if (update.status !== 'failed') return null;
      consecutiveFails += 1;
      if (!decisionClient?.enabled || consecutiveFails < consecutiveThreshold || triagesUsed >= maxTriagesPerTurn) {
        return null;
      }
      const errText = extractToolErrorText(update);
      if (!errText) return null;
      triagesUsed += 1;
      const res = await decisionClient.triageFailure({
        command: String(update.title ?? update.kind ?? 'tool').slice(0, 300),
        exit_code: 1,
        error_tail: errText.slice(-8000),
      });
      if (!res || !res.category) return null;
      if (res.abort_early === true && Number(res.confidence) >= MIN_CONSERVATIVE_CONFIDENCE) {
        return {
          action: 'abort',
          category: res.category,
          confidence: Number(res.confidence),
          reason: `decision2 early abort (${res.category}, conf=${Number(res.confidence).toFixed(2)}): ${res.hint || 'unfixable environment/spec blocker'}`,
        };
      }
      if (res.hint) {
        return {
          action: 'steer',
          category: res.category,
          confidence: Number(res.confidence),
          message: `[AEGIS Decision 2 triage: ${res.category}] ${res.hint}`,
        };
      }
      return null;
    },
  };
}

export function readGitDiffStatSafe(cwd) {
  if (!cwd) return '';
  try {
    return execFileSync('git', ['diff', '--stat', 'HEAD'], {
      cwd,
      encoding: 'utf8',
      timeout: 2_000,
      stdio: ['ignore', 'pipe', 'ignore'],
      windowsHide: true,
    }).trim().slice(0, 4000);
  } catch {
    return '';
  }
}

/**
 * 4. Post-turn hot-cache proof gate before closing an ACP implement/fix session.
 * Conservative default: max 1 follow-up turn when `needs_followup === true && confidence >= 0.90`.
 */
export async function evaluateACPProofGate({
  decisionClient,
  enabled = isFlagEnabled('AEGIS_ACP_PROOF_GATE', true),
  stage = '',
  taskSummary = '',
  diffStat = '',
  testSummary = '',
  answerText = '',
  retriesUsed = 0,
  maxRetries = DEFAULT_MAX_PROOF_FOLLOWUPS,
} = {}) {
  if (!enabled || !decisionClient?.enabled || retriesUsed >= maxRetries) return null;
  const stageNorm = String(stage ?? '').trim().toLowerCase();
  if (stageNorm && !PROOF_GATE_STAGES.has(stageNorm)) return null;
  if (!String(taskSummary ?? '').trim()) return null;

  const res = await decisionClient.verifyProof({
    task_summary: String(taskSummary).slice(0, 4000),
    diff_stat: String(diffStat).slice(0, 4000),
    test_summary: String(testSummary).slice(0, 2000),
    answer_tail: String(answerText).slice(-4000),
  });
  if (!res || res.needs_followup !== true || Number(res.confidence) < MIN_CONSERVATIVE_CONFIDENCE) {
    return null;
  }
  const prompt = res.reason === 'forbidden_scope_or_weakened_test'
    ? '[AEGIS Proof Gate] Your changes appear to weaken existing tests or touch forbidden/unrelated scope. Revert any unrelated or weakened test edits and re-verify before finishing.'
    : '[AEGIS Proof Gate] Your turn finished without clear test proof matching the task order. Add or run a targeted verification test demonstrating the fix works, report the exact result, and then finish.';
  return {
    reason: res.reason || 'missing_proof_or_unverified_fix',
    confidence: Number(res.confidence),
    proofScore: Number(res.proof_matches_task ?? 0),
    followupPrompt: prompt,
  };
}
