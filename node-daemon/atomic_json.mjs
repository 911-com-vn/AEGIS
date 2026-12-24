// node-daemon/atomic_json.mjs — F17-Δ13 #163:
// Atomic JSON persistence (tmp write -> fsync -> rename).

import { closeSync, mkdirSync, openSync, renameSync, writeFileSync, fsyncSync } from 'node:fs';
import { dirname } from 'node:path';

export function writeAtomicJson(filePath, data, { mode = 0o600 } = {}) {
  mkdirSync(dirname(filePath), { recursive: true, mode: 0o700 });
  const tmp = `${filePath}.${process.pid}.tmp`;
  const payload = JSON.stringify(data);
  const fd = openSync(tmp, 'w', mode);
  try {
    writeFileSync(fd, payload, 'utf8');
    fsyncSync(fd);
  } finally {
    closeSync(fd);
  }
  renameSync(tmp, filePath);
}
