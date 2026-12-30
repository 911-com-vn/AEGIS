#!/usr/bin/env node
// Runs one deterministic round-robin shard of tests/e2e/factory.e2e.mjs
// (and runs tests/e2e/node_reconnect.e2e.mjs on the last shard).
// Usage: node tests/e2e/run-shard.mjs <shard-1-indexed> <total-shards>
import { readFileSync } from 'node:fs';
import { spawnSync } from 'node:child_process';

const shard = Number(process.argv[2]);
const total = Number(process.argv[3]);
if (!Number.isInteger(shard) || !Number.isInteger(total) || total < 1 || shard < 1 || shard > total) {
  console.error('usage: node tests/e2e/run-shard.mjs <shard-1-indexed> <total-shards>');
  process.exit(2);
}

const escapeRe = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const src = readFileSync('tests/e2e/factory.e2e.mjs', 'utf8');
const names = [...src.matchAll(/^test\((['"])(.+?)\1,/gm)].map((m) => m[2]);
if (names.length === 0) {
  console.error('no top-level test() declarations found in tests/e2e/factory.e2e.mjs');
  process.exit(1);
}

// Use contiguous slices so neighboring tests that share setup/state stay
// together in original execution order.
const size = Math.ceil(names.length / total);
const start = (shard - 1) * size;
const end = shard === total ? names.length : Math.min(names.length, start + size);
const mine = names.slice(start, end);
const pattern = `^(${mine.map(escapeRe).join('|')})$`;
const files = ['tests/e2e/factory.e2e.mjs'];
if (shard === total) {
  files.push('tests/e2e/node_reconnect.e2e.mjs');
}

console.log(`[e2e shard ${shard}/${total}] ${mine.length}/${names.length} factory.e2e tests${shard === total ? ' + node_reconnect.e2e.mjs' : ''}`);
const args = ['--test', `--test-name-pattern=${pattern}`, ...files];
if (shard === total) {
  // Ensure node_reconnect.e2e.mjs runs all of its tests without being filtered by factory pattern.
  const r1 = spawnSync(process.execPath, ['--test', `--test-name-pattern=${pattern}`, 'tests/e2e/factory.e2e.mjs'], { stdio: 'inherit' });
  if (r1.status !== 0) process.exit(r1.status ?? 1);
  const r2 = spawnSync(process.execPath, ['--test', 'tests/e2e/node_reconnect.e2e.mjs'], { stdio: 'inherit' });
  process.exit(r2.status ?? 1);
}
const r = spawnSync(process.execPath, args, { stdio: 'inherit' });
process.exit(r.status ?? 1);
