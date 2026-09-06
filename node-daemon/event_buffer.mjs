// node-daemon/event_buffer.mjs — Persistent event buffer (arch §11.1)
//
// Stores events as newline-delimited JSON (JSONL) in a rotating file.
// When the current file exceeds maxBytes, it is rotated to <name>.<N>
// and a fresh file is started. replay() returns all events in order.
//
// This is the foundation for surviving Gateway outages: when the tunnel
// is down, events are written here; when it reconnects, replay() reads
// them and the daemon re-sends them via the tunnel.

import fs from 'node:fs/promises';
import path from 'node:path';

/**
 * @param {{dir: string, maxBytes?: number, fileName?: string}} opts
 */
export async function createEventBuffer(opts) {
  const dir = opts.dir;
  const maxBytes = opts.maxBytes ?? 200 * 1024 * 1024; // 200MB default
  const fileName = opts.fileName ?? 'events.log';
  const filePath = path.join(dir, fileName);

  await fs.mkdir(dir, { recursive: true });

  let currentSize = 0;
  let writeStream = null;
  let rotateIndex = 0;

  async function openWriteStream() {
    if (writeStream) return writeStream;
    writeStream = (await import('node:fs')).createWriteStream(filePath, { flags: 'a' });
    // Best-effort: estimate existing size
    try {
      const stat = await fs.stat(filePath);
      currentSize = stat.size;
    } catch {
      currentSize = 0;
    }
    writeStream.on('error', () => { /* swallow — flush will surface */ });
    return writeStream;
  }
  await openWriteStream();

  // Scan dir for highest existing rotated index so we don't overwrite
  // previously rotated files on restart.
  try {
    const existing = await fs.readdir(dir);
    const indices = existing
      .filter((f) => f.startsWith(fileName + '.') && f !== fileName)
      .map((f) => Number(f.split('.').pop()))
      .filter((n) => Number.isFinite(n));
    rotateIndex = indices.length === 0 ? 0 : Math.max(...indices) + 1;
  } catch {
    // dir already ensured via mkdir above; ignore
  }

  async function rotate() {
    if (writeStream) {
      await new Promise((res) => writeStream.end(res));
      writeStream = null;
    }
    const rotated = path.join(dir, `${fileName}.${rotateIndex++}`);
    await fs.rename(filePath, rotated);
    currentSize = 0;
    await openWriteStream();
  }

  return {
    /**
     * Append an event to the buffer. Object is serialized as JSON.
     */
    async append(event) {
      const line = JSON.stringify(event) + '\n';
      const size = Buffer.byteLength(line);
      if (currentSize + size > maxBytes) {
        await rotate();
      }
      const ws = await openWriteStream();
      ws.write(line);
      currentSize += size;
    },

    /**
     * Flush pending writes. Await this before replay() for accurate results.
     */
    async flush() {
      if (!writeStream) return;
      // End the stream (flushes pending writes) and reopen in append mode so
      // future appends still work. end()'s callback fires only after all
      // queued writes are drained to disk.
      await new Promise((res) => {
        writeStream.end(res);
      });
      writeStream = null;
      await openWriteStream();
    },

    /**
     * Replay all buffered events in order. Reads the active file plus
     * any rotated files (oldest first).
     * @returns {Promise<Array<object>>}
     */
    async replay() {
      const all = [];
      // Rotated files first (in rotation order, oldest first)
      const files = await fs.readdir(dir);
      const rotated = files
        .filter((f) => f.startsWith(fileName + '.') && f !== fileName)
        .sort((a, b) => {
          const ai = Number(a.split('.').pop());
          const bi = Number(b.split('.').pop());
          return ai - bi;
        });
      for (const f of rotated) {
        const data = await fs.readFile(path.join(dir, f), 'utf8');
        for (const line of data.split('\n')) {
          if (!line) continue;
          all.push(JSON.parse(line));
        }
      }
      // Active file
      try {
        const data = await fs.readFile(filePath, 'utf8');
        for (const line of data.split('\n')) {
          if (!line) continue;
          all.push(JSON.parse(line));
        }
      } catch (e) {
        if (e.code !== 'ENOENT') throw e;
      }
      return all;
    },
  };
}
