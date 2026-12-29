// node-daemon/executors/finding_evidence.mjs - check what a scan says it read.
//
// A finding quotes the lines it is about. The gateway has no checkout, so the
// node looks the quotes up in the commit that the run started from, in the
// harness repository (trusted_repo.mjs); what the agent made of its own clone
// does not count. The result travels beside the output, in the daemon's
// envelope, and names each quote by a hash: a quote that the gateway reads and
// the node did not check matches nothing.

import { createHash } from 'node:crypto';
import { getBase, trustedGit } from './trusted_repo.mjs';

const MAX_ANSWER = 256 * 1024; // what the gateway keeps of an answer
const MAX_FINDINGS = 10;
const MAX_FILES = 20;
const MAX_QUOTES = 5;
const MAX_QUOTE = 1000;
const MIN_QUOTE = 10; // letters and digits: "}" or "return nil" is everywhere
const MAX_BLOB = 2 * 1024 * 1024;

/** The end of what an agent says, put together as the gateway does it. */
export function createAnswer() {
  let text = '';
  return {
    add(type, ev) {
      const kind = String(type).replace(/^run\./, '');
      if (!['stdout', 'turn_event', 'output.delta', 'output.chunk'].includes(kind)) return;
      const said = Array.isArray(ev?.messages) ? ev.messages.filter((m) => m?.role === 'assistant' && typeof m.content === 'string').map((m) => m.content).join('\n') : '';
      const chunk = [ev?.line, ev?.text, ev?.delta, ev?.content, said].find((s) => typeof s === 'string' && s) ?? '';
      if (!chunk) return;
      text = (text + chunk + (kind.startsWith('output.') || chunk.endsWith('\n') ? '' : '\n')).slice(-MAX_ANSWER);
    },
    text: () => text,
  };
}

// By hand: a pattern would need time that grows with the square of the answer.
function outputBlocks(text) {
  const fence = '```aegis-output';
  const blocks = [];
  for (let at = text.indexOf(fence); at >= 0;) {
    const start = text.indexOf('\n', at + fence.length);
    if (start < 0) break;
    if (text.slice(at + fence.length, start).trim()) {
      at = text.indexOf(fence, start);
      continue;
    }
    const end = text.indexOf('\n```', start + 1);
    if (end < 0) break;
    blocks.push(text.slice(start + 1, end));
    at = text.indexOf(fence, end + 4);
  }
  return blocks;
}

/** The findings in the last output block that can be read. */
export function findingsOf(text) {
  for (const block of outputBlocks(String(text)).reverse()) {
    let out;
    try { out = JSON.parse(block); } catch { continue; }
    if (!out || typeof out !== 'object' || Array.isArray(out)) continue;
    return Array.isArray(out.outputs?.findings) ? out.outputs.findings : [];
  }
  return [];
}

/** The name of a quote; the gateway computes the same from the output. */
export const quoteID = (path, quote) => createHash('sha256').update(`${path}\0${quote}`).digest('hex');

// Whitespace at the ends of lines, and empty lines around the quote, may differ.
const trimLines = (s) => s.split('\n').map((l) => l.trimEnd()).join('\n');

/** The line where a quote starts, the nearest to the one that was named; 0 if it is not there. */
function findQuote(text, quote, near) {
  let best = 0;
  let line = 1;
  let from = 0;
  for (let at = text.indexOf(quote); at >= 0;) {
    for (let nl = text.indexOf('\n', from); nl >= 0 && nl < at; nl = text.indexOf('\n', nl + 1)) line += 1;
    from = at;
    if (!best || Math.abs(line - near) < Math.abs(best - near)) best = line;
    const next = text.indexOf('\n', at); // once a line is enough
    at = next < 0 ? -1 : text.indexOf(quote, next);
  }
  return best;
}

/** A file of a commit, or the reason why it does not count. A link is never followed. */
async function readFile(repo, commit, path) {
  if (typeof path !== 'string' || !path || path.length > 500 || /[\\\u0000-\u001f\u007f]/.test(path)
    || path.split('/').some((p) => p === '' || p === '.' || p === '..')) return { reason: 'not a path in the repository' };
  const entry = (await trustedGit(repo, ['--literal-pathspecs', 'ls-tree', '-z', '--full-tree', commit, '--', path])).split('\0')
    .map((l) => /^(\d+) (\w+) ([0-9a-f]+)\t([^]*)$/.exec(l)).find((m) => m?.[4] === path);
  if (!entry) return { reason: 'there is no such file at this commit' };
  if (!/^100(644|755)$/.test(entry[1])) return { reason: 'not a regular file' };
  return { blob: entry[3] };
}

async function readBlob(repo, file) {
  if (Number(await trustedGit(repo, ['cat-file', '-s', file.blob])) > MAX_BLOB) return { reason: 'the file is too large to check' };
  const data = await trustedGit(repo, ['cat-file', 'blob', file.blob], { encoding: 'buffer' });
  if (data.includes(0)) return { reason: 'not a text file' };
  return { text: trimLines(data.toString('utf8')), sha256: createHash('sha256').update(data).digest('hex') };
}

/**
 * Check the quotes and files of the findings in an answer.
 *
 * @param {{repo: string, answer: string}} opts repo is the harness repository
 * @returns {Promise<null | {error: string} | {commit: string, files: string[],
 *   checks: ({id: string, path: string, line: number, sha256: string} | {id: string, reason: string})[]}>}
 *   null when the answer has no findings. files are those that exist.
 */
export async function checkFindings({ repo, answer }) {
  const findings = findingsOf(answer).slice(0, MAX_FINDINGS);
  if (!findings.length) return null;
  try {
    const commit = await getBase(repo);
    const known = new Map();
    const file = async (path) => {
      if (!known.has(path)) known.set(path, await readFile(repo, commit, path));
      return known.get(path);
    };
    const check = async (path, quote, near) => {
      if (quote.length > MAX_QUOTE) return { reason: `the quote is longer than ${MAX_QUOTE} characters` };
      const wanted = trimLines(quote).replace(/^\n+|\n+$/g, '');
      if ((wanted.match(/[\p{L}\p{N}]/gu) ?? []).length < MIN_QUOTE) return { reason: `the quote has fewer than ${MIN_QUOTE} letters and digits` };
      const f = await file(path);
      if (f.reason) return f;
      f.content ??= await readBlob(repo, f);
      if (f.content.reason) return f.content;
      const line = findQuote(f.content.text, wanted, near);
      return line ? { path, line, sha256: f.content.sha256 } : { reason: 'the quote is not in the file at this commit' };
    };
    const checks = new Map();
    const files = new Set();
    for (const x of findings) {
      for (const path of Array.isArray(x?.files) ? x.files.slice(0, MAX_FILES) : []) if ((await file(path)).blob) files.add(path);
      for (const e of Array.isArray(x?.evidence) ? x.evidence.slice(0, MAX_QUOTES) : []) {
        if (typeof e?.path !== 'string' || typeof e.quote !== 'string') continue;
        const id = quoteID(e.path, e.quote);
        if (!checks.has(id)) checks.set(id, { id, ...await check(e.path, e.quote, Number(e.line) || 1) });
      }
    }
    return { commit, files: [...files], checks: [...checks.values()] };
  } catch (err) {
    return { error: String(err?.message ?? err).slice(0, 300) };
  }
}
