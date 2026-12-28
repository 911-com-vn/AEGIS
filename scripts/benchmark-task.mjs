#!/usr/bin/env node
// Turn a commit that fixed a bug into a benchmark task for a factory.
//
//   node scripts/benchmark-task.mjs <commit>
//
// Checks in the verification sandbox that the tests of the commit fail before
// it and pass with it, and prints the task. Write the prompt yourself: say what
// goes wrong, and not how it was fixed. Leave out a commit whose tests use names
// that the fix introduced, because nobody could guess them.
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { runInSandbox } from '../node-daemon/executors/verify_commands.mjs';
import { checkout } from '../node-daemon/executors/trusted_repo.mjs';

const root = resolve(import.meta.dirname, '..');
const image = process.env.AEGIS_VERIFY_IMAGE || 'company/aegis-worker-dev:v1';
const git = (...a) => execFileSync('git', ['-C', root, ...a], { encoding: 'utf8', maxBuffer: 64 << 20 }).trim();
if (process.argv.length !== 3) {
  console.error('usage: benchmark-task.mjs <commit>');
  process.exit(2);
}
const fix = git('rev-parse', '--verify', `${process.argv[2]}^{commit}`);
const base = git('rev-parse', `${fix}^`);
const tests = git('show', '--format=', '--name-only', '--diff-filter=AM', fix).split('\n')
  .filter((f) => /_test\.(go|mjs)$/.test(f) && !f.startsWith('tests/'));
const go = [...new Set(tests.filter((f) => f.endsWith('.go')).map((f) => `./${dirname(f)}`))];
const node = tests.filter((f) => f.endsWith('.mjs'));
const command = [
  go.length && `go test -count=1 ${go.join(' ')}`,
  node.length && `mkdir -p node-daemon/node_modules && ln -sf /opt/aegis-dev/node-daemon/node_modules/* node-daemon/node_modules/ && node --test ${node.join(' ')}`,
].filter(Boolean).join(' && ');
if (!command) {
  console.error('the commit changes no Go or Node test outside tests/');
  process.exit(1);
}

const gitDir = resolve(root, git('rev-parse', '--git-common-dir'));
const work = mkdtempSync(join(tmpdir(), 'aegis-task-'));
let red;
let green;
try {
  const run = async (name, commit) => {
    const dir = join(work, name);
    const cache = join(work, `${name}-cache`);
    mkdirSync(dir);
    mkdirSync(cache);
    await checkout({ repo: gitDir, commit, dir });
    await checkout({ repo: gitDir, commit: fix, dir, paths: tests });
    return runInSandbox({ dir, cache, commands: [command], image, timeoutMs: 10 * 60_000 });
  };
  [red, green] = await Promise.all([run('before', base), run('after', fix)]);
} finally {
  // The container's user owns what the tests created.
  execFileSync('docker', ['run', '--rm', '--user=0', '--network=none', `-v=${work}:/work`, image, 'sh', '-c', 'rm -rf /work/*']);
  rmSync(work, { recursive: true, force: true });
}
if (red.unavailable || red.code === 0 || red.code === 124 || green.code !== 0) {
  console.error(`not usable: exit code ${red.code} before the commit and ${green.code} with it\n${(green.code ? green : red).output.slice(-2000)}`);
  process.exit(1);
}
console.error(`${red.output.split('\n').filter((l) => /--- FAIL|^not ok|undefined|build failed/.test(l)).slice(0, 10).join('\n')}\n`);
console.log(`# ${git('show', '-s', '--format=%h %s', fix)}
title: TODO
prompt: TODO
successCriteria: The hidden tests pass.
startingRepoRefs:
  - github.com:{{repo}}@${base}
x-aegis:
  hiddenTests:
    ref: ${fix}
    paths: ${JSON.stringify(tests)}
    command: ${JSON.stringify(command)}`);
