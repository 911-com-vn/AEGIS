import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { checkHeartbeat, DEFAULT_MAX_STALE_MS, touchHeartbeat } from '../watchdog.mjs';

test('heartbeat watchdog detects fresh vs stale (>10m) timestamps', () => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-hb-'));
  try {
    const file = join(dir, 'heartbeat.json');
    const t0 = 1_700_000_000_000;
    touchHeartbeat(file, t0);

    const ok = checkHeartbeat(file, { now: t0 + 60_000 });
    assert.equal(ok.healthy, true);
    assert.equal(ok.ageMs, 60_000);

    const stale = checkHeartbeat(file, { now: t0 + DEFAULT_MAX_STALE_MS + 1 });
    assert.equal(stale.healthy, false);
    assert.equal(stale.reason, 'stale_heartbeat');
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
