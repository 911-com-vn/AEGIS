import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, join } from 'node:path';
import {
  MAX_CONTEXT_BLOCK_CHARS,
  extractExplicitPaths,
  extractFileSnippet,
  extractSearchTerms,
  extractTaskFocus,
  isContextSlicerEnabled,
  sliceRelevantContext,
  triageVerifyFailureResult,
} from '../executors/decision_context.mjs';

test('extractExplicitPaths and extractSearchTerms prioritize symbols/paths and filter generic stopwords', () => {
  const prompt = 'Fix UTF-8 HTTP Security bug in sanitizeInput inside internal/decision/client.go';
  assert.deepEqual(extractExplicitPaths(prompt), ['internal/decision/client.go']);
  const terms = extractSearchTerms(prompt);
  assert.ok(terms.includes('internal/decision/client.go'));
  assert.ok(terms.includes('sanitizeInput'));
  assert.ok(!terms.includes('UTF-8'));
  assert.ok(!terms.includes('HTTP'));
  assert.ok(!terms.includes('Security'));
  assert.ok(terms.length <= 6);
});

test('isContextSlicerEnabled defaults on and honors off flags', () => {
  assert.equal(isContextSlicerEnabled({}), true);
  assert.equal(isContextSlicerEnabled({ AEGIS_NODE_CONTEXT_SLICER: '0' }), false);
});

test('extractFileSnippet matches in-process with line numbers, caps at 6 lines/maxChars, and rejects traversal', () => {
  // Not a git repo: a subprocess-based snippet lookup can only fall back to the
  // head of the file here, so `<lineNo>:<line>` hits prove the in-process read.
  const dir = mkdtempSync(join(tmpdir(), 'aegis-snippet-'));
  const outside = join(dir, '..', `aegis-outside-${process.pid}.txt`);
  mkdirSync(join(dir, 'src'));
  writeFileSync(join(dir, 'src/sample.go'), [
    'package main', 'func AlphaHandler() {}', 'const betaValue = 1',
    'func Gamma() { AlphaHandler() }', '// alphahandler appears again',
    'func Delta() { AlphaHandler() }', 'func Eps() { AlphaHandler() }',
    'func Zeta() { AlphaHandler() }', 'trailing noise',
  ].join('\n'));
  writeFileSync(join(dir, 'src/blob.bin'), Buffer.from(`alphaHandler${String.fromCharCode(0)}betaValue`));
  writeFileSync(outside, 'alphaHandler outside the repo\n');
  try {
    const hits = extractFileSnippet(dir, 'src/sample.go', ['alphaHandler', 'betaValue']);
    assert.deepEqual(hits.split('\n'), [
      '2:func AlphaHandler() {}', '3:const betaValue = 1',
      '4:func Gamma() { AlphaHandler() }', '5:// alphahandler appears again',
      '6:func Delta() { AlphaHandler() }', '7:func Eps() { AlphaHandler() }',
    ]);
    const capped = extractFileSnippet(dir, 'src/sample.go', ['betaValue'], 12);
    assert.equal(capped, '3:const beta');
    assert.ok(extractFileSnippet(dir, 'src/sample.go', ['noSuchSymbol']).startsWith('package main'));
    assert.equal(extractFileSnippet(dir, 'src/blob.bin', ['alphaHandler']), '');
    assert.equal(extractFileSnippet(dir, `../${basename(outside)}`, ['alphaHandler']), '');
    assert.equal(extractFileSnippet(dir, 'src/missing.go', ['alphaHandler']), '');
  } finally {
    rmSync(dir, { recursive: true, force: true });
    rmSync(outside, { force: true });
  }
});

