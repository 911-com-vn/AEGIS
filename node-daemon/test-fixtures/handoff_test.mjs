import test from 'node:test';
import assert from 'node:assert/strict';
import { appendDynamicSection, buildHandoffPacket, COMPACT_HANDOFF_BUDGET, HANDOFF_BUDGET } from '../handoff.mjs';

test('buildHandoffPacket enforces 32k total cap and preserves newest messages', () => {
  const messages = [];
  for (let i = 0; i < 120; i += 1) {
    messages.push({
      id: `m${i}`,
      role: i % 2 === 0 ? 'user' : 'assistant',
      content: `turn-${i} ` + 'x'.repeat(500),
    });
  }
  const packet = buildHandoffPacket({
    sessionId: 'sess_123',
    fromEngine: 'claude',
    toEngine: 'opencode',
    messages,
    workSteps: Array.from({ length: 80 }, (_, i) => `step ${i}: edited file_${i}.go ` + 'y'.repeat(40)),
    instructions: 'Follow AGENTS.md. ' + 'z'.repeat(3000),
    references: ['docs/spec.md', 'internal/router/http_router.go'],
  });

  assert.ok(packet.chars <= HANDOFF_BUDGET.TOTAL, `chars ${packet.chars} exceeded ${HANDOFF_BUDGET.TOTAL}`);
  assert.equal(packet.truncated, true);
  assert.match(packet.text, /claude -> opencode/);
  assert.match(packet.text, /\[m119\]/);
  assert.match(packet.text, /### Instructions & References/);
  assert.match(packet.text, /### Work Steps/);
  assert.match(packet.text, /### Recent Messages/);
});

test('buildHandoffPacket keeps small sessions intact without truncation', () => {
  const packet = buildHandoffPacket({
    fromEngine: 'agy',
    toEngine: 'claude',
    messages: [
      { id: 'm1', role: 'user', content: 'hi' },
      { id: 'm2', role: 'assistant', content: 'hello' },
    ],
    workSteps: ['ran tests'],
    instructions: 'be brief',
  });
  assert.equal(packet.truncated, false);
  assert.equal(packet.includedRecent, 2);
  assert.equal(packet.includedOlder, 0);
  assert.match(packet.text, /\[m1\] user: hi/);
  assert.match(packet.text, /\[m2\] assistant: hello/);
});

test('buildHandoffPacket renders Failed Attempts, masks older tool outputs, and respects compactMode', () => {
  const verboseOldTool = 'Read(burst_fly.go): line 1\n' + 'a'.repeat(1200);
  const verboseRecentTool = 'Read(burst_plan.go): line 1\n' + 'b'.repeat(800);
  const packet = buildHandoffPacket({
    fromEngine: 'claude',
    toEngine: 'claude',
    compactMode: true,
    failedAttempts: [
      { attempt: 1, category: 'agent_code_bug', command: 'go test', hint: 'Do not use undeclared symbol foo' },
    ],
    messages: [
      { id: 'm0', role: 'tool', content: verboseOldTool },
      { id: 'm1', role: 'assistant', content: 'tried fix 1' },
      { id: 'm2', role: 'user', content: 'retry' },
      { id: 'm3', role: 'tool', content: verboseRecentTool },
    ],
  });
  assert.ok(packet.chars <= COMPACT_HANDOFF_BUDGET.TOTAL);
  assert.match(packet.text, /### Failed Attempts \(DO NOT REPEAT\)/);
  assert.match(packet.text, /Do not use undeclared symbol foo/);
  // Older tool output (age=3 >= OBSERVATION_KEEP_RECENT=3) is masked!
  assert.match(packet.text, /\[omitted older tool output:/);
  // Newest tool output (age=0) stays intact!
  assert.ok(packet.text.includes('b'.repeat(200)));

  // Orca-style appendDynamicSection deduplication
  const once = appendDynamicSection('STATIC PREFIX', packet.text);
  assert.ok(once.startsWith('STATIC PREFIX'));
  const twice = appendDynamicSection(once, packet.text);
  assert.equal(twice, once);
});
