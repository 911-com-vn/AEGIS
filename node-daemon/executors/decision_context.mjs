// node-daemon/decision_context.mjs — Engine-agnostic Pre-Dispatch Context
// Slicer & Post-Verify Harness Triage backed by the zero-secrets Gateway
// Decision Proxy (`node_rank_candidates` & `node_triage_failure`).
//
// Works uniformly for EVERY engine on AEGIS Nodes:
//   Claude Code, Codex, OpenCode, Antigravity/AGY, DeepSeek, and future ACP v1.
// Always fails open with zero prompt mutation when disabled, sovereign, or timed out.

import { execFileSync } from 'node:child_process';

export const MAX_CONTEXT_BLOCK_CHARS = 1_500;
export const DEFAULT_MIN_RANK_SCORE = 0.65;
export const DEFAULT_MAX_CANDIDATES = 25;
export const DEFAULT_TOP_K = 5;

const STOPWORDS = new Set([
  'the', 'and', 'for', 'with', 'that', 'this', 'from', 'into', 'when', 'where',
  'what', 'which', 'should', 'could', 'would', 'about', 'there', 'their', 'have',
  'has', 'been', 'will', 'your', 'make', 'need', 'only', 'also', 'more', 'some',
  'fix', 'bug', 'add', 'update', 'change', 'check', 'run', 'test', 'code', 'file',
  'của', 'cho', 'với', 'các', 'này', 'được', 'không', 'trong', 'trên', 'khi',
]);

const SKIP_FILE_RE = /(?:^|\/)(?:node_modules|vendor|dist|build|\.git|\.next|coverage)\/|\.(?:lock|min\.js|min\.css|map|png|jpg|jpeg|gif|webp|ico|woff2?|pdf|zip|exe)$/i;

export function isContextSlicerEnabled(env = process.env) {
  const raw = String(env?.AEGIS_NODE_CONTEXT_SLICER ?? '1').trim().toLowerCase();
  return raw !== '0' && raw !== 'false' && raw !== 'off' && raw !== 'no';
}

/**
 * Deterministically extract up to 6 high-signal technical search terms
 * (identifiers, file names, error tokens) from a prompt in <5ms.
 */
export function extractSearchTerms(prompt, maxTerms = 6) {
  const text = String(prompt ?? '');
  if (!text.trim()) return [];
  const matches = text.match(/[A-Za-z_][A-Za-z0-9_./-]{2,64}/g) ?? [];
  const scored = new Map();
  for (const raw of matches) {
    const clean = raw.replace(/^[./-]+|[./-]+$/g, '');
    const low = clean.toLowerCase();
    if (clean.length < 3 || STOPWORDS.has(low)) continue;
    let weight = 1;
    if (/[A-Z]/.test(clean.slice(1)) || clean.includes('_') || clean.includes('/')) weight += 3;
    if (clean.includes('.go') || clean.includes('.ts') || clean.includes('.mjs') || clean.includes('.py')) weight += 4;
    if (clean.length >= 6) weight += 1;
    if (!scored.has(clean) || scored.get(clean) < weight) {
      scored.set(clean, weight);
    }
  }
  return Array.from(scored.entries())
    .sort((a, b) => (b[1] - a[1]) || (b[0].length - a[0].length))
    .slice(0, maxTerms)
    .map(([term]) => term);
}

