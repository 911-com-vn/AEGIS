// node-daemon/runtime_blocklist.mjs — Provider CLI version blocklist guard
// (F17-Δ4 #4, adapted from openbot-hub/openbot `provider-runtime-blocklist.json`).

import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { compareFlexibleVersions } from './version_compare.mjs';

const DEFAULT_PATH = join(dirname(fileURLToPath(import.meta.url)), 'provider-runtime-blocklist.json');

export function loadRuntimeBlocklist(filePath = DEFAULT_PATH) {
  try {
    const parsed = JSON.parse(readFileSync(filePath, 'utf8'));
    return parsed && typeof parsed.engines === 'object' ? parsed.engines : {};
  } catch {
    return {};
  }
}

export function normalizeCliVersion(raw) {
  const m = /(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)/.exec(String(raw ?? ''));
  return m ? m[1] : String(raw ?? '').trim();
}

export function isBlockedRuntimeVersion(engine, version, blocklist = loadRuntimeBlocklist()) {
  const list = blocklist?.[String(engine ?? '').trim().toLowerCase()];
  if (!Array.isArray(list) || list.length === 0) return false;
  const v = normalizeCliVersion(version);
  if (!v) return false;
  return list.includes(v);
}

// F17-Δ6 #2: ACP minimum version floors (adapted from Orca acp-minimum-versions.ts).
export const ACP_MINIMUM_VERSIONS = Object.freeze({
  opencode: Object.freeze(['1.18.31', '2.0.14']),
  opencode2: Object.freeze(['2.0.14']),
  agy: Object.freeze(['1.5.5']),
  antigravity: Object.freeze(['1.5.5']),
});

export function compareSemver(a, b) {
  return compareFlexibleVersions(normalizeCliVersion(a), normalizeCliVersion(b));
}

export function cursorMinimumVersion(version) {
  const major = Number.parseInt(normalizeCliVersion(version).split('.')[0] ?? '', 10);
  return major >= 2 && major < 2000 ? '2.0.13' : '2026.10.21';
}

export function meetsMinimumRuntimeVersion(engine, version) {
  const key = String(engine ?? '').trim().toLowerCase();
  const norm = normalizeCliVersion(version);
  if (!norm) return { ok: false, minimum: null, reason: 'missing_version' };
  if (key === 'cursor') {
    const min = cursorMinimumVersion(norm);
    return { ok: compareSemver(norm, min) >= 0, minimum: min };
  }
  const floors = ACP_MINIMUM_VERSIONS[key];
  if (!floors || floors.length === 0) return { ok: true, minimum: null };
  // Same major release line floor wins when multiple release lines exist (e.g. OpenCode 1.x vs 2.x).
  const major = Number.parseInt(norm.split('.')[0] ?? '', 10);
  const matched = floors.find((f) => Number.parseInt(f.split('.')[0] ?? '', 10) === major) ?? floors[0];
  return { ok: compareSemver(norm, matched) >= 0, minimum: matched };
}
