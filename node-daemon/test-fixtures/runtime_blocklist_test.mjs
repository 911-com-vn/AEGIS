// node-daemon/test-fixtures/runtime_blocklist_test.mjs — F17-Δ4 #4 tests
import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  isBlockedRuntimeVersion,
  loadRuntimeBlocklist,
  normalizeCliVersion,
} from '../runtime_blocklist.mjs';

test('normalizeCliVersion extracts semver from noisy CLI banners', () => {
  assert.equal(normalizeCliVersion('2.1.355 (Claude Code)'), '2.1.355');
  assert.equal(normalizeCliVersion('opencode v2.5.1'), '2.5.1');
  assert.equal(normalizeCliVersion('codex-cli 0.180.0'), '0.180.0');
});

test('isBlockedRuntimeVersion matches blocked versions and loads default JSON', () => {
  const list = { opencode: ['2.3.0', '2.3.1'], mistral: ['3.1.5'] };
  assert.equal(isBlockedRuntimeVersion('opencode', 'opencode v2.3.1', list), true);
  assert.equal(isBlockedRuntimeVersion('opencode', 'opencode v2.5.1', list), false);
  assert.equal(isBlockedRuntimeVersion('mistral', '3.1.5', list), true);
  assert.equal(isBlockedRuntimeVersion('claude', '2.1.355', list), false);
  const shipped = loadRuntimeBlocklist();
  assert.ok(Array.isArray(shipped.claude));
  assert.ok(Array.isArray(shipped.opencode));
});
