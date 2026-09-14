// tests/integration/defaults_consistency_test.mjs (F-learnings Task 4)
//
// config/defaults.json is the single source of truth for shared pins
// (versions, ports, images) that three deployment paths read: the Makefile,
// docker-compose.dev.yml, and node-daemon scripts. OpenHands Agent Canvas
// ships the same idea as config/defaults.json read by npm launcher + Docker
// entrypoint + CI. This test makes a drift between them fail the build.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const REPO = join(here, '..', '..');
const defaults = JSON.parse(readFileSync(join(REPO, 'config', 'defaults.json'), 'utf8'));

test('defaults.json covers the shared pins', () => {
  const keys = ['nats_image', 'nats_client_port', 'nats_monitor_port', 'gateway_wss_port', 'worker_image', 'nats_url_default', 'redis_url_default'];
  for (const k of keys) assert.ok(defaults[k] !== undefined, 'defaults.json missing ' + k);
});

test('docker-compose.dev.yml agrees with defaults.json', () => {
  const compose = readFileSync(join(REPO, 'docker-compose.dev.yml'), 'utf8');
  assert.ok(compose.includes(defaults.nats_image), 'compose NATS image drifts from defaults.json');
  assert.ok(compose.includes(defaults.nats_client_port + ':' + defaults.nats_client_port), 'compose NATS port drifts from defaults.json');
  assert.ok(compose.includes(defaults.worker_image), 'compose worker image drifts from defaults.json');
});

test('node-daemon healthcheck default NATS url agrees with defaults.json', () => {
  const hc = readFileSync(join(REPO, 'node-daemon', 'healthcheck.mjs'), 'utf8');
  assert.ok(hc.includes("AEGIS_NATS_URL || '" + defaults.nats_url_default + "'"), 'healthcheck NATS default drifts from defaults.json');
});