function escapeRegexLiteral(s) {
  return String(s).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

/**
 * Shortlist up to 25 candidate files/snippets from a local git repository using
 * `git grep` (bounded 500ms timeout, execFileSync without shell).
 */
export function collectRepoCandidates({
  cwd,
  terms,
  maxCandidates = DEFAULT_MAX_CANDIDATES,
  maxSnippetChars = 600,
  timeoutMs = 500,
} = {}) {
  if (!cwd || !Array.isArray(terms) || terms.length === 0) return [];
  const pattern = terms.map(escapeRegexLiteral).join('|');
  let raw = '';
  try {
    raw = execFileSync(
      'git',
      ['grep', '-n', '-I', '--max-count=3', '-i', '-E', pattern],
      {
        cwd,
        encoding: 'utf8',
        timeout: timeoutMs,
        maxBuffer: 512 * 1024,
        stdio: ['ignore', 'pipe', 'ignore'],
        windowsHide: true,
      },
    );
  } catch (err) {
    // git grep exits 1 when no matches found; partial stdout on timeout is ignored.
    if (typeof err?.stdout === 'string' && err.stdout.trim()) {
      raw = err.stdout;
    } else {
      return [];
    }
  }

  const byFile = new Map();
  for (const line of raw.split(/\r?\n/)) {
    if (!line) continue;
    const firstColon = line.indexOf(':');
    if (firstColon <= 0) continue;
    const file = line.slice(0, firstColon).replace(/\\/g, '/');
    if (SKIP_FILE_RE.test(file)) continue;
    const rest = line.slice(firstColon + 1).trim();
    if (!rest) continue;
    if (!byFile.has(file)) {
      if (byFile.size >= maxCandidates) continue;
      byFile.set(file, []);
    }
    const arr = byFile.get(file);
    if (arr.length < 4) arr.push(rest);
  }

  const out = [];
  for (const [file, lines] of byFile.entries()) {
    const snippet = lines.join('\n').slice(0, maxSnippetChars);
    out.push({ id: file, source: 'repo', text: snippet });
  }
  return out;
}

/**
 * Pre-Dispatch Context Slicer: ranks up to 25 local candidate files via
 * Gateway Decision Proxy (`node_rank_candidates`, ~180ms) and prepends a
 * compact `<aegis_suggested_files>` header (< 1.5 KB) so any engine jumps
 * directly to the right files on turn 1.
 */
export async function sliceRelevantContext({
  cwd,
  prompt,
  decisionClient,
  enabled = isContextSlicerEnabled(),
  topK = DEFAULT_TOP_K,
  minScore = DEFAULT_MIN_RANK_SCORE,
  maxBlockChars = MAX_CONTEXT_BLOCK_CHARS,
  collectFn = collectRepoCandidates,
} = {}) {
  const original = String(prompt ?? '');
  const unchanged = { prompt: original, sliced: false, files: [] };
  if (!enabled || !decisionClient?.enabled || !cwd) return unchanged;
  if (original.trim().length < 24 || original.includes('<aegis_suggested_files')) return unchanged;

  const terms = extractSearchTerms(original);
  if (terms.length === 0) return unchanged;

  const candidates = collectFn({ cwd, terms, maxCandidates: DEFAULT_MAX_CANDIDATES });
  if (!Array.isArray(candidates) || candidates.length < 2) return unchanged;

  const ranked = await decisionClient.rankCandidates({
    query: original.slice(0, 1_500),
    candidates,
    top_k: topK,
  });
  const items = Array.isArray(ranked?.items) ? ranked.items : [];
  const chosen = items.filter((it) => it && typeof it.id === 'string' && Number(it.score) >= minScore);
  if (chosen.length === 0) return unchanged;

  const lines = [
    '<aegis_suggested_files source="gemini-decision-2" note="High-relevance repo candidates ranked before turn 1; verify directly before editing.">',
  ];
  const files = [];
  let charBudget = lines[0].length + 40;
  for (const it of chosen) {
    const line = `- ${it.id} (relevance=${Number(it.score).toFixed(2)})`;
    if (charBudget + line.length + 1 > maxBlockChars) break;
    lines.push(line);
    files.push(it.id);
    charBudget += line.length + 1;
  }
  lines.push('</aegis_suggested_files>');
  if (files.length === 0) return unchanged;

  const block = lines.join('\n');
  return {
    prompt: `${block}\n\n${original}`,
    sliced: true,
    files,
    latencyMs: Number(ranked?.latency_ms ?? 0),
  };
}

/**
 * Post-Verify Harness Triage: enriches a failing `runHarnessVerify` result with
 * structured Decision 2 root-cause diagnosis (~170ms) so Foreman and retry turns
 * across all engines act immediately without guessing.
 */
export async function triageVerifyFailureResult({
  result,
  command = 'harness.verify',
  decisionClient,
} = {}) {
  if (!result || result.passed !== false || !decisionClient?.enabled) return result;
  const tail = String(result.output_tail ?? '').trim();
  if (!tail) return result;
  const tri = await decisionClient.triageFailure({
    command: String(command || 'harness.verify').slice(0, 300),
    exit_code: Number.isFinite(Number(result.exit_code)) ? Number(result.exit_code) : 1,
    error_tail: tail.slice(-8_000),
  });
  if (!tri || !tri.category) return result;
  return {
    ...result,
    decision_triage: {
      category: tri.category,
      should_retry: Boolean(tri.should_retry),
      abort_early: Boolean(tri.abort_early),
      confidence: Number(tri.confidence ?? 0),
      hint: String(tri.hint ?? ''),
    },
  };
}
