// node-daemon/handoff.mjs — F17-Δ5 #1: Structured Session Handoff Packet (32k chars).
//
// Adopted from OpenBot's replacement-session handoff budget so switching
// engines/models mid-task (e.g. claude quota hit -> opencode/agy) transfers
// bounded, high-signal context instead of dumping raw transcripts.

export const HANDOFF_BUDGET = Object.freeze({
  TOTAL: 32000,
  RECENT_MESSAGES: 24000,
  OLDER_EXCERPTS: 4000,
  WORK_STEPS: 2000,
  INSTRUCTIONS: 2000,
});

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

function formatMessage(m) {
  const id = m.id ? `[${m.id}] ` : '';
  const role = m.role || 'unknown';
  const body = String(m.content ?? '').trim();
  return `${id}${role}: ${body}`;
}

function packFromNewest(messages, maxChars) {
  const kept = [];
  let used = 0;
  let splitIdx = messages.length;
  for (let i = messages.length - 1; i >= 0; i -= 1) {
    const line = formatMessage(messages[i]);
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
  const b = { ...HANDOFF_BUDGET, ...(input.budget || {}) };
  const messages = Array.isArray(input.messages) ? input.messages : [];
  const workStepsRaw = Array.isArray(input.workSteps) ? input.workSteps : [];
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
