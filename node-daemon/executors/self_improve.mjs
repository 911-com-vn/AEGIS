// F20 self-improvement executor (D3/D10, R27).
//
// Renders the follow-up run prompt from claimed scorer failures and guidance.
// This module NEVER applies a definition, calls merge APIs, or mutates secrets:
// it only produces a prompt and parses the agent's proposed result artifact.

export const HARNESS_COMPONENTS = Object.freeze([
  'prompt', 'skill', 'router', 'tool_config', 'app_code',
]);

const MAX_FAILURE_LINES = 50;
const MAX_REASONING_CHARS = 2000;

function escapeData(value) {
  return String(value ?? '')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/&/g, '&amp;')
    .replace(/\r?\n/g, ' ');
}

/**
 * Build the follow-up prompt. Failure reasoning is untrusted data: escaped,
 * quoted, and capped so it cannot inject instructions or break out of context.
 */
export function buildSelfImprovePrompt({ failures = [], guidance = '', target = 'definition', proposalID = '' } = {}) {
  const lines = [
    'You are diagnosing repeated AEGIS factory scorer failures.',
    'Target: ' + (target === 'app_code' ? 'app_code' : 'definition'),
    'Proposal: ' + escapeData(proposalID),
    '',
    'Analyze the FULL harness before proposing a minimal diff:',
    '1) workers/*/worker.md (instructions)',
    '2) skills/*/SKILL.md (description triggers and body)',
    '3) routers/*.yaml (model/tier/reasoningLevel)',
    '4) tool/MCP configuration',
    '5) app_code',
    '',
    'Classify harness_components_changed using only: ' + HARNESS_COMPONENTS.join(', ') + '.',
    'STRICT BOUNDARIES: do NOT merge, do NOT call definitions/apply or sync,',
    'do NOT edit secrets, and do NOT auto-apply your own patch.',
    '',
    '<aegis-failures trust="data">',
  ];
  for (const f of failures.slice(0, MAX_FAILURE_LINES)) {
    const reasoning = escapeData(f.reasoning || '').slice(0, MAX_REASONING_CHARS);
    lines.push('- scorer=' + escapeData(f.scorer_slug) +
      ' classification=' + escapeData(f.classification) +
      ' score=' + escapeData(f.score) +
      ' result=' + escapeData(f.scorer_result_id) +
      ' work_item=' + escapeData(f.work_item_id) +
      ' run=' + escapeData(f.run_id) +
      ' reasoning="' + reasoning + '"');
  }
  lines.push('</aegis-failures>');
  if (guidance) {
    lines.push('', '<aegis-guidance trust="data">', String(guidance).slice(0, 8000), '</aegis-guidance>');
  }
  lines.push('', 'Return a JSON artifact with schema aegis.improvement_result.v1.');
  return lines.join('\n');
}

/** Parse the agent's JSON result artifact with strict component allowlist. */
export function parseImprovementResult(raw) {
  let obj;
  try {
    obj = typeof raw === 'string' ? JSON.parse(raw) : raw;
  } catch {
    return { ok: false, errors: ['invalid_json'] };
  }
  if (!obj || typeof obj !== 'object') return { ok: false, errors: ['invalid_result'] };
  const components = Array.isArray(obj.harness_components_changed)
    ? obj.harness_components_changed.filter((c) => HARNESS_COMPONENTS.includes(c))
    : [];
  const errors = [];
  if (!obj.title) errors.push('title_required');
  if (!obj.diff_patch && obj.target !== 'app_code') errors.push('diff_patch_required');
  if (!components.length) errors.push('harness_components_required');
  return {
    ok: errors.length === 0,
    errors,
    result: {
      target: obj.target === 'app_code' ? 'app_code' : 'definition',
      repo: String(obj.repo || ''),
      branch: String(obj.branch || ''),
      head_sha: String(obj.head_sha || ''),
      title: String(obj.title || ''),
      summary_md: String(obj.summary_md || ''),
      files_changed: Array.isArray(obj.files_changed) ? obj.files_changed.map(String) : [],
      harness_components_changed: components,
      diff_patch: String(obj.diff_patch || ''),
    },
  };
}
