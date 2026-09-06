#!/usr/bin/env node
// node-daemon/test-fixtures/mock-agent-inline.mjs — In-process mock agent (F1 D2)
//
// Prints TurnEvent JSONL lines to stdout every 200ms for ~2 seconds, then
// exits 0. Used for fast unit tests that don't need Docker.
//
// Each line is one of:
//   - {"kind":"request","messages":[{...}]}
//   - {"kind":"response","messages":[{...}],"tokens":{"in":N,"out":M},"can_inject":true}
//
// The daemon's wrapper.mjs parses these into TurnEvents.

import { randomBytes } from 'node:crypto';

// Crockford-base32 ULID alphabet (excludes I, L, O, U). Same encoder as
// node-daemon/interceptors/wrapper.mjs so turn_ids pass the ^trn_[0-9A-HJKMNP-TV-Z]{26}$ regex.
const ULID_ALPHABET = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';

function ulid() {
  let ts = Date.now();
  let tsStr = '';
  for (let i = 0; i < 10; i++) {
    tsStr = ULID_ALPHABET[ts % 32] + tsStr;
    ts = Math.floor(ts / 32);
  }
  let rand = '';
  while (rand.length < 16) {
    const bytes = randomBytes(16);
    for (const b of bytes) {
      rand += ULID_ALPHABET[b % 32];
      if (rand.length === 16) break;
    }
  }
  return tsStr + rand;
}

const tick = 200; // ms
const total = 10; // ticks

let i = 0;
const iv = setInterval(() => {
  if (i >= total) {
    clearInterval(iv);
    process.exit(0);
  }
  // Alternate request/response
  const direction = i % 2 === 0 ? 'request' : 'response';
  const ev = {
    turn_id: 'trn_' + ulid(),
    run_id: process.env.AEGIS_RUN_ID ?? 'run_inline',
    task_id: process.env.AEGIS_TASK_ID ?? 'tsk_inline',
    workspace_id: process.env.AEGIS_WORKSPACE_ID ?? 'ws_inline',
    engine: 'mock-inline',
    direction,
    messages: [{ role: direction === 'request' ? 'user' : 'assistant', content: `tick-${i}` }],
    files_touched: [],
    tokens: direction === 'response' ? { in: 10, out: 5 } : undefined,
    can_inject: true,
  };
  process.stdout.write(JSON.stringify(ev) + '\n');
  i++;
}, tick);

process.on('SIGINT', () => { clearInterval(iv); process.exit(0); });
process.on('SIGTERM', () => { clearInterval(iv); process.exit(0); });
