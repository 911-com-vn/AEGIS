// node-daemon/executors/decision_context.mjs — Engine-agnostic Pre-Dispatch
// Context Slicer & Post-Verify Harness Triage backed by the zero-secrets
// Gateway Decision Proxy (`node_rank_candidates` & `node_triage_failure`).
//
// Works uniformly for EVERY engine on AEGIS Nodes:
//   Claude Code, Codex, OpenCode, Antigravity/AGY, DeepSeek, and future ACP v1.
// Always fails open with zero prompt mutation when disabled, sovereign, or timed out.

import { execFileSync } from 'node:child_process';
import { closeSync, existsSync, openSync, readFileSync, readSync, statSync } from 'node:fs';
import { resolve, sep } from 'node:path';

export const MAX_CONTEXT_BLOCK_CHARS = 2_200;
export const COMPACT_CONTEXT_BLOCK_CHARS = 1_000;
export const DEFAULT_MIN_RANK_SCORE = 0.65;
export const DEFAULT_MAX_CANDIDATES = 25;
export const DEFAULT_TOP_K = 5;
export const COMPACT_TOP_K = 2;

const MAX_SNIPPET_FILE_BYTES = 256 * 1024;
const MAX_SNIPPET_LINES = 6;

const STOPWORDS = new Set([
  'the', 'and', 'for', 'with', 'that', 'this', 'from', 'into', 'when', 'where',
  'what', 'which', 'should', 'could', 'would', 'about', 'there', 'their', 'have',
  'has', 'been', 'will', 'your', 'make', 'need', 'only', 'also', 'more', 'some',
  'fix', 'bug', 'add', 'update', 'change', 'check', 'run', 'test', 'code', 'file',
  'http', 'https', 'utf-8', 'utf8', 'json', 'yaml', 'security', 'error', 'failed',
  'response', 'request', 'config', 'client', 'server', 'service', 'router', 'handler',
  'model', 'prompt', 'token', 'system', 'admin', 'console', 'gateway', 'factory',
  'agent', 'worker', 'node-daemon', 'internal', 'inside', 'without', 'using', 'calls',
  'reads', 'splits', 'multi-byte', 'boundary', 'route', 'exposing', 'breakdown',
  'của', 'cho', 'với', 'các', 'này', 'được', 'không', 'trong', 'trên', 'khi',
]);

const SKIP_FILE_RE = /(?:^|\/)(?:node_modules|vendor|dist|build|\.git|\.next|coverage|\.agents)\/|\.(?:lock|yaml|yml|min\.js|min\.css|map|png|jpg|jpeg|gif|webp|ico|woff2?|pdf|zip|exe)$/i;
const DOC_FILE_RE = /(?:^|\/)docs\/|\.md$/i;
const CODE_EXT_RE = /\.(?:go|ts|tsx|mjs|js|jsx|py|rs|sql)$/i;

export function isContextSlicerEnabled(env = process.env) {
  const raw = String(env?.AEGIS_NODE_CONTEXT_SLICER ?? '1').trim().toLowerCase();
  return raw !== '0' && raw !== 'false' && raw !== 'off' && raw !== 'no';
}

/**
 * Isolate the actual task / Work Item section from a long factory dispatch
 * prompt so system preambles (SOUL.md, MEMORY.md, rules) and trailing
 * execution-boundary boilerplate (forbidden path lists) neither push the real
 * task past the 1,500-char query window nor pollute explicit-path extraction.
 */
export function extractTaskFocus(prompt) {
  const raw = String(prompt ?? '').trim();
  if (!raw) return '';
  let body = raw;
  const startMarkers = [
    /^##\s+Work Item ID:/im,
    /^##\s+Work Item\b/im,
    /^#\s+Order:/im,
  ];
  for (const re of startMarkers) {
    const m = re.exec(body);
    if (m && m.index >= 0) {
      body = body.slice(m.index);
      break;
    }
  }
  const endMarkers = [
    /^##\s+Execution Budget\s*&\s*Boundaries/im,
    /^##\s+What You Read\b/im,
    /^##\s+Asking a Person\b/im,
    /^Focus strictly on the Work Item above\./im,
  ];
  let cut = body.length;
  for (const re of endMarkers) {
    const m = re.exec(body);
    if (m && m.index > 0 && m.index < cut) cut = m.index;
  }
  const focused = body.slice(0, cut).trim();
  return focused.length >= 24 ? focused : raw;
}

