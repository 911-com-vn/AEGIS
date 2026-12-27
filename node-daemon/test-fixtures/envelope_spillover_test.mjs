// node-daemon/test-fixtures/envelope_spillover_test.mjs
// Unit tests for Paperclip Wave 1: >64 KiB prompt envelope spillover and
// child-side consume+unlink semantics.

import test from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import {
  DEFAULT_SPILLOVER_BYTES,
  consumePromptEnvelope,
  preparePromptEnvelope,
} from '../envelope_spillover.mjs';

test('small prompts stay inline in AEGIS_PROMPT without creating spillover files', () => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-env-small-'));
  try {
    const prep = preparePromptEnvelope('hello world', {
      hostDir: dir,
      containerDir: '/home/agent/.sessions/envelopes',
      runId: 'run_1',
      attempt: 1,
    });
    assert.equal(prep.spilled, false);
    assert.equal(prep.env.AEGIS_PROMPT, 'hello world');
    assert.equal(prep.env.AEGIS_ENVELOPE_FILE, undefined);
    assert.equal(consumePromptEnvelope(prep.env), 'hello world');
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('prompts > 64 KiB spill to private file, map container path, and unlink on consume', () => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-env-large-'));
  try {
    const largePrompt = 'A'.repeat(DEFAULT_SPILLOVER_BYTES + 1024);
    const prep = preparePromptEnvelope(largePrompt, {
      hostDir: dir,
      containerDir: '/home/agent/.sessions/envelopes',
      runId: 'run_big',
      attempt: 2,
    });
    assert.equal(prep.spilled, true);
    assert.equal(prep.env.AEGIS_PROMPT, undefined);
    assert.ok(prep.env.AEGIS_ENVELOPE_FILE.startsWith('/home/agent/.sessions/envelopes/env-run_big-a2-'));
    assert.equal(existsSync(prep.hostPath), true);

    // Simulate child reading via host path (as in container bind-mount).
    const read = consumePromptEnvelope({ AEGIS_ENVELOPE_FILE: prep.hostPath });
    assert.equal(read, largePrompt);
    assert.equal(existsSync(prep.hostPath), false, 'envelope file must be unlinked immediately on consume');

    // Calling cleanup after consume is a safe no-op.
    assert.doesNotThrow(() => prep.cleanup());
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('cleanup removes unconsumed spillover file on early startup failure', () => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-env-fail-'));
  try {
    const largePrompt = 'B'.repeat(DEFAULT_SPILLOVER_BYTES + 10);
    const prep = preparePromptEnvelope(largePrompt, {
      hostDir: dir,
      runId: 'run_fail',
      attempt: 1,
    });
    assert.equal(prep.spilled, true);
    assert.equal(existsSync(prep.hostPath), true);
    prep.cleanup();
    assert.equal(existsSync(prep.hostPath), false);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
