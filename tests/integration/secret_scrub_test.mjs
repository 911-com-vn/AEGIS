// tests/integration/secret_scrub_test.mjs
//
// Contract for node-daemon/secret_scrub.mjs: a credential the node holds must
// never appear in the outbound event record. Agent stdout goes verbatim into
// envelope events, which reach NATS, SSE subscribers and the append-only audit
// ledger (never deleted), so a printed key would be stored permanently.
//
// Run: node --test tests/integration/secret_scrub_test.mjs

import { test } from 'node:test';
import assert from 'node:assert/strict';

import {
  SECRET_NAME_RE,
  MIN_SECRET_LENGTH,
  collectSecrets,
  createSecretScrubber,
  createStreamScrubber,
  scrubDeep,
} from '../../node-daemon/secret_scrub.mjs';

const SECRET = 'sk-ant-api03-REAL-SECRET-VALUE-abcdefgh';

test('collectSecrets picks credential-looking names only', () => {
  const got = collectSecrets({
    ANTHROPIC_API_KEY: SECRET,
    OPENAI_BASE_URL: 'https://api.openai.com/v1',
    NATS_TOKEN: 'nats-token-value-1234',
    SOME_PASSWORD: 'hunter22hunter22',
    MODEL_NAME: 'claude-opus-5',
  }).map((s) => s.name).sort();
  assert.deepEqual(got, ['ANTHROPIC_API_KEY', 'NATS_TOKEN', 'SOME_PASSWORD']);
  assert.ok(SECRET_NAME_RE.test('AWS_CREDENTIAL'));
});

test('a short value is not treated as a secret', () => {
  const short = 'abc';
  assert.ok(short.length < MIN_SECRET_LENGTH);
  assert.deepEqual(collectSecrets({ SOME_KEY: short }), []);
});

test('empty input yields the identity scrubber', () => {
  const scrub = createSecretScrubber([]);
  assert.equal(scrub('nothing to hide'), 'nothing to hide');
  assert.equal(createSecretScrubber(undefined)('still fine'), 'still fine');
});

test('a real secret value is replaced everywhere it appears', () => {
  const scrub = createSecretScrubber([{ name: 'ANTHROPIC_API_KEY', value: SECRET }]);
  const line = 'env dump: ANTHROPIC_API_KEY=' + SECRET + ' and again ' + SECRET;
  const out = scrub(line);
  assert.ok(!out.includes(SECRET), 'the raw value must be gone');
  assert.equal(out, 'env dump: ANTHROPIC_API_KEY=[REDACTED:ANTHROPIC_API_KEY] and again [REDACTED:ANTHROPIC_API_KEY]');
});

test('ordinary text is untouched', () => {
  const scrub = createSecretScrubber([{ name: 'ANTHROPIC_API_KEY', value: SECRET }]);
  const text = 'Reading src/main.go and running the test suite';
  assert.equal(scrub(text), text);
});

test('the longest overlapping secret wins', () => {
  // If the shorter value were applied first it would leave the tail of the
  // longer one visible in the output.
  const long = 'sk-ant-abcdefghijklmnop';
  const short = 'sk-ant-abcdefgh';
  const scrub = createSecretScrubber([
    { name: 'SHORT_KEY', value: short },
    { name: 'LONG_KEY', value: long },
  ]);
  const out = scrub('value=' + long);
  assert.ok(!out.includes('ijklmnop'), 'no fragment of the longer secret may survive');
  assert.ok(out.includes('[REDACTED:LONG_KEY]'));
});

test('a secret full of regex metacharacters is handled literally', () => {
  const weird = 'a+b*c?d[e]f(g)h$i^j|k.l';
  const scrub = createSecretScrubber([{ name: 'ODD_TOKEN', value: weird }]);
  assert.equal(scrub('token=' + weird), 'token=[REDACTED:ODD_TOKEN]');
  // and a string that would only match if regex semantics leaked in
  assert.equal(scrub('aabbbcd'), 'aabbbcd');
});

test('non-string and empty input pass through unharmed', () => {
  const scrub = createSecretScrubber([{ name: 'K', value: SECRET }]);
  assert.equal(scrub(''), '');
  assert.equal(scrub(undefined), undefined);
  assert.equal(scrub(42), 42);
});

test('scrubDeep reaches secrets nested inside event payloads', () => {
  // A TurnEvent carries messages[].content, so scrubbing only the top level
  // would leave the credential inside the transcript.
  const scrub = createSecretScrubber([{ name: 'ANTHROPIC_API_KEY', value: SECRET }]);
  const event = {
    direction: 'response',
    messages: [{ role: 'assistant', content: 'my key is ' + SECRET }],
    tokens: { in: 1, out: 2 },
    can_inject: false,
  };
  const out = scrubDeep(event, scrub);
  assert.ok(!JSON.stringify(out).includes(SECRET));
  assert.equal(out.tokens.in, 1, 'non-strings are preserved');
  assert.equal(out.can_inject, false);
  assert.ok(out.messages[0].content.includes('[REDACTED:ANTHROPIC_API_KEY]'));
});

test('the end-to-end shape: collect from an env map, then scrub a line', () => {
  const forwarded = {
    ANTHROPIC_API_KEY: SECRET,
    ANTHROPIC_BASE_URL: 'https://api.example/anthropic',
  };
  const scrub = createSecretScrubber(collectSecrets(forwarded));
  const line = 'DEBUG env=' + JSON.stringify(forwarded);
  const out = scrub(line);
  assert.ok(!out.includes(SECRET), 'key must not survive');
  assert.ok(out.includes('https://api.example/anthropic'), 'a base URL is not a secret');
});

test('a secret is found in JSON text, where its quotes are escaped', () => {
  const value = 'line one "quoted"\nline two';
  const scrub = createSecretScrubber([{ name: 'ODD_KEY', value }]);
  assert.equal(scrub(JSON.stringify({ a: value })), '{"a":"[REDACTED:ODD_KEY]"}');
});

test('scrubDeep reaches the names of fields, and leaves the ones to keep', () => {
  const scrub = createSecretScrubber([{ name: 'K', value: 'container' }]);
  assert.deepEqual(
    scrubDeep({ container: 1, kind: 'container', nested: [{ detail: 'a container' }] }, scrub, new Set(['kind'])),
    { '[REDACTED:K]': 1, kind: 'container', nested: [{ detail: 'a [REDACTED:K]' }] },
  );
});

test('a secret split over the pieces of a stream is replaced, wherever it is cut', () => {
  const secrets = [{ name: 'LONG_KEY', value: SECRET }, { name: 'SHORT_KEY', value: SECRET.slice(0, 12) }];
  const text = `the key is ${SECRET}, use it. ${SECRET.slice(0, 20)} is only a part`;
  const want = createSecretScrubber(secrets)(text);
  for (let size = 1; size <= text.length; size += 1) {
    const stream = createStreamScrubber(secrets);
    let out = '';
    for (let i = 0; i < text.length; i += size) out += stream.push(text.slice(i, i + size));
    assert.equal(out + stream.flush(), want, `pieces of ${size}`);
  }
});

test('a stream keeps back no more than what could start a secret', () => {
  const stream = createStreamScrubber([{ name: 'K', value: SECRET }]);
  assert.equal(stream.push('Reading the file.'), 'Reading the file.');
  assert.equal(stream.push('two words'), 'two word');
  assert.equal(stream.push('ky'), 'sky');
  assert.equal(stream.flush(), '');
});
