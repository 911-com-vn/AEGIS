import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { loadEnvelope, probeHeadlessKeyring, saveEnvelope } from '../credential_envelope.mjs';

test('credential envelope round-trips encrypted data and rejects wrong key', () => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-cred-'));
  try {
    const file = join(dir, 'tokens.enc.json');
    saveEnvelope(file, { agy: 'tok_secret' }, 'pass-1');
    assert.deepEqual(loadEnvelope(file, 'pass-1'), { agy: 'tok_secret' });
    assert.throws(() => loadEnvelope(file, 'wrong-pass'));
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('probeHeadlessKeyring warns on headless linux without dbus or explicit key', () => {
  const r = probeHeadlessKeyring({ platform: 'linux', env: {} });
  assert.equal(r.ok, false);
  assert.match(r.warning, /keyring_unavailable/);
  const ok = probeHeadlessKeyring({ platform: 'linux', env: { AEGIS_KEYRING_KEY: 'abc' } });
  assert.equal(ok.ok, true);
});
