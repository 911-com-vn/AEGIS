// node-daemon/runtime_blocklist.mjs — Provider CLI version blocklist guard
// (F17-Δ4 #4, adapted from openbot-hub/openbot `provider-runtime-blocklist.json`).

import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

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
