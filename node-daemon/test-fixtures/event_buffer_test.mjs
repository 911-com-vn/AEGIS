// node-daemon/test-fixtures/event_buffer_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { createEventBuffer } from '../event_buffer.mjs';

test('createEventBuffer writes, rotates, and replays', async () => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'aegis-buf-'));
  try {
    const buf = await createEventBuffer({
      dir,
      maxBytes: 1024, // 1KB cap for fast test
      fileName: 'events.log',
    });

    // Write 10 small events
    for (let i = 0; i < 10; i++) {
      await buf.append({ seq: i, payload: `event-${i}` });
    }
    await buf.flush();

    const events = await buf.replay();
    assert.equal(events.length, 10, `expected 10 events, got ${events.length}`);
    assert.equal(events[0].seq, 0);
    assert.equal(events[9].seq, 9);
  } finally {
    await fs.rm(dir, { recursive: true, force: true });
  }
});

test('createEventBuffer rotates file when cap exceeded', async () => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'aegis-buf-'));
  try {
    const buf = await createEventBuffer({
      dir,
      maxBytes: 200,
      fileName: 'events.log',
    });
    // Write enough events to trigger rotation
    for (let i = 0; i < 20; i++) {
      await buf.append({ seq: i, payload: 'x'.repeat(50) });
    }
    await buf.flush();

    // Read all files in dir
    const files = await fs.readdir(dir);
    const rotated = files.filter((f) => f.includes('.log.'));
    assert.ok(rotated.length >= 1, `expected rotated file, got files: ${files.join(', ')}`);
  } finally {
    await fs.rm(dir, { recursive: true, force: true });
  }
});
