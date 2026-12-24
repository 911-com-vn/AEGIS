// node-daemon/agy_retry_observer.mjs — F17-Δ7 #5:
// Parse Antigravity transcript.jsonl lines for silent `API error (attempt N)`
// retries (adapted from Orca `antigravity-turn-retries.ts`).

const RE_RETRY = /API error \(attempt (\d+)\):\s*(.+)/i;

export function parseAgyTranscriptRetryLine(rawLine) {
  let obj;
  try {
    obj = typeof rawLine === 'string' ? JSON.parse(rawLine) : rawLine;
  } catch {
    return null;
  }
  const text = String(obj?.message ?? obj?.error ?? obj?.text ?? '');
  const m = RE_RETRY.exec(text);
  if (!m) return null;
  return {
    attempt: Number.parseInt(m[1], 10),
    message: m[2].trim().slice(0, 240),
    ts: obj?.ts || obj?.created_at || null,
  };
}

export function parseAgyTranscriptRetries(ndjsonText) {
  const out = [];
  for (const line of String(ndjsonText ?? '').split('\n')) {
    if (!line.trim()) continue;
    const hit = parseAgyTranscriptRetryLine(line);
    if (hit) out.push(hit);
  }
  return out;
}
