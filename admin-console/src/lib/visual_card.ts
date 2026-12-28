// admin-console/src/lib/visual_card.ts — F17-Δ10 #100:
// Fail-closed allowlist validator & sanitizer for agent visual card HTML.

const ALLOWED_TAGS = new Set([
  'div', 'span', 'p', 'br', 'hr', 'strong', 'b', 'em', 'i', 'u', 's',
  'code', 'pre', 'blockquote', 'small', 'ul', 'ol', 'li', 'dl', 'dt', 'dd',
  'table', 'thead', 'tbody', 'tfoot', 'tr', 'th', 'td', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'a',
]);
const GLOBAL_ATTRS = new Set(['class', 'title', 'dir', 'role', 'aria-label']);
const TAG_ATTRS: Record<string, Set<string>> = {
  a: new Set(['href', 'target', 'rel']),
  td: new Set(['colspan', 'rowspan']),
  th: new Set(['colspan', 'rowspan']),
};
const VOID_TAGS = new Set(['br', 'hr']);

const ALLOWED_REL_TOKENS = new Set(['noopener', 'noreferrer', 'nofollow']);
const UNSAFE_CLASS_BASE_RE = /^(?:fixed|absolute|sticky|inset(?:-[xy])?-.+|top-.+|bottom-.+|left-.+|right-.+|z-.+|w-screen|h-screen|min-h-screen|max-h-screen|opacity-0|pointer-events-.+)$/i;

function isSafeClassAttr(raw: string): boolean {
  const tokens = raw.trim().split(/\s+/).filter(Boolean);
  for (const tok of tokens) {
    // Strip Tailwind responsive/state/important prefixes (e.g., md:!fixed, hover:z-50).
    const base = tok.split(':').pop()?.replace(/^!+/, '') ?? '';
    if (!/^[a-zA-Z0-9_/-]+$/.test(base) || UNSAFE_CLASS_BASE_RE.test(base)) {
      return false;
    }
  }
  return true;
}

function isSafeRelAttr(raw: string): boolean {
  const tokens = raw.trim().toLowerCase().split(/\s+/).filter(Boolean);
  return tokens.length > 0 && tokens.every((t) => ALLOWED_REL_TOKENS.has(t));
}

function isSafeHref(raw: string): boolean {
  const decoded = raw
    .replace(/&#x([0-9a-f]+);?/gi, (_, h) => {
      const cp = Number.parseInt(h, 16);
      return Number.isFinite(cp) && cp >= 0 && cp <= 0x10ffff ? String.fromCodePoint(cp) : '';
    })
    .replace(/&#([0-9]+);?/g, (_, d) => {
      const cp = Number.parseInt(d, 10);
      return Number.isFinite(cp) && cp >= 0 && cp <= 0x10ffff ? String.fromCodePoint(cp) : '';
    })
    .replace(/&colon;?/gi, ':')
    .replace(/&(tab|newline);?/gi, '')
    .replace(/[\u0000-\u0020\u007f]+/g, '')
    .toLowerCase();
  return decoded.startsWith('https://') || decoded.startsWith('http://');
}

