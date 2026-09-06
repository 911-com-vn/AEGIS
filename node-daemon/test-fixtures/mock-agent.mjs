#!/usr/bin/env node
// node-daemon/test-fixtures/mock-agent.mjs — In-container mock agent (F1 D2)
//
// Per spec §F1.4: "ship a stub mock-agent.mjs that prints 'hello' every
// 100ms so container/egress tests don't need a real LLM key."
//
// This binary is COPIED into the aegis-worker image at /usr/local/bin/
// so the daemon can spawn it as the engine process for E2E tests.

setInterval(() => {
  process.stdout.write('hello\n');
}, 100);

process.on('SIGINT', () => process.exit(0));
process.on('SIGTERM', () => process.exit(0));
