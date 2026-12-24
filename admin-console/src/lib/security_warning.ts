// admin-console/src/lib/security_warning.ts — F17-Δ7 #10:
// Extract risky Allow Always warnings from ACP option `_meta['agy.security.warning']`.

export const SECURITY_WARNING_MAX_CHARS = 512;

export function extractSecurityWarning(options: unknown): string | null {
  if (!Array.isArray(options)) return null;
  for (const opt of options) {
    if (!opt || typeof opt !== 'object') continue;
    const meta = (opt as { _meta?: Record<string, unknown> })._meta;
    const warn = meta?.['agy.security.warning'] as { title?: string; message?: string } | undefined;
    const text = warn?.message?.trim() || warn?.title?.trim();
    if (text) return text.slice(0, SECURITY_WARNING_MAX_CHARS);
  }
  return null;
}
