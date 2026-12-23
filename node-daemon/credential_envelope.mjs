// node-daemon/credential_envelope.mjs — F17-Δ5 #16:
// Encrypted at-rest credential envelope (0o600, AES-256-GCM) and headless
// Linux keyring availability probe (mirrors OpenBot safeStorage caveats).

import { createCipheriv, createDecipheriv, randomBytes, scryptSync } from 'node:crypto';
import { chmodSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname } from 'node:path';

const VERSION = 'aegis-env-v1';

function deriveKey(passphrase, salt) {
  return scryptSync(String(passphrase), salt, 32);
}

export function sealEnvelope(payload, passphrase) {
  if (!passphrase) throw new Error('credential_envelope: passphrase required');
  const salt = randomBytes(16);
  const iv = randomBytes(12);
  const key = deriveKey(passphrase, salt);
  const cipher = createCipheriv('aes-256-gcm', key, iv);
  const pt = Buffer.from(JSON.stringify(payload), 'utf8');
  const ct = Buffer.concat([cipher.update(pt), cipher.final()]);
  const tag = cipher.getAuthTag();
  return {
    v: VERSION,
    salt: salt.toString('base64'),
    iv: iv.toString('base64'),
    tag: tag.toString('base64'),
    ct: ct.toString('base64'),
  };
}

export function openEnvelope(envObj, passphrase) {
  if (envObj?.v !== VERSION) throw new Error('credential_envelope: unsupported version');
  if (!passphrase) throw new Error('credential_envelope: passphrase required');
  const salt = Buffer.from(envObj.salt, 'base64');
  const iv = Buffer.from(envObj.iv, 'base64');
  const tag = Buffer.from(envObj.tag, 'base64');
  const ct = Buffer.from(envObj.ct, 'base64');
  const key = deriveKey(passphrase, salt);
  const decipher = createDecipheriv('aes-256-gcm', key, iv);
  decipher.setAuthTag(tag);
  const pt = Buffer.concat([decipher.update(ct), decipher.final()]);
  return JSON.parse(pt.toString('utf8'));
}

export function saveEnvelope(filePath, payload, passphrase) {
  mkdirSync(dirname(filePath), { recursive: true, mode: 0o700 });
  const envObj = sealEnvelope(payload, passphrase);
  writeFileSync(filePath, JSON.stringify(envObj), { encoding: 'utf8', mode: 0o600 });
  try { chmodSync(filePath, 0o600); } catch { /* windows */ }
  return envObj;
}

export function loadEnvelope(filePath, passphrase) {
  const raw = JSON.parse(readFileSync(filePath, 'utf8'));
  return openEnvelope(raw, passphrase);
}

/**
 * Diagnose headless Linux environments where OS keyring is absent and
 * encrypted sessions would silently appear signed out after restart.
 */
export function probeHeadlessKeyring({ platform = process.platform, env = process.env } = {}) {
  if (platform !== 'linux') return { ok: true, warning: null };
  if (env.AEGIS_KEYRING_KEY || env.DBUS_SESSION_BUS_ADDRESS || env.GNOME_KEYRING_CONTROL) {
    return { ok: true, warning: null };
  }
  return {
    ok: false,
    warning: 'keyring_unavailable: headless Linux lacks DBUS/keyring; set AEGIS_KEYRING_KEY to persist credentials across restarts',
  };
}
