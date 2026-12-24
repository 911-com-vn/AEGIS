// admin-console/src/lib/wave_g_ui.ts — F17-Δ17 helpers (#202..#250):
// Vim list nav, direction detection, safe markdown escaping, swipe detection,
// diff comments, quick commands, keybinding parser, and SSH recovery hints.

export function nextVimIndex(key: string, current: number, length: number): number | null {
  if (length <= 0) return null;
  if (key === 'j') return Math.min(length - 1, current + 1);
  if (key === 'k') return Math.max(0, current - 1);
  if (key === 'g') return 0;
  if (key === 'G') return length - 1;
  return null;
}

export function detectTextDirection(text: string): 'ltr' | 'rtl' {
  const rtlRe = /[\u0591-\u07FF\uFB1D-\uFDFD\uFE70-\uFEFC]/;
  const ltrRe = /[A-Za-zÀ-ỹ]/;
  for (const ch of text) {
    if (rtlRe.test(ch)) return 'rtl';
    if (ltrRe.test(ch)) return 'ltr';
  }
  return 'ltr';
}

export function escapeSafeHtml(input: string): string {
  return input
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

export function detectHistorySwipe(deltaX: number, deltaY: number, threshold = 48): 'back' | 'forward' | null {
  if (Math.abs(deltaX) < threshold || Math.abs(deltaX) <= Math.abs(deltaY) * 1.5) return null;
  return deltaX > 0 ? 'back' : 'forward';
}

export function parseKeybindingString(raw: string): { mod: boolean; shift: boolean; alt: boolean; key: string } | null {
  const parts = raw.split('+').map((p) => p.trim().toLowerCase()).filter(Boolean);
  if (parts.length === 0) return null;
  const key = parts[parts.length - 1];
  return {
    mod: parts.includes('mod') || parts.includes('ctrl') || parts.includes('cmd'),
    shift: parts.includes('shift'),
    alt: parts.includes('alt'),
    key,
  };
}

export function isSecondaryClick(button: number): boolean {
  return button !== 0;
}

export function classifySshRecoveryHint(errText: string): string {
  const t = errText.toLowerCase();
  if (t.includes('host key')) return 'Verify known_hosts fingerprint before reconnecting.';
  if (t.includes('permission denied')) return 'Check SSH key permissions and authorized_keys on target host.';
  if (t.includes('timed out') || t.includes('refused')) return 'Confirm remote host firewall and sshd service are reachable.';
  return 'Inspect node daemon logs and network connectivity.';
}

export interface DiffComment {
  file: string;
  line: number;
  body: string;
  createdAt: string;
}

export const DEFAULT_QUICK_COMMANDS: Array<{ label: string; command: string }> = [
  { label: 'Git status', command: 'git status -s' },
  { label: 'Go test', command: 'go test ./...' },
  { label: 'Console check:ui', command: 'npm --prefix admin-console run check:ui' },
];