const escText = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
const escAttr = (s: string) => escText(s).replace(/"/g, '&quot;');

function parseAndSanitize(html: string): { safe: boolean; sanitized: string } {
  if (typeof html !== 'string' || !html) return { safe: false, sanitized: '' };
  if (html.includes('\u0000') || html.includes('<!--') || html.includes('<![') || html.includes('<?') || /<!doctype/i.test(html)) {
    return { safe: false, sanitized: '' };
  }
  let out = '';
  for (let i = 0; i < html.length; ) {
    const lt = html.indexOf('<', i);
    if (lt === -1) {
      out += escText(html.slice(i));
      break;
    }
    if (lt > i) out += escText(html.slice(i, lt));
    const gt = html.indexOf('>', lt + 1);
    if (gt === -1) return { safe: false, sanitized: '' };
    const rawTag = html.slice(lt + 1, gt);
    if (rawTag.includes('<')) return { safe: false, sanitized: '' };
    const trimmed = rawTag.trim();
    if (!trimmed) return { safe: false, sanitized: '' };
    if (trimmed.startsWith('/')) {
      const closeName = trimmed.slice(1).trim().toLowerCase();
      if (!/^[a-z][a-z0-9]*$/.test(closeName) || !ALLOWED_TAGS.has(closeName) || VOID_TAGS.has(closeName)) {
        return { safe: false, sanitized: '' };
      }
      out += `</${closeName}>`;
      i = gt + 1;
      continue;
    }
    const body = trimmed.endsWith('/') ? trimmed.slice(0, -1).trim() : trimmed;
    const m = /^([a-zA-Z][a-zA-Z0-9]*)(?:\s+([\s\S]*))?$/.exec(body);
    if (!m) return { safe: false, sanitized: '' };
    const tag = m[1].toLowerCase();
    if (!ALLOWED_TAGS.has(tag)) return { safe: false, sanitized: '' };

    const attrSrc = m[2] ?? '';
    const attrs: Array<[string, string]> = [];
    for (let pos = 0; pos < attrSrc.length; ) {
      while (pos < attrSrc.length && /\s/.test(attrSrc[pos])) pos += 1;
      if (pos >= attrSrc.length) break;
      const start = pos;
      while (pos < attrSrc.length && /[a-zA-Z0-9_-]/.test(attrSrc[pos])) pos += 1;
      const name = attrSrc.slice(start, pos).toLowerCase();
      if (!name || name.startsWith('on') || (!GLOBAL_ATTRS.has(name) && !TAG_ATTRS[tag]?.has(name))) {
        return { safe: false, sanitized: '' };
      }
      while (pos < attrSrc.length && /\s/.test(attrSrc[pos])) pos += 1;
      if (attrSrc[pos] !== '=') return { safe: false, sanitized: '' };
      pos += 1;
      while (pos < attrSrc.length && /\s/.test(attrSrc[pos])) pos += 1;
      if (pos >= attrSrc.length) return { safe: false, sanitized: '' };
      let val = '';
      const q = attrSrc[pos];
      if (q === '"' || q === "'") {
        const end = attrSrc.indexOf(q, pos + 1);
        if (end === -1) return { safe: false, sanitized: '' };
        val = attrSrc.slice(pos + 1, end);
        pos = end + 1;
      } else {
        const vStart = pos;
        while (pos < attrSrc.length && !/[\s"'=<>`]/.test(attrSrc[pos])) pos += 1;
        if (pos === vStart) return { safe: false, sanitized: '' };
        val = attrSrc.slice(vStart, pos);
      }
      if (name === 'href' && !isSafeHref(val)) return { safe: false, sanitized: '' };
      if (name === 'rel' && !isSafeRelAttr(val)) return { safe: false, sanitized: '' };
      if (name === 'class' && !isSafeClassAttr(val)) return { safe: false, sanitized: '' };
      if (name === 'target' && val !== '_blank' && val !== '_self') return { safe: false, sanitized: '' };
      if ((name === 'colspan' || name === 'rowspan') && !/^\d{1,3}$/.test(val)) return { safe: false, sanitized: '' };
      if (name === 'dir' && !/^(ltr|rtl|auto)$/i.test(val)) return { safe: false, sanitized: '' };
      if (tag === 'a' && name === 'rel') continue;
      attrs.push([name, val]);
    }
    if (tag === 'a') attrs.push(['rel', 'noopener noreferrer']);
    const attrStr = attrs.map(([k, v]) => ` ${k}="${escAttr(v)}"`).join('');
    out += VOID_TAGS.has(tag) ? `<${tag}${attrStr} />` : `<${tag}${attrStr}>`;
    i = gt + 1;
  }
  return { safe: true, sanitized: out };
}

export const isSafeVisualCardHTML = (html: string): boolean => parseAndSanitize(html).safe;
export const sanitizeVisualCardHTML = (html: string): string => {
  const res = parseAndSanitize(html);
  return res.safe ? res.sanitized : '';
};
