// node-daemon/handoff.mjs — F17-Δ5 #1: Structured Session Handoff Packet (32k chars).
//
// Adopted from OpenBot's replacement-session handoff budget so switching
// engines/models mid-task (e.g. claude quota hit -> opencode/agy) transfers
// bounded, high-signal context instead of dumping raw transcripts.

export const HANDOFF_BUDGET = Object.freeze({
  TOTAL: 32000,
  RECENT_MESSAGES: 22000,
  OLDER_EXCERPTS: 4000,
  FAILED_ATTEMPTS: 2000,
  WORK_STEPS: 2000,
  INSTRUCTIONS: 2000,
});

// PaperClip-style Budget-Aware Compact Mode when a Work Item has <25% budget
// remaining or explicitly requests compact_context=true.
export const COMPACT_HANDOFF_BUDGET = Object.freeze({
  TOTAL: 12000,
  RECENT_MESSAGES: 7500,
  OLDER_EXCERPTS: 1000,
  FAILED_ATTEMPTS: 1500,
  WORK_STEPS: 1000,
  INSTRUCTIONS: 1000,
});

// Manus-style Age-Based Observation Masking: keep full tool outputs for the
// newest N messages; collapse older verbose tool outputs to 1-line placeholders.
export const OBSERVATION_KEEP_RECENT = 3;
const OBSERVATION_MASK_MIN_CHARS = 500;

/**
 * Append a dynamic section (handoff, replay, suggested files) AFTER the static
 * prompt prefix for KV prompt caching, deduplicating if already present.
 */
export function appendDynamicSection(basePrompt, section) {
  const base = String(basePrompt ?? '').trimEnd();
  const extra = String(section ?? '').trim();
  if (!extra) return String(basePrompt ?? '');
  if (!base) return extra;
  // Orca-style dedup: skip if the exact section or its opening heading is already embedded.
  const firstLine = extra.split('\n', 1)[0].trim();
  if (base.includes(extra) || (firstLine.length >= 12 && base.includes(firstLine))) {
    return String(basePrompt ?? '');
  }
  return `${base}\n\n${extra}`;
}

function truncateTail(text, maxChars) {
  if (maxChars <= 0 || !text) return '';
  if (text.length <= maxChars) return text;
  const marker = '…[truncated]\n';
  if (maxChars <= marker.length) return text.slice(-maxChars);
  return marker + text.slice(-(maxChars - marker.length));
}

function truncateHead(text, maxChars) {
  if (maxChars <= 0 || !text) return '';
  if (text.length <= maxChars) return text;
  const marker = '\n…[truncated]';
  if (maxChars <= marker.length) return text.slice(0, maxChars);
  return text.slice(0, maxChars - marker.length) + marker;
}

function isToolLikeMessage(m) {
  const role = String(m?.role || '').toLowerCase();
  return role === 'tool' || role === 'tool_result' || role === 'observation';
}

function formatMessage(m, ageFromNewest = 0) {
  const id = m.id ? `[${m.id}] ` : '';
  const role = m.role || 'unknown';
  const body = String(m.content ?? '').trim();
  // Age-based observation masking: keep newest OBSERVATION_KEEP_RECENT turns intact,
  // mask older verbose tool outputs while preserving the first line for continuity.
  if (ageFromNewest >= OBSERVATION_KEEP_RECENT && isToolLikeMessage(m) && body.length > OBSERVATION_MASK_MIN_CHARS) {
    const firstLine = body.split(/\r?\n/, 1)[0].slice(0, 120);
    return `${id}${role}: ${firstLine} … [omitted older tool output: ${body.length} chars]`;
  }
  return `${id}${role}: ${body}`;
}

function packFromNewest(messages, maxChars) {
  const kept = [];
  let used = 0;
  let splitIdx = messages.length;
  for (let i = messages.length - 1; i >= 0; i -= 1) {
    const ageFromNewest = (messages.length - 1) - i;
    const line = formatMessage(messages[i], ageFromNewest);
    const cost = line.length + (kept.length > 0 ? 1 : 0);
    if (used + cost > maxChars) {
      if (kept.length === 0) {
        kept.unshift(truncateTail(line, maxChars));
        splitIdx = i;
      }
      break;
    }
    kept.unshift(line);
    used += cost;
    splitIdx = i;
  }
  return { text: kept.join('\n'), splitIdx };
}

function packExcerpts(messages, maxChars) {
  if (messages.length === 0 || maxChars <= 0) return '';
  const out = [];
  let used = 0;
  for (const m of messages) {
    const raw = formatMessage(m);
    const snippet = raw.length > 300 ? raw.slice(0, 297) + '…' : raw;
    const cost = snippet.length + (out.length > 0 ? 1 : 0);
    if (used + cost > maxChars) break;
    out.push(snippet);
    used += cost;
  }
  return out.join('\n');
}