/**
 * Extract explicit repository-relative file paths mentioned in a prompt.
 */
export function extractExplicitPaths(prompt, maxPaths = 6) {
  const text = String(prompt ?? '');
  if (!text.trim()) return [];
  const matches = text.match(/[A-Za-z0-9_.-]+(?:\/[A-Za-z0-9_.-]+)+/g) ?? [];
  const out = [];
  const seen = new Set();
  for (const raw of matches) {
    const clean = raw.replace(/^\/+|[.,:;!?)]+$/g, '');
    if (!clean || clean.includes('..') || seen.has(clean)) continue;
    seen.add(clean);
    out.push(clean);
    if (out.length >= maxPaths) break;
  }
  return out;
}

/**
 * Deterministically extract up to 6 high-signal, rare technical search terms
 * (CamelCase/snake_case symbols, dotted method names, URL paths, file names)
 * from a prompt in <5ms. Generic words (HTTP, UTF-8, security, node-daemon)
 * are filtered out so `git grep` is never flooded by boilerplate matches.
 */
export function extractSearchTerms(prompt, maxTerms = 6) {
  const text = String(prompt ?? '');
  if (!text.trim()) return [];
  const matches = text.match(/[A-Za-z0-9_./-]{3,80}/g) ?? [];
  const scored = new Map();

  const addTerm = (raw, bonus = 0) => {
    const clean = raw.replace(/^[./-]+|[./:,;!?)("']+$/g, '');
    const low = clean.toLowerCase();
    if (clean.length < 3 || STOPWORDS.has(low) || /^\d+$/.test(clean)) return;
    let weight = 1 + bonus;
    if (CODE_EXT_RE.test(clean)) weight += 6;
    if (/[a-z][A-Z]/.test(clean) || /[A-Z]{2,}[a-z]/.test(clean)) weight += 5; // CamelCase / PascalCase
    if (clean.includes('_')) weight += 4; // snake_case / CONST_NAME
    if (clean.includes('/')) weight += 4; // path or API route
    if (clean.includes('.')) weight += 3; // pkg.Symbol or file.ext
    if (clean.length >= 10) weight += 2;
    if (!scored.has(clean) || scored.get(clean) < weight) {
      scored.set(clean, weight);
    }
  };

  for (const raw of matches) {
    addTerm(raw, 0);
    // Split dotted symbols like HTTPPromptClassifier.Classify -> also index the class/symbol
    if (raw.includes('.') && !CODE_EXT_RE.test(raw)) {
      const parts = raw.split('.').filter((p) => p.length >= 4);
      for (const p of parts) addTerm(p, 1);
    }
    // Extract route/path tails like /system/decision-stats -> decision-stats
    if (raw.includes('/') && !CODE_EXT_RE.test(raw)) {
      const tail = raw.split('/').pop();
      if (tail && tail.length >= 5) addTerm(tail, 2);
    }
  }

  return Array.from(scored.entries())
    .sort((a, b) => (b[1] - a[1]) || (b[0].length - a[0].length))
    .slice(0, maxTerms)
    .map(([term]) => term);
}

function readSafeLocalSnippet(cwd, relPath, maxChars = 450) {
  try {
    const base = resolve(cwd);
    const full = resolve(base, relPath);
    if (!full.startsWith(base + sep)) return null;
    if (!existsSync(full) || !statSync(full).isFile()) return null;
    return readFileSync(full, 'utf8').slice(0, maxChars).trim();
  } catch {
    return null;
  }
}

/**
 * Lightweight Aider-style symbol signature extractor (zero-dep, <2ms/file).
 * Extracts exported/top-level function, class, struct, and interface names so
 * Claude Code sees a file's public surface at turn 1 without reading 800 lines.
 */
export function extractFileSignatures(cwd, relPath, maxSymbols = 8) {
  if (!cwd || !relPath || maxSymbols <= 0) return [];
  try {
    const base = resolve(cwd);
    const full = resolve(base, relPath);
    if (!full.startsWith(base + sep)) return [];
    if (!existsSync(full)) return [];
    const st = statSync(full);
    if (!st.isFile() || st.size === 0 || st.size > MAX_SNIPPET_FILE_BYTES) return [];
    const text = readFileSync(full, 'utf8');
    const seen = new Set();
    const out = [];
    const push = (name) => {
      const clean = String(name || '').trim();
      if (!clean || clean.length < 2 || seen.has(clean)) return;
      seen.add(clean);
      out.push(clean);
    };
    const isGo = /\.go$/i.test(relPath);
    const isPy = /\.py$/i.test(relPath);
    const isJsTs = /\.[cm]?[jt]sx?$/i.test(relPath);
    for (const line of text.split(/\r?\n/)) {
      if (out.length >= maxSymbols) break;
      if (isGo) {
        let m = line.match(/^func\s+(?:\([^)]+\)\s*)?([A-Za-z_]\w*)\s*\(/);
        if (m) { push(m[1] + '()'); continue; }
        m = line.match(/^type\s+([A-Za-z_]\w*)\s+(?:struct|interface)\b/);
        if (m) { push('type ' + m[1]); continue; }
      } else if (isJsTs) {
        let m = line.match(/^export\s+(?:default\s+)?(?:async\s+)?function\s+([A-Za-z_$][\w$]*)\s*\(/);
        if (m) { push(m[1] + '()'); continue; }
        m = line.match(/^export\s+(?:default\s+)?class\s+([A-Za-z_$][\w$]*)\b/);
        if (m) { push('class ' + m[1]); continue; }
        m = line.match(/^export\s+(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*=/);
        if (m) { push(m[1]); continue; }
      } else if (isPy) {
        let m = line.match(/^(?:async\s+)?def\s+([A-Za-z_]\w*)\s*\(/);
        if (m) { push(m[1] + '()'); continue; }
        m = line.match(/^class\s+([A-Za-z_]\w*)\b/);
        if (m) { push('class ' + m[1]); continue; }
      }
    }
    return out;
  } catch {
    return [];
  }
}

/**
 * Cursor-style recent git situational awareness (<250ms, fail-open).
 */
export function collectRecentGitContext(cwd, maxChars = 350) {
  if (!cwd || maxChars <= 0) return '';
  try {
    const logOut = execFileSync('git', ['log', '-n', '5', '--oneline'], {
      cwd,
      encoding: 'utf8',
      timeout: 250,
      maxBuffer: 16 * 1024,
      stdio: ['ignore', 'pipe', 'ignore'],
    }).trim();
    let statusOut = '';
    try {
      statusOut = execFileSync('git', ['status', '--short'], {
        cwd,
        encoding: 'utf8',
        timeout: 200,
        maxBuffer: 8 * 1024,
        stdio: ['ignore', 'pipe', 'ignore'],
      }).trim().split(/\r?\n/).slice(0, 6).join('\n');
    } catch { /* ignore */ }
    const parts = [];
    if (logOut) parts.push(`recent_commits:\n${logOut}`);
    if (statusOut) parts.push(`dirty:\n${statusOut}`);
    return parts.join('\n').slice(0, maxChars).trim();
  } catch {
    return '';
  }
}

/**
 * Orca-style pre-computed repo-map hook for ephemeral burst VMs (.aegis/repo-map.json).
 * Returns candidate entries `{ id, source, text, symbols }` when present, else null.
 */
export function loadPrecomputedRepoMap(cwd) {
  if (!cwd) return null;
  try {
    const p = resolve(cwd, '.aegis', 'repo-map.json');
    if (!existsSync(p) || !statSync(p).isFile()) return null;
    const raw = JSON.parse(readFileSync(p, 'utf8'));
    if (!Array.isArray(raw?.files)) return null;
    return raw.files
      .filter((f) => f && typeof f.path === 'string')
      .map((f) => ({
        id: f.path,
        source: 'repo-map',
        text: Array.isArray(f.symbols) ? f.symbols.join(', ') : String(f.summary || ''),
        symbols: Array.isArray(f.symbols) ? f.symbols : [],
      }));
  } catch {
    return null;
  }
}

function gitGrepFilesForTerm(cwd, term, timeoutMs = 350) {
  try {
    const raw = execFileSync(
      'git',
      ['grep', '-l', '-I', '-i', '-F', '--', term],
      {
        cwd,
        encoding: 'utf8',
        timeout: timeoutMs,
        maxBuffer: 256 * 1024,
        stdio: ['ignore', 'pipe', 'ignore'],
        windowsHide: true,
      },
    );
    return raw.split(/\r?\n/).map((l) => l.trim().replace(/\\/g, '/')).filter(Boolean);
  } catch (err) {
    if (typeof err?.stdout === 'string' && err.stdout.trim()) {
      return err.stdout.split(/\r?\n/).map((l) => l.trim().replace(/\\/g, '/')).filter(Boolean);
    }
    return [];
  }
}

/**
 * In-process replacement for the per-file `git grep -n` spawn: reads at most
 * 256 KiB of `file` (strictly contained in `cwd`), skips binary/NUL content and
 * returns up to 6 `<lineNo>:<line>` matches for `terms` (case-insensitive,
 * fixed-string), capped at `maxChars`. Falls back to the top of the file when
 * no term matches. Never spawns a subprocess.
 */
export function extractFileSnippet(cwd, file, terms, maxChars = 450) {
  try {
    const base = resolve(cwd);
    const full = resolve(base, file);
    if (!full.startsWith(base + sep) || !statSync(full).isFile()) return '';
    const fd = openSync(full, 'r');
    const raw = Buffer.alloc(MAX_SNIPPET_FILE_BYTES);
    let buf;
    try {
      buf = raw.subarray(0, readSync(fd, raw, 0, raw.length, 0));
    } finally {
      closeSync(fd);
    }
    if (buf.includes(0)) return '';
    const text = buf.toString('utf8');
    const needles = (Array.isArray(terms) ? terms : []).slice(0, 4)
      .map((t) => String(t).toLowerCase())
      .filter(Boolean);
    const lines = text.split(/\r?\n/);
    const hits = [];
    for (let i = 0; i < lines.length && hits.length < MAX_SNIPPET_LINES; i += 1) {
      const low = lines[i].toLowerCase();
      if (needles.some((n) => low.includes(n))) hits.push(`${i + 1}:${lines[i]}`);
    }
    return (hits.length > 0 ? hits.join('\n') : text.slice(0, maxChars)).trim().slice(0, maxChars);
  } catch {
    return '';
  }
}

/**
 * Shortlist up to 25 candidate files/snippets from a local git repository
 * WITHOUT alphabetical truncation bias:
 *   1. Explicitly named repo paths in the prompt are always prioritized first.
 *   2. Per-term `git grep -l -F` ranks every matching file across the ENTIRE
 *      repo by IDF rarity + multi-term hits + source-code preference.
 *   3. Compact snippets (<= 450 chars) are fetched only for the Top 25 files.
 */
export function collectRepoCandidates({
  cwd,
  terms,
  prompt = '',
  maxCandidates = DEFAULT_MAX_CANDIDATES,
  maxSnippetChars = 450,
} = {}) {
  if (!cwd) return [];
  const fileScores = new Map(); // file -> { score, matchedTerms: [] }
  const bump = (file, delta, term) => {
    const norm = String(file ?? '').trim().replace(/\\/g, '/');
    if (!norm || SKIP_FILE_RE.test(norm)) return;
    let entry = fileScores.get(norm);
    if (!entry) {
      entry = { score: 0, matchedTerms: [] };
      fileScores.set(norm, entry);
    }
    entry.score += delta;
    if (term && !entry.matchedTerms.includes(term)) entry.matchedTerms.push(term);
  };

  // 1. Explicit file paths mentioned in prompt get guaranteed top priority.
  for (const p of extractExplicitPaths(prompt)) {
    if (readSafeLocalSnippet(cwd, p, 32) !== null) {
      bump(p, 100, p);
    }
  }

  // 2. Per-term repo-wide file list with IDF rarity weighting (no alphabetical cap!).
  const safeTerms = Array.isArray(terms) ? terms.slice(0, 6) : [];
  for (let i = 0; i < safeTerms.length; i += 1) {
    const term = safeTerms[i];
    const files = gitGrepFilesForTerm(cwd, term);
    if (files.length === 0) continue;
    // Rare terms (matching 1..20 files) carry much higher signal than broad matches.
    const idf = 10 / Math.log2(files.length + 2);
    const rankBoost = (safeTerms.length - i) * 0.5;
    for (const f of files) {
      let score = idf + rankBoost;
      if (CODE_EXT_RE.test(f)) score += 2.0;
      if (DOC_FILE_RE.test(f)) score *= 0.35;
      if (/_test\.go$|\.(?:test|spec)\.[cm]?[jt]sx?$/i.test(f)) score *= 0.75;
      bump(f, score, term);
    }
  }

  // 3. Sort globally by score and extract compact snippets for the Top N only.
  const rankedFiles = Array.from(fileScores.entries())
    .sort((a, b) => (b[1].score - a[1].score) || a[0].localeCompare(b[0]))
    .slice(0, maxCandidates);

  const out = [];
  for (const [file, meta] of rankedFiles) {
    const snippet = extractFileSnippet(cwd, file, meta.matchedTerms, maxSnippetChars);
    if (snippet) {
      out.push({ id: file, source: 'repo', text: snippet });
    }
  }
  return out;
}

/**
 * Pre-Dispatch Context Slicer: ranks up to 25 local candidate files via
 * Gateway Decision Proxy (`node_rank_candidates`, ~200ms) and APPENDS a
 * compact `<aegis_suggested_files>` suffix (with Aider-style symbol signatures
 * and Cursor-style recent git context) so the static prompt prefix stays 100%
 * intact for KV prompt caching (85-95% cache hit rate).
 */
export async function sliceRelevantContext({
  cwd,
  prompt,
  decisionClient,
  enabled = isContextSlicerEnabled(),
  compactMode = false,
  topK = compactMode ? COMPACT_TOP_K : DEFAULT_TOP_K,
  minScore = DEFAULT_MIN_RANK_SCORE,
  maxBlockChars = compactMode ? COMPACT_CONTEXT_BLOCK_CHARS : MAX_CONTEXT_BLOCK_CHARS,
  collectFn = collectRepoCandidates,
  signaturesFn = extractFileSignatures,
  gitContextFn = collectRecentGitContext,
} = {}) {
  const original = String(prompt ?? '');
  const unchanged = { prompt: original, sliced: false, files: [] };
  if (!enabled || !decisionClient?.enabled || !cwd) return unchanged;
  if (original.trim().length < 24 || original.includes('<aegis_suggested_files')) return unchanged;

  const focus = extractTaskFocus(original);
  const terms = extractSearchTerms(focus);
  if (terms.length === 0) return unchanged;

  let candidates = collectFn({ cwd, terms, prompt: focus, maxCandidates: DEFAULT_MAX_CANDIDATES });
  if (!Array.isArray(candidates) || candidates.length < 2) {
    const precomputed = loadPrecomputedRepoMap(cwd);
    if (Array.isArray(precomputed) && precomputed.length >= 2) {
      candidates = precomputed.slice(0, DEFAULT_MAX_CANDIDATES);
    } else {
      return unchanged;
    }
  }

  const ranked = await decisionClient.rankCandidates({
    query: focus.slice(0, 1_500),
    candidates,
    top_k: topK,
  });
  const items = Array.isArray(ranked?.items) ? ranked.items : [];
  const chosen = items.filter((it) => it && typeof it.id === 'string' && Number(it.score) >= minScore);
  if (chosen.length === 0) return unchanged;

  const precomputedSyms = new Map();
  for (const c of candidates) {
    if (Array.isArray(c.symbols) && c.symbols.length > 0) precomputedSyms.set(c.id, c.symbols);
  }

  const lines = [
    '<aegis_suggested_files source="gemini-decision-2" note="High-relevance repo candidates ranked before turn 1; verify directly before editing.">',
  ];
  const files = [];
  let charBudget = lines[0].length + 40;
  for (const it of chosen) {
    const syms = precomputedSyms.get(it.id) || signaturesFn(cwd, it.id, compactMode ? 4 : 8);
    const symSuffix = syms.length > 0 ? ` | symbols: ${syms.join(', ')}` : '';
    const line = `- ${it.id} (relevance=${Number(it.score).toFixed(2)})${symSuffix}`;
    if (charBudget + line.length + 1 > maxBlockChars) break;
    lines.push(line);
    files.push(it.id);
    charBudget += line.length + 1;
  }
  if (!compactMode) {
    const recentGit = gitContextFn(cwd, Math.min(350, Math.max(0, maxBlockChars - charBudget - 48)));
    if (recentGit) {
      const gitBlock = `<aegis_recent_git>\n${recentGit}\n</aegis_recent_git>`;
      if (charBudget + gitBlock.length + 1 <= maxBlockChars) {
        lines.push(gitBlock);
      }
    }
  }
  lines.push('</aegis_suggested_files>');
  if (files.length === 0) return unchanged;

  const block = lines.join('\n');
  // Append AFTER original prompt so the static prefix (System/SOUL/Skills)
  // remains byte-identical across tasks for KV prompt caching.
  return {
    prompt: `${original}\n\n${block}`,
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