test('extractTaskFocus isolates Work Item body from long factory preamble and forbidden-path trailers', async () => {
  const longPreamble = `${'You work on AEGIS. '.repeat(110)}\n## Persona (SOUL.md)\nRead scripts/self-verify.sh\n`;
  const workItem = [
    '## Work Item ID: wi_TEST123',
    'Title: [PERF] Speed up DecisionProxyNATSSubject lookup',
    '# Order: Optimize internal/router/decision_proxy.go',
    '- **Want:** Cache subject formatting in internal/router/decision_proxy.go.',
  ].join('\n');
  const trailer = '\nFocus strictly on the Work Item above.\n## Execution Budget & Boundaries\n- Never touch internal/auth/**, node-daemon/container.mjs.\n';
  const fullPrompt = `${longPreamble}\n${workItem}${trailer}`;

  const focus = extractTaskFocus(fullPrompt);
  assert.ok(focus.startsWith('## Work Item ID: wi_TEST123'), 'must start at Work Item section');
  assert.ok(focus.includes('DecisionProxyNATSSubject'), 'must retain Work Item symbol');
  assert.ok(!focus.includes('node-daemon/container.mjs'), 'must strip trailing forbidden paths');
  assert.ok(!focus.includes('scripts/self-verify.sh'), 'must strip preamble paths');

  let seenQuery = '';
  let seenCollectPrompt = '';
  const res = await sliceRelevantContext({
    cwd: '/tmp/repo',
    prompt: fullPrompt,
    enabled: true,
    decisionClient: {
      enabled: true,
      rankCandidates: async (req) => {
        seenQuery = req.query;
        return {
          items: [{ id: 'internal/router/decision_proxy.go', score: 0.96 }],
          latency_ms: 190,
        };
      },
    },
    collectFn: ({ prompt }) => {
      seenCollectPrompt = prompt;
      return [
        { id: 'internal/router/decision_proxy.go', text: 'func DecisionProxyNATSSubject() {}' },
        { id: 'internal/router/other.go', text: 'func Other() {}' },
      ];
    },
  });
  assert.equal(res.sliced, true);
  assert.deepEqual(res.files, ['internal/router/decision_proxy.go']);
  assert.ok(seenQuery.includes('DecisionProxyNATSSubject'), 'query sent to Decision 2 must not be truncated by preamble');
  assert.ok(!seenCollectPrompt.includes('node-daemon/container.mjs'), 'collector must not see forbidden-path trailer');
});

test('sliceRelevantContext injects bounded <aegis_suggested_files> header and is idempotent', async () => {
  const client = {
    enabled: true,
    async rankCandidates() {
      return {
        items: [
          { id: 'internal/decision/client.go', score: 1.0, confidence: 0.96 },
          { id: 'internal/decision/client_test.go', score: 0.67, confidence: 0.89 },
          { id: 'docs/readme.md', score: 0.33, confidence: 0.85 },
        ],
        latency_ms: 175,
      };
    },
  };
  const collectFn = () => [
    { id: 'internal/decision/client.go', source: 'repo', text: 'func sanitizeInput()' },
    { id: 'internal/decision/client_test.go', source: 'repo', text: 'func TestSanitizeInput()' },
    { id: 'docs/readme.md', source: 'repo', text: 'README' },
  ];

  const basePrompt = 'Fix UTF-8 boundary truncation in sanitizeInput inside internal/decision/client.go';
  const res = await sliceRelevantContext({
    cwd: '/repo',
    prompt: basePrompt,
    decisionClient: client,
    enabled: true,
    collectFn,
  });
  assert.equal(res.sliced, true);
  assert.deepEqual(res.files, ['internal/decision/client.go', 'internal/decision/client_test.go']);
  assert.ok(res.prompt.startsWith('<aegis_suggested_files'));
  const blockLen = res.prompt.indexOf('</aegis_suggested_files>') + '</aegis_suggested_files>'.length;
  assert.ok(blockLen <= MAX_CONTEXT_BLOCK_CHARS);

  // Idempotent: second call must not double-inject.
  const again = await sliceRelevantContext({
    cwd: '/repo',
    prompt: res.prompt,
    decisionClient: client,
    enabled: true,
    collectFn,
  });
  assert.equal(again.sliced, false);
  assert.equal(again.prompt, res.prompt);
});

test('triageVerifyFailureResult enriches failing verify output and skips passing verify', async () => {
  const client = {
    enabled: true,
    async triageFailure() {
      return {
        category: 'agent_code_bug',
        should_retry: true,
        abort_early: false,
        confidence: 0.92,
        hint: 'Check undefined symbol in router_test.go.',
      };
    },
  };

  const passRes = { passed: true, exit_code: 0, output_tail: 'ok' };
  assert.deepEqual(await triageVerifyFailureResult({ result: passRes, decisionClient: client }), passRes);

  const failRes = { passed: false, exit_code: 1, output_tail: 'FAIL internal/router: undefined foo' };
  const enriched = await triageVerifyFailureResult({ result: failRes, command: 'go test', decisionClient: client });
  assert.equal(enriched.decision_triage.category, 'agent_code_bug');
  assert.equal(enriched.decision_triage.should_retry, true);
  assert.equal(enriched.decision_triage.confidence, 0.92);
});
