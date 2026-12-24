// node-daemon/version_compare.mjs — F17-Δ9 #8:
// Calendar (YYYY.MM.DD) vs Semver (X.Y.Z) version comparator.

export function classifyVersionFormat(raw) {
  const s = String(raw ?? '').trim().replace(/^v/i, '');
  const major = Number.parseInt(s.split('.')[0] ?? '', 10);
  if (!Number.isFinite(major)) return 'unknown';
  return major >= 2000 ? 'calendar' : 'semver';
}

export function compareFlexibleVersions(a, b) {
  const pa = String(a ?? '').trim().replace(/^v/i, '').split(/[.-]/).slice(0, 3).map((n) => Number.parseInt(n, 10) || 0);
  const pb = String(b ?? '').trim().replace(/^v/i, '').split(/[.-]/).slice(0, 3).map((n) => Number.parseInt(n, 10) || 0);
  for (let i = 0; i < 3; i += 1) {
    if ((pa[i] ?? 0) !== (pb[i] ?? 0)) return (pa[i] ?? 0) < (pb[i] ?? 0) ? -1 : 1;
  }
  return 0;
}
