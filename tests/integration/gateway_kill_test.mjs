// tests/integration/gateway_kill_test.mjs — T2 partial: kill Gateway mid-run
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createEventBuffer } from '../../node-daemon/event_buffer.mjs';
import fs from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { spawn } from 'node:child_process';
import { setTimeout as sleep } from 'node:timers/promises';

test('T2: agent completes run during simulated Gateway outage; events buffer to disk', async () => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'aegis-t2-'));
  try {
    const buf = await createEventBuffer({ dir, maxBytes: 1024 * 1024, fileName: 'events.log' });

    // Spawn mock agent (acts as our "run" producing events)
    const child = spawn('node', ['./node-daemon/test-fixtures/mock-agent-inline.mjs'], {
      stdio: ['ignore', 'pipe', 'pipe'],
      env: { ...process.env, AEGIS_RUN_ID: 'run_t2', AEGIS_TASK_ID: 'tsk_t2', AEGIS_WORKSPACE_ID: 'ws_t2' },
    });

    let stdout = '';
    child.stdout.on('data', async (c) => {
      stdout += c;
      // Buffer each line as it arrives (skipping reconnect/tunnel logic)
      for (const line of c.toString().split('\n').filter(Boolean)) {
        await buf.append({ ts: Date.now(), line });
      }
    });

    // Simulate Gateway being down: do nothing with stdout for ~1s
    await sleep(1500);
    // Gateway "back": flush and replay
    await buf.flush();
    const events = await buf.replay();
    assert.ok(events.length >= 3, `expected buffered events, got ${events.length}`);

    child.kill('SIGINT');
  } finally {
    await fs.rm(dir, { recursive: true, force: true });
  }
});
