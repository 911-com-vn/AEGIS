#!/usr/bin/env node
// Runs one timing-weighted LPT (Longest Processing Time First) shard across
// tests/e2e/factory.e2e.mjs and tests/e2e/node_reconnect.e2e.mjs.
//
// Usage: node tests/e2e/run-shard.mjs <shard-1-indexed> <total-shards> [--dry-run]
import { readFileSync } from 'node:fs';
import { spawnSync } from 'node:child_process';

const shard = Number(process.argv[2]);
const total = Number(process.argv[3]);
const dryRun = process.argv.includes('--dry-run');
if (!Number.isInteger(shard) || !Number.isInteger(total) || total < 1 || shard < 1 || shard > total) {
  console.error('usage: node tests/e2e/run-shard.mjs <shard-1-indexed> <total-shards> [--dry-run]');
  process.exit(2);
}

// Measured pure test durations (seconds, excluding before() setup) on ubuntu-latest.
// Any newly added test not listed here falls back to DEFAULT_WEIGHT_SEC so no test is ever skipped.
const DEFAULT_WEIGHT_SEC = 15;
const WEIGHTS_SEC = {
  'a stage whose engine is out of quota waits, and loses no attempt': 48,
  'a nightly scan hands its findings to the stage that repairs them': 41,
  'outcomes become lessons that a person approves and later runs get': 38,
  'verified work becomes a draft pull request that follows CI, reviews and the merge': 34,
  'a run given to a node that lost NATS starts once the node is back': 31,
  'stage outputs pick the next stage without a foreman turn': 30,
  'each shipped template is dry run without a single run, then runs to done': 28,
  'a red main and a labelled issue start work on their own': 27,
  'a GitHub issue is answered on the issue, and the spend ceiling stops the next one': 27,
  'a finished stage is scored, and a benchmark runs its trials and grades them': 24,
  'an improvement is proposed only after it solved more real tasks, graded by hidden tests': 24,
  'webhook work runs as the service account of its factory, and stops when that is revoked': 18,
  'a worker asks a person on the issue, and the answer runs the same stage again': 15,
  'a rejected conditional gate reworks the stage, and approval moves on': 14,
  'a conditional edge goes where the foreman decided': 12,
  'the winner of a bestOf stage is what the review sees, what is published and what a revision goes on from': 12,
  'a work item runs in its own checkout of the repository': 12,
  'the smoke script drives a shipped template against this gateway': 12,
  'codex in a container and agy on the node report their results too': 11,
  'failing scores become a proposal that waits for a reviewer': 11,
  'a two-stage factory runs to done and records each stage result': 10,
  'a gate is announced outside and decided by a signed webhook': 10,
  'the documents of the workspace reach the prompt of a stage and of a run': 9,
  'a stage whose agent crashes is run again': 9,
  'two factories on one node each work in their own repository': 9,
  'a stage follows the playbook of its factory, and a second editor is told about the first': 9,
  'an instruction planted in the work item is reported to the operators and changes nothing': 8,
  'a chat-only engine is never given the stage that changes code': 7,
  'every stage of a nested group runs': 6,
  'a deny rule hides a factory and its work, until it is removed': 1,
};

const RECONNECT_ITEM = { kind: 'reconnect', name: 'tests/e2e/node_reconnect.e2e.mjs', weight: 34 };

const escapeRe = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const src = readFileSync('tests/e2e/factory.e2e.mjs', 'utf8');
const names = [...src.matchAll(/^test\((['"])(.+?)\1,/gm)].map((m) => m[2]);
if (names.length === 0) {
  console.error('no top-level test() declarations found in tests/e2e/factory.e2e.mjs');
  process.exit(1);
}

// Test #30 reads the PR opened by test #25 ('The total is wrong'), so keep them
// paired in the same shard in their original order.
const ATOMIC_GROUPS = [
  [
    'verified work becomes a draft pull request that follows CI, reviews and the merge',
    'an improvement is proposed only after it solved more real tasks, graded by hidden tests',
  ],
];

// LPT (Longest Processing Time First) greedy bin-packing across `total` shards.
const grouped = new Set(ATOMIC_GROUPS.flat());
const nameToIdx = new Map(names.map((n, idx) => [n, idx]));
const items = [];
for (const group of ATOMIC_GROUPS) {
  const members = group
    .filter((n) => nameToIdx.has(n))
    .map((n) => ({ name: n, idx: nameToIdx.get(n), weight: WEIGHTS_SEC[n] ?? DEFAULT_WEIGHT_SEC }));
  if (members.length > 0) {
    items.push({
      kind: 'factory-group',
      name: members[0].name,
      members,
      weight: members.reduce((sum, m) => sum + m.weight, 0),
    });
  }
}
for (const [idx, name] of names.entries()) {
  if (grouped.has(name)) continue;
  items.push({ kind: 'factory-group', name, members: [{ name, idx, weight: WEIGHTS_SEC[name] ?? DEFAULT_WEIGHT_SEC }], weight: WEIGHTS_SEC[name] ?? DEFAULT_WEIGHT_SEC });
}
items.push(RECONNECT_ITEM);
items.sort((a, b) => (b.weight - a.weight) || a.name.localeCompare(b.name));

const bins = Array.from({ length: total }, () => ({ load: 0, factory: [], runReconnect: false }));
for (const item of items) {
  let target = bins[0];
  for (let i = 1; i < bins.length; i++) {
    if (bins[i].load < target.load) target = bins[i];
  }
  target.load += item.weight;
  if (item.kind === 'factory-group') target.factory.push(...item.members);
  else target.runReconnect = true;
}

// Preserve original declaration order within each shard for clean logs.
for (const b of bins) b.factory.sort((a, b2) => a.idx - b2.idx);

if (dryRun) {
  for (let i = 0; i < bins.length; i++) {
    const b = bins[i];
    console.log(`shard ${i + 1}/${total}: ~${b.load}s (${b.factory.length} factory tests${b.runReconnect ? ' + node_reconnect' : ''})`);
  }
  process.exit(0);
}

const mine = bins[shard - 1];
console.log(`[e2e shard ${shard}/${total}] ~${mine.load}s est (${mine.factory.length}/${names.length} factory.e2e tests${mine.runReconnect ? ' + node_reconnect.e2e.mjs' : ''})`);

if (mine.factory.length > 0) {
  const pattern = `^(${mine.factory.map((t) => escapeRe(t.name)).join('|')})$`;
  const r = spawnSync(process.execPath, ['--test', `--test-name-pattern=${pattern}`, 'tests/e2e/factory.e2e.mjs'], { stdio: 'inherit' });
  if (r.status !== 0) process.exit(r.status ?? 1);
}
if (mine.runReconnect) {
  const r2 = spawnSync(process.execPath, ['--test', 'tests/e2e/node_reconnect.e2e.mjs'], { stdio: 'inherit' });
  if (r2.status !== 0) process.exit(r2.status ?? 1);
}
process.exit(0);
