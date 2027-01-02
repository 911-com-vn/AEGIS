// node-daemon/test-fixtures/preflight_resilience_test.mjs
// Regression tests for:
//   1. Host-mode dispatch failing fast when a required trusted verify image is missing.
//   2. Dispatch failing fast when /tmp or workspace has low free disk space.
//   3. Claude staging stripping host enabledPlugins by default so personal Stop-hooks
//      do not slow down headless factory workers (opt-in via AEGIS_CLAUDE_KEEP_PLUGINS=1).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { preflightDispatch } from '../preflight.mjs';
import { syncClaudeStaging } from '../claude_staging.mjs';

test('preflightDispatch fails fast when host engine requires a missing verifyImage', () => {
  const r = preflightDispatch('agy', {
    env: {},
    resolveBin: () => '/usr/local/bin/agy',
    verifyImage: 'company/aegis-worker-dev:v1',
    imagePresent: () => false,
  });
  assert.equal(r.ok, false);
  assert.match(r.error, /verify image "company\/aegis-worker-dev:v1" is not present locally/);
});

test('preflightDispatch passes when host engine verifyImage is present', () => {
  const r = preflightDispatch('agy', {
    env: {},
    resolveBin: () => '/usr/local/bin/agy',
    verifyImage: 'company/aegis-worker-dev:v1',
    imagePresent: (img) => img === 'company/aegis-worker-dev:v1',
  });
  assert.equal(r.ok, true);
});

test('preflightDispatch fails fast on low free disk space and passes when sufficient', () => {
  const low = preflightDispatch('agy', {
    env: {},
    resolveBin: () => '/usr/local/bin/agy',
    diskCheckPaths: ['/tmp', '/work'],
    minFreeBytes: 512 * 1024 * 1024,
    statfs: (p) => (p === '/tmp' ? { bsize: 4096, bavail: 0 } : { bsize: 4096, bavail: 10_000_000 }),
  });
  assert.equal(low.ok, false);
  assert.match(low.error, /low disk space on "\/tmp"/);

  const ok = preflightDispatch('agy', {
    env: {},
    resolveBin: () => '/usr/local/bin/agy',
    diskCheckPaths: ['/tmp', '/work'],
    minFreeBytes: 512 * 1024 * 1024,
    statfs: () => ({ bsize: 4096, bavail: 200_000 }),
  });
  assert.equal(ok.ok, true);
});

test('syncClaudeStaging strips host enabledPlugins by default and keeps them when opted in', () => {
  const root = mkdtempSync(join(tmpdir(), 'aegis-claude-stage-'));
  try {
    const home = join(root, '.claude');
    const stage = join(root, 'stage');
    const claudeJson = join(root, '.claude.json');
    mkdirSync(home, { recursive: true });
    writeFileSync(claudeJson, JSON.stringify({ mcpServers: {} }));
    writeFileSync(
      join(home, 'settings.json'),
      JSON.stringify({ enabledPlugins: { 'security-guidance@claude-plugins-official': true } }),
    );

    syncClaudeStaging({
      env: { AEGIS_CLAUDE_HOST_HOME: home, AEGIS_CLAUDE_JSON: claudeJson, AEGIS_CLAUDE_STAGE: stage },
      plan: { strategy: 'none' },
    });
    const stripped = JSON.parse(readFileSync(join(stage, 'settings.json'), 'utf8'));
    assert.deepEqual(stripped.enabledPlugins, {});

    syncClaudeStaging({
      env: {
        AEGIS_CLAUDE_HOST_HOME: home,
        AEGIS_CLAUDE_JSON: claudeJson,
        AEGIS_CLAUDE_STAGE: stage,
        AEGIS_CLAUDE_KEEP_PLUGINS: '1',
      },
      plan: { strategy: 'none' },
    });
    const kept = JSON.parse(readFileSync(join(stage, 'settings.json'), 'utf8'));
    assert.deepEqual(kept.enabledPlugins, { 'security-guidance@claude-plugins-official': true });
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
