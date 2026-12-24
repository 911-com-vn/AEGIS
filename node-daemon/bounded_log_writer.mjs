// node-daemon/bounded_log_writer.mjs — F17-Δ18 #285:
// Bounded rotating log writer preventing daemon logs from filling VPS disk.

import fs from 'node:fs';
import path from 'node:path';

export function createBoundedLogWriter(filePath, { maxBytes = 5 * 1024 * 1024 } = {}) {
  const dir = path.dirname(filePath);
  let currentSize = 0;
  try {
    fs.mkdirSync(dir, { recursive: true });
    if (fs.existsSync(filePath)) currentSize = fs.statSync(filePath).size;
  } catch {
    // degrade silently if path is unavailable
  }

  function rotateIfNeeded(addBytes) {
    if (currentSize + addBytes <= maxBytes) return;
    try {
      const backup = `${filePath}.1`;
      if (fs.existsSync(backup)) fs.unlinkSync(backup);
      if (fs.existsSync(filePath)) fs.renameSync(filePath, backup);
      currentSize = 0;
    } catch {
      currentSize = 0;
    }
  }

  return {
    write(line) {
      const text = line.endsWith('\n') ? line : `${line}\n`;
      const bytes = Buffer.byteLength(text, 'utf8');
      rotateIfNeeded(bytes);
      try {
        fs.appendFileSync(filePath, text, 'utf8');
        currentSize += bytes;
        return true;
      } catch {
        return false;
      }
    },
    size: () => currentSize,
    path: filePath,
  };
}
