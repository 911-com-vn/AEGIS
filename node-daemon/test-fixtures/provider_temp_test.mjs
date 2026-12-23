// node-daemon/test-fixtures/provider_temp_test.mjs — F17-Δ4 #1 tests
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdtempSync, mkdirSync, rmSync, utimesSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import {
  ProviderTempDiskSpaceError,
  createRunTemp,
  minFreeBytesFromEnv,
  sweepProviderTemp,
} from '../provider_temp.mjs';

test('createRunTemp provisions isolated TMP/TEMP/TMPDIR and cleans up', () => {
  const root = mkdtempSync(join(tmpdir(), 'aegis-pt-root-'));
  try {
    const t = createRunTemp({ root, diskFreeFn: () => 5 * 1024 ** 3 });
    assert.ok(existsSync(t.dir));
    assert.equal(t.env.TMP, t.dir);
    assert.equal(t.env.TEMP, t.dir);
    assert.equal(t.env.TMPDIR, t.dir);
    t.cleanup();
    t.cleanup(); // idempotent
    assert.equal(existsSync(t.dir), false);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test('createRunTemp fails closed when free disk space is below threshold', () => {
  const root = mkdtempSync(join(tmpdir(), 'aegis-pt-low-'));
  try {
    assert.throws(
      () => createRunTemp({ root, minFreeBytes: 1024 ** 3, diskFreeFn: () => 128 }),
      (err) => err instanceof ProviderTempDiskSpaceError && err.code === 'temp_disk_space',
    );
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test('sweepProviderTemp removes stale run-* dirs and keeps recent ones', () => {
  const root = mkdtempSync(join(tmpdir(), 'aegis-pt-sweep-'));
  try {
    const oldDir = join(root, 'run-old');
    const newDir = join(root, 'run-new');
    const otherDir = join(root, 'keep-me');
    mkdirSync(oldDir);
    mkdirSync(newDir);
    mkdirSync(otherDir);
    const oldTime = new Date(Date.now() - 2 * 60 * 60_000);
    utimesSync(oldDir, oldTime, oldTime);

    const removed = sweepProviderTemp(root, { maxAgeMs: 60 * 60_000 });
    assert.deepEqual(removed, ['run-old']);
    assert.equal(existsSync(oldDir), false);
    assert.equal(existsSync(newDir), true);
    assert.equal(existsSync(otherDir), true);
    assert.equal(minFreeBytesFromEnv({ AEGIS_PROVIDER_TEMP_MIN_FREE_BYTES: '0' }), 0);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