/**
 * Build a deterministic, budget-bounded handoff packet capped at 32,000 chars.
 *
 * @param {{
 *   fromEngine?: string,
 *   toEngine?: string,
 *   sessionId?: string,
 *   messages?: Array<{id?: string, role?: string, content?: string}>,
 *   workSteps?: Array<string|{step?: string, summary?: string}>,
 *   instructions?: string,
 *   references?: string[],
 *   budget?: Partial<typeof HANDOFF_BUDGET>,
 * }} input
 * @returns {{ text: string, chars: number, includedRecent: number, includedOlder: number, truncated: boolean }}
 */
export function buildHandoffPacket(input = {}) {
  const defaultBudget = input.compactMode ? COMPACT_HANDOFF_BUDGET : HANDOFF_BUDGET;
  const b = { ...defaultBudget, ...(input.budget || {}) };
  const messages = Array.isArray(input.messages) ? input.messages : [];
  const workStepsRaw = Array.isArray(input.workSteps) ? input.workSteps : [];
  const failedRaw = Array.isArray(input.failedAttempts) ? input.failedAttempts : [];
  const refs = Array.isArray(input.references) ? input.references.filter(Boolean) : [];

  const headerLines = [
    '## AEGIS Session Handoff',
    input.sessionId ? `session_id: ${input.sessionId}` : null,
    input.fromEngine || input.toEngine
      ? `transition: ${input.fromEngine || 'unknown'} -> ${input.toEngine || 'unknown'}`
      : null,
  ].filter(Boolean);
  const header = headerLines.join('\n');

  const instrParts = [];
  if (input.instructions) instrParts.push(String(input.instructions).trim());
  if (refs.length > 0) instrParts.push('References:\n' + refs.map((r) => `- ${r}`).join('\n'));
  const instrText = truncateHead(instrParts.join('\n\n'), b.INSTRUCTIONS);

  const failedText = truncateTail(
    failedRaw
      .map((f, idx) => {
        if (typeof f === 'string') return `- ${f}`;
        if (!f || typeof f !== 'object') return '';
        const attempt = f.attempt ?? idx + 1;
        const cat = f.category ? `[${f.category}] ` : '';
        const cmd = f.command ? `(${f.command}) ` : '';
        const hint = String(f.hint || f.error || f.summary || '').trim();
        return hint ? `- attempt #${attempt}: ${cat}${cmd}${hint}` : '';
      })
      .filter(Boolean)
      .join('\n'),
    b.FAILED_ATTEMPTS ?? 2000,
  );

  const stepsText = truncateTail(
    workStepsRaw
      .map((s) => (typeof s === 'string' ? s : s?.summary || s?.step || ''))
      .filter(Boolean)
      .map((s) => `- ${s}`)
      .join('\n'),
    b.WORK_STEPS,
  );

  // Reserve space for header + section titles before filling recent/older.
  const fixedSections = [];
  if (instrText) fixedSections.push(`### Instructions & References\n${instrText}`);
  if (failedText) fixedSections.push(`### Failed Attempts (DO NOT REPEAT)\n${failedText}`);
  if (stepsText) fixedSections.push(`### Work Steps\n${stepsText}`);
  const overhead = header.length + fixedSections.reduce((n, s) => n + s.length + 2, 0) + 64;
  const msgPool = Math.max(0, b.TOTAL - overhead);
  const recentCap = Math.min(b.RECENT_MESSAGES, msgPool);
  const recentPack = packFromNewest(messages, recentCap);

  const olderMsgs = messages.slice(0, recentPack.splitIdx);
  const olderCap = Math.min(b.OLDER_EXCERPTS, Math.max(0, msgPool - recentPack.text.length));
  const olderText = packExcerpts(olderMsgs, olderCap);

  const sections = [header];
  if (instrText) sections.push(`### Instructions & References\n${instrText}`);
  if (failedText) sections.push(`### Failed Attempts (DO NOT REPEAT)\n${failedText}`);
  if (olderText) sections.push(`### Earlier Excerpts\n${olderText}`);
  if (stepsText) sections.push(`### Work Steps\n${stepsText}`);
  if (recentPack.text) sections.push(`### Recent Messages\n${recentPack.text}`);

  let text = sections.join('\n\n');
  let truncated = recentPack.splitIdx > 0 || (olderMsgs.length > 0 && !olderText);
  if (text.length > b.TOTAL) {
    text = truncateHead(text, b.TOTAL);
    truncated = true;
  }

  return {
    text,
    chars: text.length,
    includedRecent: messages.length - recentPack.splitIdx,
    includedOlder: olderText ? olderText.split('\n').length : 0,
    truncated,
  };
}
